package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// packUpdate is what an update of a modpack stores with its job.
type packUpdate struct {
	Source    string  `json:"source"`
	ProjectID string  `json:"project_id"`
	VersionID string  `json:"version_id"`
	Name      *string `json:"name,omitempty"` // these three not for CurseForge, see item
	Version   *string `json:"version,omitempty"`
	URL       *string `json:"url,omitempty"`
	Loader    string  `json:"loader"`
	Choices   choices `json:"choices"`
	By        string  `json:"by"`
	// Own are the mods that did not come with the pack, as they are afterwards.
	// The host has their files already.
	Own []item `json:"own"`
	// Off are refs of mods of the pack that were turned off and stay so.
	Off []string `json:"off,omitempty"`
}

// ---------------------------------------------------------------- comparing

var versionInName = regexp.MustCompile(`[-_+. ]\[?(v|mc)?\d.*$`)

// modWord is a file name without its version, so that two versions of a mod
// that no site knows have the same one.
func modWord(fileName string) string {
	name := strings.TrimSuffix(strings.ToLower(fileName), ".jar")
	return word(versionInName.ReplaceAllString(name, ""))
}

// is reports whether a project, with its file name, is the same mod. Only the
// name can tell if one of them comes from inside a pack.
func (m packMod) is(source, projectID, fileName string) bool {
	if m.Source == source && m.ProjectID == projectID {
		return true
	}
	w := modWord(m.FileName)
	return (m.Source == "manual" || source == "manual") && len(w) >= 3 && w == modWord(fileName)
}

func (m packMod) isRef(r string) bool {
	source, id, _ := strings.Cut(r, ":")
	return m.is(source, id, id) // the id is the file name if it is a manual one
}

// twin finds a mod of a pack in what came with the version before.
func (p *pack) twin(m packMod, before []item) int {
	if at := find(before, m.Source, m.ProjectID); at >= 0 {
		return at
	}
	return slices.IndexFunc(before, func(i item) bool {
		return m.is(i.Source, i.ProjectID, i.FileName) && !slices.ContainsFunc(p.mods, func(o packMod) bool { return o.ref() == i.ref() })
	})
}

// fromPack returns what came with the modpack, and what did not.
func fromPack(list []item) (pack, own []item) {
	for _, i := range list {
		if i.FromModpack {
			pack = append(pack, i)
		} else {
			own = append(own, i)
		}
	}
	return pack, own
}

// keep marks the mods that the server has already, so that nobody has to
// download them again.
func (p *pack) keep(before []item) {
	for n := range p.mods {
		m := &p.mods[n]
		at := find(before, m.Source, m.ProjectID)
		if at < 0 || before[at].FileName != m.FileName || before[at].SHA256 == "" {
			continue
		}
		i := before[at]
		same := m.VersionID == i.VersionID
		if m.Source == "manual" {
			// A file from elsewhere comes with other hashes than the one that is stored.
			same = m.SHA256 == i.SHA256 || m.SHA256 == "" && m.Size == i.Size
		}
		if same {
			m.kept, m.SHA256, m.Size = true, i.SHA256, i.Size
			m.from.ManualURL = ""
			m.InstalledBy, m.InstalledAt = i.InstalledBy, i.InstalledAt
		}
	}
}

// withOwn adds the mods that did not come with the pack to those that did.
func withOwn(list, own []item) []item {
	out := slices.Clone(list)
	for _, i := range own {
		if at := find(out, i.Source, i.ProjectID); at >= 0 {
			out[at].Locked = i.Locked // the pack brings the forwarding mod itself
			out[at].Enabled = out[at].Enabled || i.Locked
			continue
		}
		taken := func(name string) bool {
			return slices.ContainsFunc(out, func(o item) bool { return strings.EqualFold(o.FileName, name) })
		}
		for base, prefix := i.FileName, "own-"; taken(i.FileName); prefix += "own-" {
			i.FileName = jarName(base, prefix)
		}
		out = append(out, i)
	}
	return out
}

