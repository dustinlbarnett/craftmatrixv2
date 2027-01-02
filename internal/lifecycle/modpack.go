package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// ModpackInstance is what M9 passes on from deployModpack.
type ModpackInstance struct {
	CreateBody
	HostID    string   `json:"host_id"`
	Whitelist []string `json:"initial_whitelist"`
	Operators []string `json:"initial_operators"`

	Pack     string `json:"-"` // what people know it by
	Software string `json:"-"` // fabric, forge or neoforge
	Version  string `json:"-"` // of Minecraft
	Image    string `json:"-"` // from ImageFor
	DiskMB   int64  `json:"-"` // needed on the host
}

// officialImage has a tag for each version of Java.
const officialImage = "docker.io/itzg/minecraft-server:java"

// ImageFor returns the image for a new server that cannot choose its version,
// and whether it is approved already. Old versions of Forge do not start with a
// newer Java than their own, so it has to be exactly the one that Minecraft names.
func (s *Service) ImageFor(ctx context.Context, q db.Querier, software, version string) (image string, approved bool, err error) {
	if !versionPattern.MatchString(version) || !supportsForwarding(software, &version) {
		return "", false, httpapi.Conflict("unsupported_software", fmt.Sprintf("It is made for Minecraft %s. The oldest version that can run here with this loader is %s", version, oldest[software]))
	}
	if s.Versions == nil {
		return "", false, httpapi.Conflict("source_unavailable", "The list of versions is not available")
	}
	java, err := s.Versions.Java(ctx, version)
	if err != nil {
		return "", false, err
	}
	if java == 16 {
		java = 17 // the image with Java 16 gets no updates, and Minecraft 1.17 runs on 17
	}
	image = officialImage + strconv.Itoa(java)
	all, err := column[string](ctx, q, `SELECT reference FROM approved_images WHERE kind = 'server' ORDER BY reference <> $1, created_at, reference`, image)
	if err != nil {
		return "", false, err
	}
	for _, known := range all {
		if m := javaTag.FindStringSubmatch(known); m != nil && m[1] == strconv.Itoa(java) {
			return known, true, nil
		}
	}
	return image, false, nil
}

// CreateModpack is deployInstance for M9. It writes everything in the caller's
// transaction, which must be rolled back after an error, except for the audit
// event of deployModpack. Call AfterCommit with the result once it is
// committed. The files come from Modpacks when the job runs.
func (s *Service) CreateModpack(q *httpapi.Request, tx pgx.Tx, in ModpackInstance) (Accepted, error) {
	t, err := s.ownTemplate(q.Context(), tx, in.Pack, in.Software, in.Version, in.Image, *in.MemoryMB)
	if err != nil {
		return Accepted{}, err
	}
	return s.create(q, tx, creation{CreateBody: in.CreateBody, template: &t, hostID: in.HostID, source: "new", diskMB: &in.DiskMB,
		params: params{Whitelist: in.Whitelist, Operators: in.Operators}})
}

// ownTemplate takes the place of the template that people choose, and approves
// the image. It is archived, so it is only there for the history, as if
// somebody had deleted it since.
func (s *Service) ownTemplate(ctx context.Context, tx pgx.Tx, name, software, version, image string, memoryMB int) (template, error) {
	t := template{Name: name, Kind: "server", Software: software, Version: &version, MemoryMB: memoryMB, StopTimeout: 120}
	if _, err := tx.Exec(ctx, `INSERT INTO approved_images (reference, kind) VALUES ($1, 'server') ON CONFLICT DO NOTHING`, image); err != nil {
		return t, err
	}
	err := tx.QueryRow(ctx, `INSERT INTO templates (name, kind, software, minecraft_version, image_id, memory_mb, stop_timeout_seconds, archived_at)
		SELECT $1, kind, $2, $3, id, $4, $5, now() FROM approved_images WHERE reference = $6 AND kind = 'server' RETURNING id, image_id`,
		t.Name, t.Software, t.Version, t.MemoryMB, t.StopTimeout, image).Scan(&t.ID, &t.ImageID)
	return t, err
}

// TooOld reports whether servers with this version cannot run here.
func TooOld(software, version string) bool { return !supportsForwarding(software, &version) }

// ---------------------------------------------------------------- updates

