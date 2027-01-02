package lifecycle

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// Versions knows which releases there are. M11 implements it.
type Versions interface {
	// Newest is the version of Bedrock servers that Mojang offers.
	Newest(ctx context.Context) (string, error)
	// Has reports whether the server software supports a Minecraft version.
	Has(ctx context.Context, software, version string) (bool, error)
	// Java is the oldest Java that a Minecraft version runs on.
	Java(ctx context.Context, version string) (int, error)
}

// PluginChange has the schema of the same name.
type PluginChange struct {
	Action    string `json:"action"`
	Source    string `json:"source"`
	ProjectID string `json:"project_id"`
	VersionID string `json:"version_id"`
}

// PluginFit is an entry of VersionCheck.plugins.
type PluginFit struct {
	Source    string        `json:"source"`
	ProjectID string        `json:"project_id"`
	Name      string        `json:"name"`
	Enabled   bool          `json:"enabled"`
	Locked    bool          `json:"locked"`
	Fit       string        `json:"fit"` // fits, update, missing or unknown
	Update    *PluginUpdate `json:"update"`
}

type PluginUpdate struct {
	VersionID   string `json:"version_id"`
	VersionName string `json:"version_name"`
}

// PluginJob returns the job that changes the plugins, or nil if there is
// nothing to change. It refuses if they were changed in the meantime.
type PluginJob func(ctx context.Context, tx pgx.Tx) (*jobs.NewJob, error)

// AddPlugins records plugins for the empty volume of a new instance.
type AddPlugins func(ctx context.Context, tx pgx.Tx, volumeID string) error

// versionBefore is what a failed change_version puts back.
type versionBefore struct {
	Running bool   `json:"running"`
	Backup  string `json:"backup"`
	Version string `json:"version"`
}

// checkNewer refuses a version that a server cannot go to.
func (s *Service) checkNewer(ctx context.Context, i instance, version string) error {
	if i.Kind != "server" || i.Version == nil {
		return httpapi.Conflict("wrong_state", "A proxy has no Minecraft version. It gets the newest Velocity when it restarts")
	}
	switch c := CompareVersions(version, *i.Version); {
	case c == 0:
		return httpapi.Conflict("wrong_state", i.Name+" already runs Minecraft "+version)
	case c < 0:
		return httpapi.Conflict("world_downgrade", "A world cannot go to an older version. Restore a backup from Minecraft "+version+" instead")
	}
	var pack bool
	if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM volume_modpacks WHERE volume_id = $1)`, i.VolumeID).Scan(&pack); err != nil {
		return err
	}
	if pack {
		return httpapi.Conflict("wrong_state", i.Name+" runs a modpack that is made for Minecraft "+*i.Version)
	}
	if s.Versions == nil {
		return httpapi.Conflict("source_unavailable", "The list of versions is not available")
	}
	ok, err := s.Versions.Has(ctx, i.Software, version)
	if err == nil && !ok {
		err = httpapi.Conflict("unsupported_software", fmt.Sprintf("There is no Minecraft %s for %s servers", version, i.Software))
	}
	return err
}

// javaTag finds the Java version in the tag of an image.
var javaTag = regexp.MustCompile(`:java([0-9]+)`)

// imageFor returns the image that a server needs for a Minecraft version. It is
// the one it has, unless its tag says that its Java is too old.
func (s *Service) imageFor(ctx context.Context, image, version string) (string, error) {
	at := javaTag.FindStringSubmatchIndex(image)
	if at == nil {
		return image, nil // nobody knows, so the health check decides
	}
	need, err := s.Versions.Java(ctx, version)
	if err != nil {
		return "", err
	}
	if have, _ := strconv.Atoi(image[at[2]:at[3]]); have >= need {
		return image, nil
	}
	image = image[:at[2]] + strconv.Itoa(need) + image[at[3]:]
	if !imagePattern.MatchString(image) || regexp.MustCompile(`@sha256:`).MatchString(image) {
		return "", httpapi.Conflict("unsupported_software", fmt.Sprintf("Minecraft %s needs Java %d, and this server is fixed to one build of an image with an older one", version, need))
	}
	return image, nil
}

func (s *Service) imageOf(ctx context.Context, id string) (image string, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT image_reference FROM instances WHERE id = $1`, id).Scan(&image)
	return image, err
}