// replacedBy reports whether the pack now brings a mod that somebody had added.
func replacedBy(i item, mods []packMod) bool {
	return !i.Locked && slices.ContainsFunc(mods, func(m packMod) bool {
		return m.is(i.Source, i.ProjectID, i.FileName) || i.ProjectName != nil && m.label() != "" && word(m.label()) == word(*i.ProjectName)
	})
}

// ---------------------------------------------------------------- versions

func errNoPack(name string) error {
	return httpapi.Conflict("wrong_state", name+" was not made from a modpack")
}

// packOf returns a server and the modpack that it was made from.
func (s *Service) packOf(ctx context.Context, instanceID string) (server, *installed, error) {
	x, err := getServer(ctx, s.Pool, instanceID)
	if err != nil {
		return x, nil, err
	}
	have, err := loadPack(ctx, s.Pool, *x.VolumeID)
	if err == nil && have == nil {
		err = errNoPack(x.Name)
	}
	return x, have, err
}

// newer returns the versions of a pack that came out after the installed one,
// newest first, and the channel of the installed one. The list leaves out those
// for an older Minecraft, which the world could not go to.
func (s *Service) newer(ctx context.Context, x server, have *installed) (out []packRelease, channel string, err error) {
	if have.Source == uploaded {
		return nil, "", nil // nobody knows which pack it is
	}
	all, err := s.access(ctx, s.Pool)
	if err != nil {
		return nil, "", err
	}
	key, err := s.open(all[have.Source])
	if err != nil {
		return nil, "", err
	}
	list, err := s.packSource(have.Source).packReleases(ctx, key, have.ProjectID)
	if err != nil {
		return nil, "", err
	}
	after := have.At // if its author has taken the installed version back
	if at := slices.IndexFunc(list, func(r packRelease) bool { return r.ID == have.VersionID }); at >= 0 {
		after, channel = list[at].Published, list[at].Channel
	} else if _, r, err := s.packSource(have.Source).packRelease(ctx, key, have.ProjectID, have.VersionID); err == nil {
		after, channel = r.Published, r.Channel
	}
	for _, r := range list {
		if r.ID != have.VersionID && r.Published.After(after) && (r.Minecraft == "" || x.Version == nil || compareVersions(r.Minecraft, *x.Version) >= 0) {
			out = append(out, r)
		}
	}
	slices.SortStableFunc(out, func(a, b packRelease) int { return b.Published.Compare(a.Published) })
	return out, channel, nil
}

// problemOn is problem for a server that exists. Its loader has to stay.
func (r packRelease) problemOn(x server) *string {
	if r.Loader != "" && !strings.EqualFold(r.Loader, x.Software) {
		return new("loader")
	}
	return r.problem()
}

func (s *Service) listModpackUpdates(q *httpapi.Request) (any, error) {
	x, have, err := s.packOf(q.Context(), q.ID())
	if err != nil {
		return nil, err
	}
	list, _, err := s.newer(q.Context(), x, have)
	if err != nil {
		return nil, err
	}
	items := []obj{}
	for _, r := range list {
		items = append(items, r.view(r.problemOn(x)))
	}
	return httpapi.List[obj]{Items: items}, nil
}

// ModpackUpdate returns the newest version of the pack of a server if it is
// newer than the installed one, and the site if that did not answer. Test
// versions only count for a server that has one.
func (s *Service) ModpackUpdate(ctx context.Context, instanceID string) (*lifecycle.PluginUpdate, string, error) {
	x, err := getServer(ctx, s.Pool, instanceID)
	if err != nil {
		return nil, "", err
	}
	have, err := loadPack(ctx, s.Pool, *x.VolumeID)
	if err != nil || have == nil || have.Source == uploaded {
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, fitTimeout)
	defer cancel()
	list, channel, err := s.newer(ctx, x, have)
	var known *httpapi.Error
	if errors.As(err, &known) {
		if known.Code == "source_unavailable" || known.Code == "rate_limited" {
			return nil, s.packSource(have.Source).site().name, nil
		}
		return nil, "", nil // without a key or the project, there is nothing to ask for
	}
	if err != nil {
		return nil, "", err
	}
	at := slices.IndexFunc(list, func(r packRelease) bool {
		return r.problemOn(x) == nil && (r.Channel == "release" || channel != "" && channel != "release")
	})
	if at < 0 {
		return nil, "", nil
	}
	return &lifecycle.PluginUpdate{VersionID: list[at].ID, VersionName: list[at].Name}, "", nil
}

