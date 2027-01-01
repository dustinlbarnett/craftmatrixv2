package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"craftmatrix/internal/hosts"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// item is a row of volume_plugins. It is also stored with jobs.
type item struct {
	Source      string    `json:"source"`
	ProjectID   string    `json:"project_id"`
	VersionID   string    `json:"version_id"`
	ProjectName *string   `json:"project_name,omitempty"`
	VersionName *string   `json:"version_name,omitempty"`
	URL         *string   `json:"project_url,omitempty"`
	FileName    string    `json:"file_name"`
	Size        int64     `json:"size_bytes"`
	SHA256      string    `json:"sha256"`
	Enabled     bool      `json:"enabled"`
	Locked      bool      `json:"locked,omitempty"`
	Requires    []string  `json:"requires"`
	FromModpack bool      `json:"from_modpack,omitempty"`
	InstalledBy *string   `json:"installed_by,omitempty"` // null for what the platform added by itself
	InstalledAt time.Time `json:"installed_at"`
}

func ref(source, projectID string) string { return source + ":" + projectID }

func (i item) ref() string { return ref(i.Source, i.ProjectID) }

// name is what people know the plugin by, as far as we may store that.
func (i item) name() string {
	if i.ProjectName != nil {
		return *i.ProjectName
	}
	return i.FileName
}

// folder is set for an extension, which Geyser loads and not the proxy.
func (i item) folder() string {
	if i.Source == geyserMC && i.ProjectID == broadcast {
		return "Geyser-Velocity/extensions"
	}
	return ""
}

func find(list []item, source, projectID string) int {
	return slices.IndexFunc(list, func(i item) bool { return i.Source == source && i.ProjectID == projectID })
}

// file is what the host needs to know.
func (i item) file() lifecycle.PluginFile {
	return lifecycle.PluginFile{FileName: i.FileName, SHA256: i.SHA256, Enabled: i.Enabled, Folder: i.folder()}
}

func files(list []item) []lifecycle.PluginFile {
	out := []lifecycle.PluginFile{}
	for _, i := range list {
		out = append(out, i.file())
	}
	slices.SortFunc(out, func(a, b lifecycle.PluginFile) int { return strings.Compare(a.FileName, b.FileName) })
	return out
}

// record is what the database knows about the plugins of a volume.
type record struct {
	Revision, Applied int
	State             string // applied, staged or failed
	Error             *string
	Active, Staged    []item
}

// base is the list that a new change builds on.
func (r record) base() []item {
	if r.State == "staged" {
		return r.Staged
	}
	return r.Active
}

// withDeploy reports that the staged list belongs to a deploy or import, whose
// files have no revision of their own.
func (r record) withDeploy() bool { return r.State == "staged" && r.Revision == r.Applied }

// load reads the record. A volume without plugins has an empty one.
func load(ctx context.Context, q db.Querier, volumeID string) (record, error) {
	r := record{State: "applied", Active: []item{}, Staged: []item{}}
	err := q.QueryRow(ctx, `SELECT revision, applied_revision, state, error_message FROM plugin_syncs WHERE volume_id = $1`, volumeID).
		Scan(&r.Revision, &r.Applied, &r.State, &r.Error)
	if db.NotFound(err) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	rows, err := q.Query(ctx, `SELECT list, source, project_id, version_id, project_name, version_name, project_url, file_name, size_bytes, sha256,
		enabled, locked, requires, from_modpack, installed_by, installed_at FROM volume_plugins WHERE volume_id = $1 ORDER BY lower(coalesce(project_name, file_name)), source, project_id`, volumeID)
	if err != nil {
		return r, err
	}
	var i item
	var list string
	_, err = pgx.ForEachRow(rows, []any{&list, &i.Source, &i.ProjectID, &i.VersionID, &i.ProjectName, &i.VersionName, &i.URL, &i.FileName, &i.Size, &i.SHA256,
		&i.Enabled, &i.Locked, &i.Requires, &i.FromModpack, &i.InstalledBy, &i.InstalledAt}, func() error {
		x := i
		x.InstalledAt, x.Requires = i.InstalledAt.UTC(), slices.Clone(i.Requires)
		if list == "active" {
			r.Active = append(r.Active, x)
		} else {
			r.Staged = append(r.Staged, x)
		}
		return nil
	})
	return r, err
}