func (s *Service) checkInstanceVersion(q *httpapi.Request) (any, error) {
	ctx, version := q.Context(), *q.Query("minecraft_version")
	i, err := getInstance(ctx, s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	if err := s.checkNewer(ctx, i, version); err != nil {
		return nil, err
	}
	now, err := s.imageOf(ctx, i.ID)
	if err != nil {
		return nil, err
	}
	image, err := s.imageFor(ctx, now, version)
	if err != nil {
		return nil, err
	}
	plugins := []PluginFit{}
	if s.Plugins != nil && i.Software != "bedrock" {
		if plugins, err = s.Plugins.CheckVersion(ctx, i.ID, version); err != nil {
			return nil, err
		}
	}
	return obj{"minecraft_version": version, "image": image, "new_image": image != now, "plugins": plugins}, nil
}

func (s *Service) changeInstanceVersion(q *httpapi.Request) (any, error) {
	in := struct {
		Version        string         `json:"minecraft_version"`
		AcceptUpgrade  bool           `json:"accept_world_upgrade"`
		Plugins        []PluginChange `json:"plugin_changes"`
		WarningSeconds int            `json:"warning_seconds"`
		Message        *string        `json:"message"`
	}{WarningSeconds: defaultWarning}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	first, err := getInstance(ctx, s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	if err := s.checkNewer(ctx, first, in.Version); err != nil {
		return nil, err
	}
	if !in.AcceptUpgrade {
		return nil, httpapi.Conflict("world_upgrade_not_confirmed", "The world is from Minecraft "+*first.Version+". Loading it on a newer version cannot be undone")
	}
	if err := first.available(); err != nil {
		return nil, err
	}
	if err := first.fits("change_version"); err != nil {
		return nil, err
	}
	change := versionChange{Version: in.Version, WarningSeconds: in.WarningSeconds, Message: in.Message}
	now, err := s.imageOf(ctx, first.ID)
	if err != nil {
		return nil, err
	}
	if change.Image, err = s.imageFor(ctx, now, in.Version); err != nil {
		return nil, err
	}
	// Files are downloaded and sent before the server is touched.
	if s.Plugins != nil && first.Software != "bedrock" {
		if change.Plugins, err = s.Plugins.PrepareVersion(ctx, first.ID, in.Version, in.Plugins, q.User.ID); err != nil {
			return nil, err
		}
	}
	var out jobs.BatchView
	err = s.write(ctx, func(tx pgx.Tx) error {
		i, err := lockInstance(ctx, tx, first.ID)
		if err != nil {
			return err
		}
		if !same(i.Version, first.Version) {
			return httpapi.Conflict("conflict", "The version of "+i.Name+" was changed in the meantime")
		}
		out, err = s.startVersionChange(q, tx, i, change)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.changed(first.ID)
	return out, nil
}

type versionChange struct {
	Version, Image string
	Restore        *backup   // goes back to these files
	Plugins        PluginJob // or changes the plugins
	Pack           *ModpackUpdate
	WarningSeconds int
	Message        *string
}

// startVersionChange stops the server before its backup. So the backup has
// everything that players did, and going back to it loses nothing.
func (s *Service) startVersionChange(q *httpapi.Request, tx pgx.Tx, i instance, c versionChange) (out jobs.BatchView, err error) {
	ctx, by := q.Context(), jobs.ByUser(q)
	if err := i.available(); err != nil {
		return out, err
	}
	if err := i.fits("change_version"); err != nil {
		return out, err
	}
	if i.ProxyID != nil && !supportsForwarding(i.Software, &c.Version) {
		return out, httpapi.Conflict("unsupported_software", "Minecraft "+c.Version+" is too old for a server behind a proxy")
	}
	if _, err := tx.Exec(ctx, `INSERT INTO approved_images (reference, kind) VALUES ($1, 'server') ON CONFLICT (reference) DO NOTHING`, c.Image); err != nil {
		return out, err
	}
	list := []jobs.NewJob{}
	if !i.stopped() {
		list = append(list, jobs.NewJob{Type: "stop", Params: params{WarningSeconds: c.WarningSeconds, Message: c.Message}})
	}
	first, err := newBackup(ctx, tx, i.ID, "before_version_change", nil, copyTo{}, by)
	if err != nil {
		return out, err
	}
	list = append(list, first)
	if c.Restore != nil {
		list = append(list, jobs.NewJob{Type: "restore_backup", VolumeID: *i.VolumeID, Params: params{BackupID: c.Restore.ID, WorldVersion: c.Version}})
	}
	if c.Plugins != nil {
		sync, err := c.Plugins(ctx, tx)
		if err != nil {
			return out, err
		}
		if sync != nil {
			list = append(list, *sync)
		}
	}
	last := params{Version: c.Version, Image: c.Image, Start: true}
	if c.Pack != nil {
		// Everything is downloaded before the first job touches the server.
		p := list[0].Params.(params)
		p.GetPack = true
		list[0].Params = p
		last.Pack = &packChange{Data: c.Pack.Data, Loader: c.Pack.Loader}
	}
	list = append(list, jobs.NewJob{Type: "configure_instance", Params: last})
	for n := range list {
		list[n].HostID, list[n].InstanceID = i.HostID, i.ID
	}
	batch, err := s.Runner.StartBatch(ctx, tx, jobs.NewBatch{Kind: jobs.ChangeVersion, Label: i.Name, Jobs: list,
		Previous: versionBefore{Running: !i.stopped(), Backup: first.Params.(params).BackupID, Version: *i.Version}}, by)
	if err != nil {
		return out, err
	}
	e := audit.By(q, audit.Accepted).On("instance", i.ID, i.Name).With("from", *i.Version).With("to", c.Version).With("image", c.Image).With("batch_id", batch.ID)
	if c.Restore != nil {
		e = e.With("backup_id", c.Restore.ID).With("backup_created_at", c.Restore.CreatedAt.UTC())
	}
	if c.Pack != nil {
		e = e.With("modpack_from", c.Pack.From).With("modpack_to", c.Pack.To)
	}
	if err := e.Write(ctx, tx); err != nil {
		return out, err
	}
	return s.Runner.BatchView(ctx, tx, batch.ID)
}

// rollbackVersion returns the jobs after a version change that failed. The host
// has already returned to the old version, but the world may be upgraded.
func rollbackVersion(b jobs.Batch, done []jobs.Job) ([]jobs.NewJob, error) {
	var before versionBefore
	if err := json.Unmarshal(b.Previous, &before); err != nil {
		return nil, err
	}
	stopped, backedUp, volume := false, false, ""
	for _, j := range done {
		worked := j.State == jobs.Succeeded
		stopped = stopped || j.Type == "stop" && worked
		if j.Type == "backup" {
			backedUp, volume = worked, *j.VolumeID
		}
	}
	job := func(kind string, p params) jobs.NewJob {
		return jobs.NewJob{Type: kind, HostID: done[0].HostID, InstanceID: *done[0].InstanceID, Params: p}
	}
	undo := []jobs.NewJob{}
	if backedUp {
		restore := job("restore_backup", params{BackupID: before.Backup, WorldVersion: before.Version})
		restore.VolumeID = volume
		undo = append(undo, restore)
	}
	switch {
	case before.Running && (stopped || backedUp):
		undo = append(undo, job("start", params{AfterRestore: true}))
	case backedUp:
		// The restore starts a server that the failed version had started.
		undo = append(undo, job("stop", params{}))
	}
	return undo, nil
}

// restoreFailed reports whether the files of a batch could not be put back.
func restoreFailed(ctx context.Context, q db.Querier, batchID *string) (failed bool, err error) {
	err = q.QueryRow(ctx, `SELECT EXISTS (SELECT FROM jobs j JOIN job_batches b ON b.id = j.batch_id WHERE b.id = $1 AND b.rollback IS NOT NULL
		AND j.type = 'restore_backup' AND j.state = 'failed' AND j.params ->> 'backup_id' = b.previous ->> 'backup')`, batchID).Scan(&failed)
	return failed, err
}

// doneVersion stores the version that a server runs after a change, or that
// may have opened its world before the change failed.
func doneVersion(ctx context.Context, tx pgx.Tx, j jobs.Job, p params, worked bool) error {
	if !worked {
		_, err := tx.Exec(ctx, `UPDATE volumes SET minecraft_version = $2 WHERE id = (SELECT volume_id FROM instances WHERE id = $1)
			AND EXISTS (SELECT FROM job_steps WHERE job_id = $3 AND name = 'start' AND state NOT IN ('pending', 'skipped'))`, j.InstanceID, p.Version, j.ID)
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE instances SET minecraft_version = $2, image_digest = CASE WHEN image_reference = $3 THEN image_digest END, image_reference = $3,
		updated_at = now() WHERE id = $1`, j.InstanceID, p.Version, p.Image); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE volumes SET minecraft_version = $2 WHERE id = (SELECT volume_id FROM instances WHERE id = $1)`, j.InstanceID, p.Version)
	return err
}