// ---------------------------------------------------------------- checking

// packPlan is a version that a server could go to. Its mods are marked with what
// happens to them.
type packPlan struct {
	server
	r       record
	have    *installed
	pack    *pack
	removed []item // of the version before, and not in this one
	own     []item
	image   lifecycle.ModpackImage
}

// planPack reads another version of the pack of a server. The caller drops
// the pack when it is done.
func (s *Service) planPack(ctx context.Context, instanceID, projectID, versionID string, target packTarget) (_ *packPlan, err error) {
	x, have, err := s.packOf(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	if have.Source != uploaded {
		projectID = have.ProjectID
	}
	if versionID == have.VersionID {
		return nil, httpapi.Conflict("wrong_state", x.Name+" already runs this version of the modpack")
	}
	p, err := s.readPack(ctx, have.Source, projectID, versionID, target)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			p.drop()
		}
	}()
	if p.Software != x.Software {
		return nil, unsupportedPack("This version is made for another loader than the one of " + x.Name + ". Its world and settings do not carry over, so make a new server from it")
	}
	out := &packPlan{server: x, have: have, pack: p}
	if out.image, err = s.Servers.CheckModpack(ctx, x.ID, p.Minecraft); err != nil {
		return nil, err
	}
	if have.Source != uploaded {
		list, _, err := s.newer(ctx, x, have)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(list, func(r packRelease) bool { return r.ID == versionID }) {
			return nil, httpapi.Conflict("wrong_state", "This version is older than the one that "+x.Name+" runs. Restore a backup to go back")
		}
	}
	if out.r, err = load(ctx, s.Pool, *x.VolumeID); err != nil {
		return nil, err
	}
	before, own := fromPack(out.r.base())
	out.own = own
	p.keep(before)
	seen := map[string]bool{}
	for n := range p.mods {
		m := &p.mods[n]
		if at := p.twin(*m, before); at >= 0 {
			seen[before[at].ref()] = true
			m.install, m.change, m.off = true, "updated", !before[at].Enabled
			if m.kept {
				m.change = "same"
			}
			continue
		}
		m.change = "new"
		// What was there once and is gone now was removed by somebody.
		m.leftOut = slices.ContainsFunc(slices.Concat(have.Choices.LeftOut, have.Choices.Mods), m.isRef)
		m.install = !m.leftOut && !m.clientOnly
	}
	for _, i := range before {
		if !seen[i.ref()] {
			out.removed = append(out.removed, i)
		}
	}
	return out, nil
}

// divide returns the own mods that stay, and those that the chosen ones replace.
func (p *packPlan) divide(chosen func(m packMod) bool) (stay, replaced []item) {
	mods := slices.DeleteFunc(slices.Clone(p.pack.mods), func(m packMod) bool { return !chosen(m) })
	for _, i := range p.own {
		if replacedBy(i, mods) {
			replaced = append(replaced, i)
		} else {
			stay = append(stay, i)
		}
	}
	return stay, replaced
}

func (s *Service) checkModpackUpdate(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	text := func(name string) string {
		if v := q.Query(name); v != nil {
			return *v
		}
		return ""
	}
	plan, err := s.planPack(ctx, q.ID(), text("project_id"), text("version_id"), packTarget{text("software"), text("minecraft_version"), text("loader_version")})
	if err != nil {
		return nil, err
	}
	p := plan.pack
	defer p.drop()
	mods := []obj{}
	for _, m := range p.mods {
		o := m.view(m.install)
		o["change"] = m.change
		if m.leftOut {
			o["reason"] = "left_out"
		} else if m.install {
			o["reason"] = nil
		}
		mods = append(mods, o)
	}
	refs := func(list []item) []obj {
		out := []obj{}
		for _, i := range list {
			out = append(out, obj{"source": i.Source, "project_id": i.ProjectID, "name": i.name()})
		}
		return out
	}
	stay, replaced := plan.divide(func(m packMod) bool { return m.install })
	fits, err := s.fit(ctx, target{p.Software, p.Minecraft}, stay)
	if err != nil {
		return nil, err
	}
	return obj{"source": plan.have.Source, "project_id": p.project.ID, "version_id": p.release.ID, "name": p.project.Name, "version_name": p.release.Name, "url": null(p.project.URL),
		"minecraft_version": p.Minecraft, "loader_version": p.Loader, "upgrades_world": plan.image.Upgrade, "image": plan.image.Image, "new_image": plan.image.New,
		"mods": mods, "removed": refs(plan.removed), "replaced": refs(replaced), "plugins": fits}, nil
}