// ModpackImage is what a server runs on after a change to another version of its modpack.
type ModpackImage struct {
	Image   string
	New     bool // another one than now, because Minecraft needs another Java
	Upgrade bool // the world is loaded by a newer Minecraft
}

// CheckModpack refuses a version of Minecraft that a server with a modpack
// cannot go to.
func (s *Service) CheckModpack(ctx context.Context, instanceID, version string) (out ModpackImage, err error) {
	i, err := getInstance(ctx, s.Pool, instanceID)
	if err != nil {
		return out, err
	}
	var agent *string
	if err := s.Pool.QueryRow(ctx, `SELECT agent_version FROM hosts WHERE id = $1`, i.HostID).Scan(&agent); err != nil {
		return out, err
	}
	if s.AgentOutdated != nil && s.AgentOutdated(agent) {
		return out, httpapi.Conflict("agent_outdated", "The agent on this host is too old for this. Update it on the host's page")
	}
	now, err := s.imageOf(ctx, i.ID)
	if err != nil {
		return out, err
	}
	out.Image = now
	switch c := CompareVersions(version, *i.Version); {
	case c == 0:
		return out, nil
	case c < 0:
		return out, httpapi.Conflict("world_downgrade", "This version of the modpack is for Minecraft "+version+", and the world is from "+*i.Version+". A world cannot go to an older version")
	}
	out.Upgrade = true
	want, _, err := s.ImageFor(ctx, s.Pool, i.Software, version)
	if err != nil {
		return out, err
	}
	// An image of somebody's own may not say which Java it has. The health check decides then.
	if a, b := javaTag.FindStringSubmatch(now), javaTag.FindStringSubmatch(want); a != nil && b != nil && a[1] != b[1] {
		out.Image, out.New = want, true
	}
	return out, nil
}

// ModpackUpdate is what M9 passes on from updateModpack.
type ModpackUpdate struct {
	InstanceID             string
	Version, Image, Loader string
	From, To               string          // ids of the versions of the pack
	Data                   json.RawMessage // for Modpacks, without secrets
	Plugins                PluginJob       // never nil, and returns a job
	WarningSeconds         int
	Message                *string
}

// UpdateModpack moves a server to another version of its modpack. It is a change
// of the version with other files, and is undone like one.
func (s *Service) UpdateModpack(q *httpapi.Request, in ModpackUpdate) (out jobs.BatchView, err error) {
	err = s.write(q.Context(), func(tx pgx.Tx) error {
		i, err := lockInstance(q.Context(), tx, in.InstanceID)
		if err != nil {
			return err
		}
		out, err = s.startVersionChange(q, tx, i, versionChange{Version: in.Version, Image: in.Image, Plugins: in.Plugins, Pack: &in,
			WarningSeconds: in.WarningSeconds, Message: in.Message})
		return err
	})
	if err == nil {
		s.changed(in.InstanceID)
	}
	return out, err
}

// packChange is what configure_instance stores about a modpack.
type packChange struct {
	Data   json.RawMessage `json:"data"`
	Loader string          `json:"loader"`
	Files  string          `json:"files,omitempty"` // set by preparePack
	Old    string          `json:"old,omitempty"`
}

func (c packChange) request(spec *instanceSpec, body obj) error {
	if c.Files == "" {
		return errors.New("the files of the modpack were not sent")
	}
	if spec.LoaderVersion = nil; c.Loader != "" {
		spec.LoaderVersion = &c.Loader
	}
	body["pack_files"] = c.Files
	if c.Old != "" {
		body["old_pack_files"] = c.Old
	}
	return nil
}

// preparePack runs before the first job of a batch that updates a modpack.
func (s *Service) preparePack(ctx context.Context, j jobs.Job, note func(string)) error {
	p, err := decode[params](j.Params)
	if err != nil || !p.GetPack {
		return err
	}
	const last = `batch_id = $1 AND type = 'configure_instance' AND state = 'waiting'`
	var data json.RawMessage
	if err := s.Pool.QueryRow(ctx, `SELECT params -> 'pack' -> 'data' FROM jobs WHERE `+last, j.BatchID).Scan(&data); err != nil {
		return err
	}
	files, old, err := s.Modpacks.PrepareUpdate(ctx, j, data, note)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `UPDATE jobs SET params = jsonb_set(params, '{pack}', params -> 'pack' || jsonb_build_object('files', $2::text, 'old', $3::text)) WHERE `+last, j.BatchID, files, old)
	return err
}