// store replaces the whole record.
func (r record) store(ctx context.Context, tx pgx.Tx, volumeID string) error {
	if r.State == "applied" {
		r.Staged = nil
	}
	if r.State != "failed" {
		r.Error = nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO plugin_syncs (volume_id, revision, applied_revision, state, error_message) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (volume_id) DO UPDATE SET revision = excluded.revision, applied_revision = excluded.applied_revision, state = excluded.state,
			error_message = excluded.error_message, updated_at = now()`, volumeID, r.Revision, r.Applied, r.State, r.Error); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM volume_plugins WHERE volume_id = $1`, volumeID); err != nil {
		return err
	}
	for name, list := range map[string][]item{"active": r.Active, "staged": r.Staged} {
		for _, i := range list {
			// The person may have been deleted since.
			if _, err := tx.Exec(ctx, `INSERT INTO volume_plugins (volume_id, list, source, project_id, version_id, project_name, version_name, project_url, file_name,
					size_bytes, sha256, enabled, locked, requires, from_modpack, installed_by, installed_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, coalesce($14::text[], '{}'), $15, (SELECT id FROM users WHERE id = $16), $17)`, volumeID, name, i.Source, i.ProjectID,
				i.VersionID, i.ProjectName, i.VersionName, i.URL, i.FileName, i.Size, i.SHA256, i.Enabled, i.Locked, i.Requires, i.FromModpack, i.InstalledBy, i.InstalledAt); err != nil {
				return err
			}
		}
	}
	return nil
}

// use makes the staged list the active one, because the host runs with it.
func (r *record) use() {
	switch r.State {
	case "staged":
		r.Active, r.State, r.Applied = r.Staged, "applied", r.Revision
	case "applied":
		r.Applied = r.Revision
	}
}

func (r *record) fail(message string) {
	if message == "" {
		message = "The server did not start with these plugins"
	}
	r.State, r.Error = "failed", &message
}

// change is what a sync_plugins job stores. The new list reaches our tables
// only when the host has taken it, so a refused job changes nothing.
type change struct {
	Revision int    `json:"revision"`
	Items    []item `json:"items"`
	Restart  bool   `json:"restart"`
	Warning  int    `json:"warning_seconds"`
	// Mods are hashes of forwarding mods that the host may not have yet.
	Mods []string `json:"mods,omitempty"`
	// Waiting is set until the mods of a new version of the modpack are added.
	Waiting bool `json:"waiting,omitempty"`
}

func (r record) job(x server, items []item) jobs.NewJob {
	return jobs.NewJob{Type: "sync_plugins", HostID: x.HostID, InstanceID: x.ID, VolumeID: *x.VolumeID,
		Params: change{Revision: r.Revision + 1, Items: items}}
}

func (s *Service) request(ctx context.Context, _ db.Querier, j jobs.Job) (any, error) {
	c, err := decode[change](j.Params)
	if err != nil {
		return nil, err
	}
	if c.Waiting {
		return nil, errors.New("the list of mods is not complete")
	}
	for _, sha := range c.Mods {
		at := slices.IndexFunc(c.Items, func(i item) bool { return i.SHA256 == sha })
		if err := s.sendMod(ctx, j.HostID, c.Items[at]); err != nil {
			return nil, err
		}
	}
	return obj{"action": j.Type, "instance_id": j.InstanceID, "revision": c.Revision, "plugins": files(c.Items),
		"restart": c.Restart, "warning_seconds": c.Warning}, nil
}

// inUse reads which list a job has put to use, if any.
func inUse(o jobs.Outcome) int {
	var r struct {
		Revision int `json:"plugins_revision"`
	}
	if o.State == jobs.Succeeded && len(o.Result) > 0 {
		json.Unmarshal(o.Result, &r)
	}
	return r.Revision
}

const rolledBack = "config_rolled_back"