// ---------------------------------------------------------------- starting

func (s *Service) updateModpack(q *httpapi.Request) (any, error) {
	in := struct {
		packPicks
		ProjectID      string                   `json:"project_id"`
		VersionID      string                   `json:"version_id"`
		Software       string                   `json:"software"`
		Minecraft      string                   `json:"minecraft_version"`
		Loader         string                   `json:"loader_version"`
		Plugins        []lifecycle.PluginChange `json:"plugin_changes"`
		AcceptUpgrade  bool                     `json:"accept_world_upgrade"`
		WarningSeconds int                      `json:"warning_seconds"`
		Message        *string                  `json:"message"`
	}{WarningSeconds: 30}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	plan, err := s.planPack(ctx, q.ID(), in.ProjectID, in.VersionID, packTarget{in.Software, in.Minecraft, in.Loader})
	if err != nil {
		return nil, err
	}
	p, x := plan.pack, plan.server
	defer p.drop()
	if plan.image.Upgrade && !in.AcceptUpgrade {
		return nil, httpapi.Conflict("world_upgrade_not_confirmed", "This version runs on Minecraft "+p.Minecraft+", and the world is from "+*x.Version+". Loading it on a newer version cannot be undone")
	}
	if err := x.available(); err != nil {
		return nil, err
	}
	c, err := s.choose(p, in.packPicks)
	if err != nil {
		return nil, err
	}
	chosen := func(m packMod) bool { return slices.Contains(c.Mods, m.ref()) }

	// Files of the own mods are sent before the server is touched. There are few.
	stay, _ := plan.divide(chosen)
	x.Version = &p.Minecraft
	own, fetches, names, err := s.plan(ctx, x, stay, in.Plugins, q.User.ID)
	if err != nil {
		return nil, err
	}
	up := packUpdate{Source: plan.have.Source, ProjectID: p.project.ID, VersionID: in.VersionID, Loader: p.Loader, Choices: c, By: q.User.ID}
	if up.Source != "curseforge" {
		up.Name, up.Version, up.URL = null(p.project.Name), null(p.release.Name), null(p.project.URL)
	}
	// What a pack lacks itself is the choice of its author.
	after := []item{}
	for _, m := range p.mods {
		if chosen(m) {
			i := m.item
			i.Requires, i.Enabled = nil, !m.off
			after = append(after, i)
			if m.off {
				up.Off = append(up.Off, m.ref())
			}
		}
	}
	if err := s.checkNeeds(ctx, x, plan.r.base(), withOwn(after, own), names); err != nil {
		return nil, err
	}
	if err := s.checkLocked(ctx, x, own, fetches); err != nil {
		return nil, err
	}
	if err := s.deliver(ctx, x, own, fetches); err != nil {
		return nil, err
	}
	if up.Own = own; own == nil {
		up.Own = []item{}
	}
	data, err := json.Marshal(up)
	if err != nil {
		return nil, err
	}
	return s.Servers.UpdateModpack(q, lifecycle.ModpackUpdate{
		InstanceID: x.ID, Version: p.Minecraft, Image: plan.image.Image, Loader: p.Loader, Data: data, WarningSeconds: in.WarningSeconds, Message: in.Message,
		From: plan.have.VersionID, To: in.VersionID,
		Plugins: func(ctx context.Context, tx pgx.Tx) (*jobs.NewJob, error) {
			now, err := load(ctx, tx, *x.VolumeID)
			if err != nil {
				return nil, err
			}
			if !equal(now, plan.r) {
				return nil, errChanged()
			}
			j := now.job(x, up.Own)
			waiting := j.Params.(change)
			waiting.Waiting = true // PrepareUpdate fills in the mods of the pack
			j.Params = waiting
			return &j, nil
		},
	})
}

