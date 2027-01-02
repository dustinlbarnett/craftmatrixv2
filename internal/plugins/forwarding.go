package plugins

import (
	"context"
	"errors"
	"os"
	"slices"
	"time"

	"craftmatrix/internal/jobs"
	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// forwardingMods are the projects on Modrinth that let a server accept players
// from Velocity: FabricProxy-Lite and Proxy Compatible Forge.
var forwardingMods = map[string]string{"fabric": "8dI2tmqs", "forge": "vDyrHl8l", "neoforge": "vDyrHl8l"}

// modPrefix keeps these files apart from a copy that came with an import. The
// host refuses to replace a file that it did not install.
const modPrefix = "craftmatrix-"

// foundMods is a forwarding mod with everything it needs. The mod comes first.
type foundMods struct {
	items []item // empty if there is none for this version
	until time.Time
}

var _ lifecycle.ForwardingMods = (*Service)(nil)

const modsTimeout = 25 * time.Second

// forwarding finds the mod for a server and downloads it, so that its hash is
// known. Callers hold locks in the database, so the result is kept for a while.
func (s *Service) forwarding(ctx context.Context, q db.Querier, t target) ([]item, error) {
	start, ok := forwardingMods[t.Software]
	if !ok {
		return nil, nil
	}
	all, err := s.access(ctx, q)
	if err != nil {
		return nil, err
	}
	s.modsMu.Lock()
	defer s.modsMu.Unlock()
	if old, ok := s.mods[t]; ok && time.Now().Before(old.until) {
		return clone(old.items), nil
	}
	if !all["modrinth"].Enabled {
		return nil, httpapi.Conflict("source_unavailable", "Modrinth is turned off, and the mod that this server needs behind a proxy comes from there")
	}
	ctx, cancel := context.WithTimeout(ctx, modsTimeout)
	defer cancel()
	found := foundMods{until: time.Now().Add(time.Hour)}
	ids := []string{start}
	for n := 0; n < len(ids); n++ {
		list, err := s.modrinth.releases(ctx, t, "", ids[n])
		var e *httpapi.Error
		if errors.As(err, &e) && e.Code == "not_found" {
			err = nil
		}
		if err != nil {
			return nil, err
		}
		list = slices.DeleteFunc(list, func(r release) bool { return r.ManualURL != "" })
		if len(list) == 0 { // of the mod, or of something it needs
			found.items = nil
			break
		}
		pick := list[max(slices.IndexFunc(list, func(r release) bool { return r.Channel == "release" }), 0)]
		known, err := s.modrinth.projects(ctx, "", []string{ids[n]})
		if err != nil {
			return nil, err
		}
		p := known[ids[n]]
		p.ID = ids[n]
		i := s.item(target{}, "modrinth", p, pick, modPrefix)
		if err := s.keepMod(ctx, &i, pick); err != nil {
			return nil, err
		}
		i.InstalledAt = time.Now().UTC().Truncate(time.Microsecond)
		found.items = append(found.items, i)
		for _, need := range pick.Needs {
			if need.Required && need.ProjectID != "" && !slices.Contains(ids, need.ProjectID) {
				ids = append(ids, need.ProjectID)
			}
		}
	}
	s.mods[t] = found
	return clone(found.items), nil
}

func clone(list []item) []item {
	out := []item{}
	for _, i := range list {
		i.Requires = slices.Clone(i.Requires)
		out = append(out, i)
	}
	return out
}

// keepMod downloads a file into the store and fills in its hash.
func (s *Service) keepMod(ctx context.Context, i *item, r release) error {
	got, err := s.files.download(ctx, s.modrinth.site(), "", r, maxFile)
	if err != nil {
		return err
	}
	defer got.drop()
	i.SHA256, i.Size = got.sha256, got.size
	return os.Rename(got.path, s.files.mod(got.sha256))
}

// sendMod sends a forwarding mod to a host, and downloads it again if it is no
// longer in the store.
func (s *Service) sendMod(ctx context.Context, hostID string, i item) error {
	path := s.files.mod(i.SHA256)
	if _, err := os.Stat(path); err != nil {
		all, err := s.modrinth.releaseByID(ctx, i.VersionID)
		if err != nil {
			return err
		}
		again := i
		if err := s.keepMod(ctx, &again, all); err != nil {
			return err
		}
		if again.SHA256 != i.SHA256 {
			return mismatch(i.name(), "Modrinth now has another file for this version")
		}
	}
	return s.send(ctx, hostID, i.SHA256, path)
}

// Available reports whether a server can get behind a proxy.
func (s *Service) Available(ctx context.Context, q db.Querier, software, version string) (bool, error) {
	items, err := s.forwarding(ctx, q, target{software, version})
	return len(items) > 0, err
}

// withMod adds the forwarding mod to a list and locks it. What is already
// there keeps its version. added holds the hashes that the host may not have.
func withMod(list, mods []item) (out []item, added []string) {
	out = slices.Clone(list)
	for n, m := range mods {
		at := find(out, m.Source, m.ProjectID)
		if at < 0 {
			out = append(out, m)
			at = len(out) - 1
			added = append(added, m.SHA256)
		}
		out[at].Enabled = true
		out[at].Locked = out[at].Locked || n == 0
	}
	return out, added
}

// withoutMod turns the mod off. If the server never ran with it, it is taken
// out again, together with what the platform had added for it.
func withoutMod(list, active []item, projectID string) []item {
	out := slices.Clone(list)
	at := find(out, "modrinth", projectID)
	if at < 0 {
		return out
	}
	if find(active, "modrinth", projectID) >= 0 {
		out[at].Enabled, out[at].Locked = false, false
		return out
	}
	needs := out[at].Requires
	out = slices.Delete(out, at, at+1)
	for n := 0; n < len(needs); n++ {
		at := slices.IndexFunc(out, func(i item) bool { return i.ref() == needs[n] })
		if at < 0 || out[at].InstalledBy != nil || find(active, out[at].Source, out[at].ProjectID) >= 0 ||
			slices.ContainsFunc(out, func(i item) bool { return slices.Contains(i.Requires, needs[n]) }) {
			continue
		}
		needs = append(slices.Clone(needs), out[at].Requires...)
		out = slices.Delete(out, at, at+1)
	}
	return out
}

// AddNew records what the deploy or import of a server installs. The record
// takes effect when that job succeeds.
func (s *Service) AddNew(ctx context.Context, tx pgx.Tx, volumeID, software, version string, behindProxy bool) error {
	r, err := load(ctx, tx, volumeID)
	if err != nil {
		return err
	}
	if behindProxy {
		mods, err := s.forwarding(ctx, tx, target{software, version})
		if err != nil {
			return err
		}
		if len(mods) == 0 {
			return httpapi.Conflict("missing_dependency", "No forwarding mod is available for this version")
		}
		r.Staged, _ = withMod(r.Active, mods)
	} else {
		at := find(r.Active, "modrinth", forwardingMods[software])
		if at < 0 || !r.Active[at].Enabled {
			return nil
		}
		r.Staged = withoutMod(r.Active, r.Active, forwardingMods[software])
	}
	r.State, r.Applied = "staged", r.Revision
	return r.store(ctx, tx, volumeID)
}

// NewFiles returns the files that differ from what the volume has.
func (s *Service) NewFiles(ctx context.Context, q db.Querier, hostID, volumeID string) ([]lifecycle.PluginFile, error) {
	r, err := load(ctx, q, volumeID)
	if err != nil || !r.withDeploy() {
		return []lifecycle.PluginFile{}, err
	}
	out := []lifecycle.PluginFile{}
	for _, i := range r.Staged {
		if slices.Contains(files(r.Active), i.file()) {
			continue
		}
		// Preparing a modpack or a new proxy has sent its files already.
		if !i.FromModpack && i.Source != geyserMC && find(r.Active, i.Source, i.ProjectID) < 0 {
			if err := s.sendMod(ctx, hostID, i); err != nil {
				return nil, err
			}
		}
		out = append(out, i.file())
	}
	return out, nil
}

// Join makes sure that a server has the mod when it joins a proxy.
func (s *Service) Join(ctx context.Context, tx pgx.Tx, instanceID string) (*jobs.NewJob, error) {
	x, r, err := s.serverAndRecord(ctx, tx, instanceID)
	if err != nil {
		return nil, err
	}
	project := forwardingMods[x.Software]
	at := find(r.base(), "modrinth", project)
	if at >= 0 && r.base()[at].Enabled {
		return nil, r.lock(ctx, tx, *x.VolumeID, project, true)
	}
	mods, err := s.forwarding(ctx, tx, x.target())
	if err != nil {
		return nil, err
	}
	if len(mods) == 0 {
		return nil, httpapi.Conflict("missing_dependency", "No forwarding mod is available for "+x.Name)
	}
	items, added := withMod(r.base(), mods)
	j := r.job(x, items)
	c := j.Params.(change)
	c.Mods = added
	j.Params = c
	return &j, nil
}

// Leave turns the mod off when a server leaves its proxy.
func (s *Service) Leave(ctx context.Context, tx pgx.Tx, instanceID string) (*jobs.NewJob, error) {
	x, r, err := s.serverAndRecord(ctx, tx, instanceID)
	if err != nil {
		return nil, err
	}
	project := forwardingMods[x.Software]
	at := find(r.base(), "modrinth", project)
	if at < 0 {
		return nil, nil
	}
	if !r.base()[at].Enabled {
		return nil, r.lock(ctx, tx, *x.VolumeID, project, false)
	}
	j := r.job(x, withoutMod(r.base(), r.Active, project))
	return &j, nil
}

func (s *Service) serverAndRecord(ctx context.Context, tx pgx.Tx, id string) (server, record, error) {
	x, err := getServer(ctx, tx, id)
	if err != nil {
		return x, record{}, err
	}
	r, err := load(ctx, tx, *x.VolumeID)
	return x, r, err
}

// lock changes only our own record, because the host does not know locks.
func (r record) lock(ctx context.Context, tx pgx.Tx, volumeID, projectID string, locked bool) error {
	for _, list := range [][]item{r.Active, r.Staged} {
		if at := find(list, "modrinth", projectID); at >= 0 {
			list[at].Locked = locked && list[at].Enabled
		}
	}
	return r.store(ctx, tx, volumeID)
}