// synced stores the outcome of a sync_plugins job.
func (s *Service) synced(ctx context.Context, tx pgx.Tx, j jobs.Job, o jobs.Outcome) error {
	if o.State != jobs.Succeeded && o.State != jobs.Failed {
		return nil
	}
	c, err := decode[change](j.Params)
	if err != nil {
		return err
	}
	// The host keeps the list as soon as this step is done, whatever follows.
	// If the agent was interrupted, that is not known. We then expect the
	// list, and learn at the next start if the host has dropped it.
	var taken bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM job_steps WHERE job_id = $1 AND name = 'check_files' AND state = 'succeeded')`, j.ID).Scan(&taken); err != nil {
		return err
	}
	if !taken && o.State != jobs.Succeeded && o.Code != "agent_restarted" {
		return nil
	}
	r, err := load(ctx, tx, *j.VolumeID)
	if err != nil {
		return err
	}
	same := slices.Equal(files(r.Active), files(c.Items))
	r.Revision, r.Staged, r.State = c.Revision, c.Items, "staged"
	switch {
	case o.Code == rolledBack:
		r.fail(o.Message)
	case inUse(o) == c.Revision:
		r.use()
	case same: // a change was taken back before it was used
		r.Active, r.State = c.Items, "applied"
	}
	return r.store(ctx, tx, *j.VolumeID)
}

// Started is lifecycle.Config.Started. Every start uses the staged files.
func (s *Service) Started(ctx context.Context, tx pgx.Tx, j jobs.Job, o jobs.Outcome) error {
	volume := j.VolumeID
	if volume == nil {
		if err := tx.QueryRow(ctx, `SELECT volume_id FROM instances WHERE id = $1`, j.InstanceID).Scan(&volume); err != nil && !db.NotFound(err) {
			return err
		}
	}
	if volume == nil {
		return nil
	}
	r, err := load(ctx, tx, *volume)
	if err != nil {
		return err
	}
	switch {
	case j.Type == "deploy" || j.Type == "import":
		if r.State == "applied" {
			return nil
		}
		// What was staged for an earlier instance on this volume is gone from
		// the host. If the deployment failed, so are the files it brought.
		if r.withDeploy() && o.State == jobs.Succeeded {
			r.use()
		} else {
			r.State, r.Applied = "applied", r.Revision
		}
	case inUse(o) > 0 && inUse(o) == r.Revision && r.Applied < r.Revision:
		r.use()
	case r.State == "staged" && o.Code == rolledBack:
		r.fail(o.Message)
	case r.State == "staged" && o.State == jobs.Succeeded && inUse(o) == 0 && (j.Type == "start" || j.Type == "restart"):
		r.fail("The host no longer has this change. The server may have failed to start with it after a reboot")
	default:
		return nil
	}
	return r.store(ctx, tx, *volume)
}

// Observe is for hosts.Service.Observe. After a reboot, a host starts its
// servers with the staged files without being asked. A running job is left
// alone, because it may still undo them.
func (s *Service) Observe(ctx context.Context, tx pgx.Tx, report hosts.Report) error {
	ids, revisions := []string{}, []int{}
	for _, i := range report.Status.Instances {
		if i.PluginsRevision > 0 {
			ids, revisions = append(ids, i.InstanceID), append(revisions, i.PluginsRevision)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT i.volume_id::text FROM unnest($2::uuid[], $3::integer[]) AS x (id, revision)
		JOIN instances i ON i.id = x.id AND i.host_id = $1
		JOIN plugin_syncs p ON p.volume_id = i.volume_id AND p.revision = x.revision AND p.applied_revision < p.revision AND p.state <> 'failed'
		WHERE NOT EXISTS (SELECT FROM jobs WHERE instance_id = i.id AND state IN ('queued', 'running', 'disconnected'))`, report.HostID, ids, revisions)
	if err != nil {
		return err
	}
	volumes, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, v := range volumes {
		r, err := load(ctx, tx, v)
		if err != nil {
			return err
		}
		r.use()
		if err := r.store(ctx, tx, v); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------- backups

var _ lifecycle.PluginLists = (*Service)(nil)

// Snapshot is what a backup keeps about its plugins.
func (s *Service) Snapshot(ctx context.Context, q db.Querier, volumeID string) (json.RawMessage, error) {
	r, err := load(ctx, q, volumeID)
	if err != nil {
		return nil, err
	}
	return json.Marshal(r.Active)
}

func fromSnapshot(raw json.RawMessage) ([]item, error) {
	if len(raw) == 0 {
		return []item{}, nil
	}
	return decode[[]item](raw)
}

// needed reports whether a plugin has to stay while a server is behind a proxy,
// or while a proxy lets Bedrock players join.
func needed(software string, i item) bool {
	if software == "velocity" {
		return i.Source == geyserMC
	}
	return i.Source == "modrinth" && i.ProjectID == forwardingMods[software]
}

func (s *Service) Fits(software string, snapshot json.RawMessage, on bool) error {
	want := 1
	if software == "velocity" {
		want = len(bedrockPlugins)
	} else if forwardingMods[software] == "" {
		return nil
	}
	list, err := fromSnapshot(snapshot)
	if err != nil {
		return err
	}
	has := 0
	for _, i := range list {
		if i.Enabled && needed(software, i) && i.ProjectID != broadcast {
			has++
		}
	}
	switch {
	case software == "velocity" && on && has < want:
		return httpapi.Conflict("missing_dependency", "The backup is from before Bedrock players could join, and lacks the plugins for it. Turn that off for this proxy, restore, and then turn it on again")
	case software == "velocity":
		return nil // without a port, the plugins do no harm
	case on && has < want:
		return httpapi.Conflict("missing_dependency", "The backup is from before the server was behind a proxy, and lacks the mod for it. Take the server out from behind its proxy, restore, and then put it back")
	case !on && has > 0:
		return httpapi.Conflict("wrong_state", "The backup is from when the server was behind a proxy, and nobody could join without one. Put the server behind a proxy first")
	}
	return nil
}

func (s *Service) NextRevision(ctx context.Context, q db.Querier, volumeID string) (int, error) {
	r, err := load(ctx, q, volumeID)
	return r.Revision + 1, err
}

func (s *Service) Restored(ctx context.Context, tx pgx.Tx, volumeID, software string, snapshot json.RawMessage, on bool, revision int) error {
	list, err := fromSnapshot(snapshot)
	if err != nil {
		return err
	}
	for i := range list {
		list[i].Locked = on && list[i].Enabled && needed(software, list[i])
	}
	return record{Revision: revision, Applied: revision, State: "applied", Active: list}.store(ctx, tx, volumeID)
}