// ---------------------------------------------------------------- the job

// PrepareUpdate sends everything of the new version to the host while the
// server still runs, and completes the list of the sync_plugins job that follows
// in the same batch.
func (s *Service) PrepareUpdate(ctx context.Context, j jobs.Job, data json.RawMessage, note func(string)) (files, before string, err error) {
	up, err := decode[packUpdate](data)
	if err != nil {
		return "", "", err
	}
	note("Reading the modpack")
	err = diskError(func() error {
		x, have, err := s.packOf(ctx, *j.InstanceID)
		if err != nil {
			return err
		}
		r, err := load(ctx, s.Pool, *x.VolumeID)
		if err != nil {
			return err
		}
		if before, err = s.oldFiles(ctx, x, have); err != nil {
			return err
		}
		next := &installed{Source: up.Source, ProjectID: up.ProjectID, VersionID: up.VersionID, Choices: up.Choices, By: &up.By}
		list, _ := fromPack(r.base())
		mods, sha, err := s.deliverPack(ctx, x.HostID, next, list, note)
		if err != nil {
			return err
		}
		for n := range mods {
			mods[n].Enabled = !slices.Contains(up.Off, mods[n].ref())
		}
		files = sha
		items := withOwn(mods, up.Own)
		return s.write(ctx, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `UPDATE jobs SET params = params - 'waiting' || jsonb_build_object('items', $2::jsonb) WHERE batch_id = $1 AND type = 'sync_plugins' AND state = 'waiting'`, j.BatchID, items)
			if err == nil && tag.RowsAffected() != 1 {
				err = errors.New("the update has no job for its mods")
			}
			return err
		})
	}())
	return files, before, err
}

// packList is where the host keeps what the files of a pack looked like.
const packList = ".craftmatrix-pack.json"

// oldFiles sends the files of the installed version to a host that has no list
// of them, which is so for servers from before there was one. Without either,
// the host keeps a copy of every file that it replaces, so a failure only makes
// more of those.
func (s *Service) oldFiles(ctx context.Context, x server, have *installed) (string, error) {
	c, err := s.Agents.Client(ctx, x.HostID)
	if err != nil {
		return "", hostError(err)
	}
	call, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	res, err := c.Send(call, "GET", "/instances/"+x.ID+"/files/content?"+url.Values{"path": {packList}}.Encode(), nil, nil)
	if err == nil {
		return "", res.Body.Close()
	}
	if refused := (*agentapi.Error)(nil); !errors.As(err, &refused) {
		return "", hostError(err)
	}
	sha, err := func() (string, error) {
		p, err := s.readPack(ctx, have.Source, have.ProjectID, have.VersionID, have.Choices.Target)
		if err != nil {
			return "", err
		}
		defer p.drop()
		return s.sendBundle(ctx, x.HostID, have.Source, p)
	}()
	if err != nil && ctx.Err() == nil {
		slog.Info("the installed version of a modpack cannot be read again", "instance", x.ID, "error", err)
		return "", nil
	}
	return sha, err
}

// Updated records the new version, once the server runs with it.
func (s *Service) Updated(ctx context.Context, tx pgx.Tx, instanceID string, data json.RawMessage, files string) error {
	up, err := decode[packUpdate](data)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE volume_modpacks SET project_id = $2, version_id = $3, project_name = $4, version_name = $5, project_url = $6, loader_version = $7, choices = $8,
			files_sha256 = $9, installed_by = (SELECT id FROM users WHERE id = $10), installed_at = $11
		WHERE volume_id = (SELECT volume_id FROM instances WHERE id = $1)`,
		instanceID, up.ProjectID, up.VersionID, up.Name, up.Version, up.URL, up.Loader, up.Choices, files, up.By, time.Now())
	return err
}
