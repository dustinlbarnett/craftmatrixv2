package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// PluginLists keeps the plugin list of a volume in step with its files when a
// backup replaces them. M9 implements it.
type PluginLists interface {
	// Snapshot returns the list in use, which is stored with a backup.
	Snapshot(ctx context.Context, q db.Querier, volumeID string) (json.RawMessage, error)
	// Fits refuses a list with which a server would turn its players away: one
	// without the forwarding mod behind a proxy, or one with it elsewhere. For a
	// proxy, on says whether Bedrock players can join, which takes plugins too.
	Fits(software string, snapshot json.RawMessage, on bool) error
	// NextRevision is the number that the list gets when it is restored.
	NextRevision(ctx context.Context, q db.Querier, volumeID string) (int, error)
	// Restored makes the snapshot the list in use, and drops a waiting one.
	Restored(ctx context.Context, tx pgx.Tx, volumeID, software string, snapshot json.RawMessage, on bool, revision int) error

	// CheckVersion says for each plugin whether it runs on another Minecraft
	// version.
	CheckVersion(ctx context.Context, instanceID, version string) ([]PluginFit, error)
	// PrepareVersion sends the files of these changes to the host, for a server
	// that is about to get another Minecraft version.
	PrepareVersion(ctx context.Context, instanceID, version string, changes []PluginChange, userID string) (PluginJob, error)

	// PrepareBedrock sends the plugins to the host with which Bedrock players
	// can join a proxy, with consoles also the one that shows the proxy as the
	// game of a friend. The job installs them, or removes them again.
	PrepareBedrock(ctx context.Context, instanceID string, on, consoles bool, userID string) (PluginJob, error)
	// PrepareNewProxy does the same for a proxy that is about to be made. The
	// deploy job installs what the result records.
	PrepareNewProxy(ctx context.Context, hostID string, consoles bool, userID string) (AddPlugins, error)
	// ForConsoles says whether that last one is in use.
	ForConsoles(ctx context.Context, q db.Querier, volumeID string) (bool, error)
	// PutBack returns the job that brings back a list from Snapshot, or nil if
	// it is in use.
	PutBack(ctx context.Context, tx pgx.Tx, instanceID string, snapshot json.RawMessage) (*jobs.NewJob, error)
}

type backup struct {
	ID          string     `json:"id"`
	HostID      string     `json:"host_id"`
	InstanceID  string     `json:"instance_id"`
	VolumeID    string     `json:"volume_id"`
	Name        string     `json:"name"`
	Kind        string     `json:"kind"`
	Software    string     `json:"software"`
	Version     *string    `json:"minecraft_version"`
	Origin      string     `json:"origin"`
	Note        *string    `json:"note"`
	State       string     `json:"state"`
	Size        *int64     `json:"size_bytes"`
	DeleteAfter *time.Time `json:"delete_after"`
	CreatedBy   string     `json:"created_by"`
	CreatedAt   time.Time  `json:"created_at"`

	OnHost     bool        `json:"on_host"`
	KeepOnHost bool        `json:"keep_on_host"`
	Copy       *backupCopy `json:"copy"`
}

const selectBackups = `SELECT b.id, b.host_id, b.instance_id, b.volume_id, b.name, b.kind, b.software, b.minecraft_version, b.origin, b.note, b.state,
	b.size_bytes, b.delete_after, b.requester_name, b.created_at, b.on_host, b.keep_on_host, CASE WHEN b.storage_id IS NOT NULL THEN
	jsonb_build_object('storage_id', b.storage_id, 'storage_name', (SELECT name FROM backup_storage WHERE id = b.storage_id), 'state', b.copy_state,
		'error', b.copy_error, 'retry_at', b.copy_retry_at) END FROM backups b`

// inUse is true for a backup that an open job still needs, or that a version
// change may have to go back to.
const inUse = `EXISTS (SELECT FROM jobs j LEFT JOIN job_batches x ON x.id = j.batch_id AND x.kind = 'change_version' AND x.state = 'running'
	WHERE (j.finished_at IS NULL OR x.id IS NOT NULL) AND j.type IN ('backup', 'restore_backup', 'restore_files', 'upload_backup', 'deploy') AND j.params ->> 'backup_id' = b.id::text)`

func (s *Service) listBackups(q *httpapi.Request) (any, error) {
	return items(collect[backup](q.Context(), s.Pool, selectBackups+` WHERE NOT b.transfer AND ($1::uuid[] IS NULL OR b.instance_id = ANY($1)) ORDER BY b.created_at DESC, b.id`, q.Servers()))
}

// copyTo says where else a new backup goes. The zero value is nowhere.
type copyTo struct {
	StorageID  *string `json:"storage_id"`
	KeepOnHost *bool   `json:"keep_on_host"` // nil is true
}

// newBackup lists a backup and returns the job that makes it.
func newBackup(ctx context.Context, tx pgx.Tx, instanceID, origin string, note *string, to copyTo, by jobs.Requester) (n jobs.NewJob, err error) {
	var id string
	err = tx.QueryRow(ctx, `INSERT INTO backups (host_id, instance_id, volume_id, name, kind, software, minecraft_version, origin, note, requester_name, schedule_id, storage_id, copy_state, keep_on_host, image_reference)
		SELECT host_id, id, volume_id, name, kind, software, minecraft_version, $2, $3, $4, $5, $6::uuid, CASE WHEN $6::uuid IS NOT NULL THEN 'waiting' END, $6::uuid IS NULL OR coalesce($7, true), image_reference FROM instances WHERE id = $1 RETURNING id, host_id, volume_id`,
		instanceID, origin, note, by.Name, nullID(by.ScheduleID), to.StorageID, to.KeepOnHost).Scan(&id, &n.HostID, &n.VolumeID)
	n.Type, n.InstanceID, n.Params = "backup", instanceID, params{BackupID: id}
	return n, err
}

func (s *Service) createBackup(q *httpapi.Request) (any, error) {
	var in struct {
		Note *string `json:"note"`
		copyTo
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	if in.Note != nil {
		if *in.Note = strings.TrimSpace(*in.Note); *in.Note == "" {
			in.Note = nil
		}
	}
	return s.startJob(q, func(tx pgx.Tx, i instance) (n jobs.NewJob, err error) {
		if err := i.fits("backup"); err != nil {
			return n, err
		}
		if in.StorageID != nil {
			if _, err := lockStorage(q.Context(), tx, *in.StorageID); err != nil {
				return n, err
			}
		}
		return newBackup(q.Context(), tx, i.ID, "manual", in.Note, in.copyTo, jobs.ByUser(q))
	})
}

func requestBackup(_ context.Context, _ db.Querier, j jobs.Job, p params) (any, error) {
	return obj{"action": j.Type, "instance_id": j.InstanceID, "backup_id": p.BackupID}, nil
}

// doneBackup keeps what worked. Of anything else the host may still have a
// file, so the entry stays until the host has confirmed that it is gone.
func (s *Service) doneBackup(ctx context.Context, tx pgx.Tx, j jobs.Job, p params, o jobs.Outcome) error {
	if o.State != jobs.Succeeded {
		_, err := tx.Exec(ctx, `UPDATE backups SET state = 'deleting' WHERE id = $1`, p.BackupID)
		return err
	}
	var result struct {
		Size int64 `json:"size_bytes"`
	}
	if err := json.Unmarshal(o.Result, &result); err != nil {
		return err
	}
	var plugins json.RawMessage
	if s.Plugins != nil {
		var err error
		if plugins, err = s.Plugins.Snapshot(ctx, tx, *j.VolumeID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE backups SET state = 'ready', size_bytes = $2, plugins = $3,
		modpack = (SELECT to_jsonb(p) - 'volume_id' FROM volume_modpacks p WHERE p.volume_id = backups.volume_id),
		delete_after = CASE WHEN origin IN ('before_restore', 'before_version_change', 'before_world_change') THEN now() + $4::interval END WHERE id = $1`, p.BackupID, result.Size, plugins, s.UndoFor); err != nil {
		return err
	}
	s.wakeCopies()
	return retire(ctx, tx, p.BackupID)
}

// retire deletes the backups that a new one of the same schedule replaces. Only
// one that worked takes the place of an older one. If the schedule wants copies
// in a storage, that is one whose copy is ready.
func retire(ctx context.Context, tx pgx.Tx, id string) error {
	_, err := tx.Exec(ctx, `UPDATE backups b SET state = 'deleting' FROM (
			SELECT o.created_at, x.schedule_id, x.volume_id, s.keep, row_number() OVER (ORDER BY o.created_at DESC, o.id) AS nth
			FROM backups x JOIN schedules s ON s.id = x.schedule_id JOIN backups o ON o.schedule_id = x.schedule_id AND o.volume_id = x.volume_id
				AND o.state = 'ready' AND (s.storage_id IS NULL OR o.copy_state = 'ready')
			WHERE x.id = $1) last
		WHERE last.nth = last.keep AND b.schedule_id = last.schedule_id AND b.volume_id = last.volume_id AND b.state = 'ready' AND b.created_at < last.created_at
			AND NOT `+inUse, id)
	return err
}

// lockBackup returns a backup that can be used.
func lockBackup(ctx context.Context, tx pgx.Tx, id string) (backup, error) {
	b, err := one[backup](ctx, tx, "backup", selectBackups+` WHERE b.id = $1 FOR UPDATE OF b`, id)
	if err == nil && b.State != "ready" {
		err = httpapi.Conflict("wrong_state", "This backup is "+map[string]string{"creating": "not finished", "deleting": "being deleted"}[b.State])
	}
	return b, err
}

func (s *Service) deleteBackup(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	var b backup
	err := s.write(ctx, func(tx pgx.Tx) (err error) {
		if b, err = lockBackup(ctx, tx, q.ID()); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE backups b SET state = 'deleting' WHERE id = $1 AND NOT `+inUse, b.ID)
		if err == nil && tag.RowsAffected() == 0 {
			err = httpapi.Conflict("in_use", "This backup is being restored right now")
		}
		if err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).On("backup", b.ID, b.Name).With("created_at", b.CreatedAt.UTC()).Write(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	// The file goes at once if the host is there, or else as soon as it is.
	if err := s.dropBackups(ctx, b.HostID); err != nil {
		slog.Info("a backup is deleted later", "backup", b.ID, "error", err)
	}
	s.wakeCopies()
	return nil, nil
}

// deleteDueBackups deletes what nobody needs any more on hosts that are there.
func (s *Service) deleteDueBackups(ctx context.Context) error {
	if _, err := s.Pool.Exec(ctx, `UPDATE backups b SET state = 'deleting' WHERE state = 'ready' AND delete_after <= now() AND NOT `+inUse); err != nil {
		return err
	}
	list, err := column[string](ctx, s.Pool, `SELECT DISTINCT b.host_id::text FROM backups b JOIN hosts h ON h.id = b.host_id WHERE b.state = 'deleting' AND b.on_host AND h.status = 'online'`)
	for _, host := range list {
		if e := s.dropBackups(ctx, host); e != nil && ctx.Err() == nil {
			slog.Warn("a host could not delete old backups. The next try follows", "host", host, "error", e)
		}
	}
	return err
}

// dropBackups deletes the files of a host that are marked, and then forgets
// those that are not in a storage either.
func (s *Service) dropBackups(ctx context.Context, hostID string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	c, err := s.client(ctx, hostID)
	if err != nil {
		return err
	}
	list, err := column[string](ctx, s.Pool, `SELECT id::text FROM backups WHERE host_id = $1 AND state = 'deleting' AND on_host`, hostID)
	if err != nil {
		return err
	}
	for _, id := range list {
		if err := c.Call(ctx, "DELETE", "/backups/"+id, nil, nil); err != nil {
			return err
		}
		if _, err := s.Pool.Exec(ctx, `UPDATE backups SET on_host = false WHERE id = $1`, id); err != nil {
			return err
		}
		if _, err := s.Pool.Exec(ctx, `DELETE FROM backups WHERE id = $1 AND upload_id IS NULL AND object_key IS NULL`, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) downloadBackup(q *httpapi.Request) error {
	ctx := q.Context()
	b, err := one[backup](ctx, s.Pool, "backup", selectBackups+` WHERE b.id = $1`, q.ID())
	if err != nil {
		return err
	}
	if b.State != "ready" {
		return httpapi.Conflict("wrong_state", "This backup is not ready")
	}
	in, size, err := s.openBackup(ctx, b)
	if err != nil {
		return err
	}
	defer in.Close()
	// It holds secrets, so the log says who has a copy.
	if err := s.write(ctx, func(tx pgx.Tx) error {
		return audit.By(q, audit.Succeeded).On("backup", b.ID, b.Name).With("created_at", b.CreatedAt.UTC()).Write(ctx, tx)
	}); err != nil {
		return err
	}
	file := b.Name + "-" + b.CreatedAt.UTC().Format("2006-01-02-1504") + ".tar.gz"
	q.W.Header().Set("Content-Type", "application/gzip")
	q.W.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file}))
	if size != "" {
		q.W.Header().Set("Content-Length", size)
	}
	if _, err := io.Copy(q.W, in); err != nil {
		// Without its end, the browser sees that the file is not complete.
		panic(http.ErrAbortHandler)
	}
	return nil
}

// openBackup returns the file and its length, from the host if that is there.
func (s *Service) openBackup(ctx context.Context, b backup) (io.ReadCloser, string, error) {
	copied := b.Copy != nil && b.Copy.State == "ready"
	if !b.OnHost {
		return s.openCopy(ctx, b.ID)
	}
	c, err := s.client(ctx, b.HostID)
	if err != nil {
		if copied {
			return s.openCopy(ctx, b.ID)
		}
		return nil, "", err
	}
	res, err := c.Send(ctx, "GET", "/backups/"+b.ID+"/content", nil, nil)
	if err == nil {
		return res.Body, res.Header.Get("Content-Length"), nil
	}
	if copied {
		return s.openCopy(ctx, b.ID)
	}
	if agentapi.HasCode(err, "not_found") {
		return nil, "", httpapi.NotFound("file of this backup on the host any more")
	}
	var refused *agentapi.Error
	if !errors.As(err, &refused) {
		slog.Warn("downloading a backup", "error", err)
		return nil, "", errOffline
	}
	return nil, "", err
}

func (s *Service) restoreBackup(q *httpapi.Request) (any, error) {
	in := struct {
		InstanceID     string  `json:"instance_id"`
		ConfirmName    string  `json:"confirm_name"`
		BackupFirst    bool    `json:"backup_first"`
		AcceptUpgrade  bool    `json:"accept_world_upgrade"`
		UseVersion     bool    `json:"use_backup_version"`
		WarningSeconds int     `json:"warning_seconds"`
		Message        *string `json:"message"`
	}{BackupFirst: true, WarningSeconds: defaultWarning}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	// The role was checked for the server that the backup is of.
	if !q.User.On(in.InstanceID, "admin") {
		return nil, httpapi.Forbidden()
	}
	ctx := q.Context()
	var image string
	if in.UseVersion {
		var err error
		if image, err = s.backupImage(ctx, q.ID(), in.InstanceID); err != nil {
			return nil, err
		}
	}
	var out jobs.BatchView
	err := s.write(ctx, func(tx pgx.Tx) error {
		i, err := lockInstance(ctx, tx, in.InstanceID)
		if err != nil {
			return err
		}
		b, err := lockBackup(ctx, tx, q.ID())
		if err != nil {
			return err
		}
		if in.ConfirmName != i.Name {
			return httpapi.Conflict("confirmation_mismatch", "The name does not match")
		}
		if !b.stored() && !b.OnHost {
			return httpapi.Conflict("wrong_state", "The host no longer has this backup")
		}
		if !b.stored() && b.HostID != i.HostID {
			if err := s.canCarry(ctx, tx, b.HostID, i.HostID); err != nil {
				return err
			}
		}
		if i.Software != b.Software {
			return httpapi.Conflict("unsupported_software", "The backup is of a "+b.Software+" server, and "+i.Name+" runs "+i.Software)
		}
		change := in.UseVersion && !same(b.Version, i.Version)
		if b.Version != nil && i.Version != nil && !change {
			switch c := CompareVersions(*b.Version, *i.Version); {
			case c > 0:
				return httpapi.Conflict("world_downgrade", "The backup was made with Minecraft "+*b.Version+", which is newer than "+i.Name)
			case c < 0 && !in.AcceptUpgrade:
				return httpapi.Conflict("world_upgrade_not_confirmed", "The backup is from Minecraft "+*b.Version+". Loading its world on a newer version cannot be undone")
			}
		}
		if err := i.available(); err != nil {
			return err
		}
		if err := i.fits("restore_backup"); err != nil {
			return err
		}
		if s.Plugins != nil {
			var plugins json.RawMessage
			if err := tx.QueryRow(ctx, `SELECT plugins FROM backups WHERE id = $1`, b.ID).Scan(&plugins); err != nil {
				return err
			}
			bedrock, err := bedrockOf(ctx, tx, i.ID)
			if err != nil {
				return err
			}
			if err := s.Plugins.Fits(i.Software, plugins, i.ProxyID != nil || bedrock != nil); err != nil {
				return err
			}
		}
		if !change && i.Version != nil {
			// Another loader version only comes with a new container.
			var other bool
			if err := tx.QueryRow(ctx, `SELECT b.modpack ->> 'loader_version' IS DISTINCT FROM (SELECT loader_version FROM volume_modpacks WHERE volume_id = i.volume_id), i.image_reference
				FROM backups b, instances i WHERE b.id = $1 AND i.id = $2`, b.ID, i.ID).Scan(&other, &image); err != nil {
				return err
			}
			if other {
				change, b.Version = true, i.Version
			}
		}
		if change {
			out, err = s.startVersionChange(q, tx, i, versionChange{Version: *b.Version, Image: image, Restore: &b, WarningSeconds: in.WarningSeconds, Message: in.Message})
			return err
		}
		by, list := jobs.ByUser(q), []jobs.NewJob{}
		if in.BackupFirst {
			first, err := newBackup(ctx, tx, i.ID, "before_restore", nil, copyTo{}, by)
			if err != nil {
				return err
			}
			list = append(list, first)
		}
		list = append(list, jobs.NewJob{Type: "restore_backup", HostID: i.HostID, InstanceID: i.ID, VolumeID: *i.VolumeID,
			Params: params{BackupID: b.ID, WarningSeconds: in.WarningSeconds, Message: in.Message}})
		batch, err := s.Runner.StartBatch(ctx, tx, jobs.NewBatch{Kind: jobs.RestoreBackup, Label: i.Name, Jobs: list}, by)
		if err != nil {
			return err
		}
		if err := audit.By(q, audit.Accepted).On("instance", i.ID, i.Name).With("backup_id", b.ID).With("backup_of", b.Name).
			With("backup_created_at", b.CreatedAt.UTC()).With("batch_id", batch.ID).Write(ctx, tx); err != nil {
			return err
		}
		out, err = s.Runner.BatchView(ctx, tx, batch.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.changed(in.InstanceID)
	return out, nil
}

// backupImage is the image that a backup ran on. A backup from before that was
// stored gets the one of the server, with a newer Java if it needs that.
func (s *Service) backupImage(ctx context.Context, id, instanceID string) (string, error) {
	var version, image *string
	err := s.Pool.QueryRow(ctx, `SELECT minecraft_version, image_reference FROM backups WHERE id = $1`, id).Scan(&version, &image)
	switch {
	case db.NotFound(err):
		return "", httpapi.NotFound("backup")
	case err != nil:
		return "", err
	case version == nil:
		return "", httpapi.Conflict("wrong_state", "A proxy has no Minecraft version")
	case image != nil:
		return *image, nil
	}
	now, err := s.imageOf(ctx, instanceID)
	if db.NotFound(err) {
		return "", httpapi.NotFound("server or proxy")
	}
	if err != nil || s.Versions == nil {
		return now, err
	}
	return s.imageFor(ctx, now, *version)
}

func (s *Service) requestRestore(ctx context.Context, q db.Querier, j jobs.Job, p params) (any, error) {
	body, revision := obj{"action": j.Type, "instance_id": j.InstanceID, "backup_id": p.BackupID, "warning_seconds": p.WarningSeconds}, 1
	if p.Message != nil {
		body["message"] = p.Message
	}
	if s.Plugins != nil {
		var err error
		if revision, err = s.Plugins.NextRevision(ctx, q, *j.VolumeID); err != nil {
			return nil, err
		}
	}
	body["revision"] = revision
	return body, s.addDownload(ctx, q, j, p, body)
}

// addDownload tells a host where the backup is if it does not have the file.
func (s *Service) addDownload(ctx context.Context, q db.Querier, j jobs.Job, p params, body obj) error {
	b, err := one[backup](ctx, q, "backup", selectBackups+` WHERE b.id = $1`, p.BackupID)
	if err == nil && (b.HostID != j.HostID || !b.OnHost) && b.stored() { // or else prepareRestore has sent it
		body["download"], err = s.download(ctx, q, b.ID)
	}
	return err
}

// The modpack of the volume is that of the files now.
const (
	dropModpack    = `DELETE FROM volume_modpacks WHERE volume_id = $1`
	restoreModpack = `INSERT INTO volume_modpacks SELECT (jsonb_populate_record(NULL::volume_modpacks, modpack || jsonb_build_object('volume_id', $1::uuid,
		'installed_by', (SELECT id FROM users WHERE id::text = modpack ->> 'installed_by')))).* FROM backups WHERE id = $2 AND modpack IS NOT NULL`
)

// doneRestore follows what the host did with the plugins. After a failure the
// files from before are back, and so nothing has changed here.
func (s *Service) doneRestore(ctx context.Context, tx pgx.Tx, j jobs.Job, p params, o jobs.Outcome) error {
	if o.State != jobs.Succeeded || s.Plugins == nil {
		return nil
	}
	var result struct {
		Revision int `json:"plugins_revision"`
	}
	if err := json.Unmarshal(o.Result, &result); err != nil {
		return err
	}
	var plugins json.RawMessage
	var software string
	var on bool
	err := tx.QueryRow(ctx, `SELECT b.plugins, b.software, EXISTS (SELECT FROM proxy_backends WHERE server_id = $2)
		OR EXISTS (SELECT FROM instance_ports WHERE instance_id = $2 AND purpose = 'bedrock') FROM backups b WHERE b.id = $1`, p.BackupID, j.InstanceID).
		Scan(&plugins, &software, &on)
	if err != nil {
		return err
	}
	return s.Plugins.Restored(ctx, tx, *j.VolumeID, software, plugins, on, result.Revision)
}

// startGroupBackup backs up the members one after another, also those that are
// stopped. One that fails does not keep the others from it.
func (s *Service) startGroupBackup(ctx context.Context, tx pgx.Tx, id string, to copyTo, by jobs.Requester) (jobs.Batch, error) {
	var none jobs.Batch
	g, err := one[group](ctx, tx, "group", selectGroups+` WHERE g.id = $1 FOR SHARE`, id)
	if err != nil {
		return none, err
	}
	if err := lockInstances(ctx, tx, g.InstanceIDs...); err != nil {
		return none, err
	}
	members, err := column[string](ctx, tx, `SELECT i.id::text FROM group_members m JOIN instances i ON i.id = m.instance_id
		WHERE m.group_id = $1 AND i.observed_state NOT IN ('creating', 'missing', 'removed') ORDER BY m.position`, id)
	if err != nil {
		return none, err
	}
	if len(members) == 0 {
		return none, httpapi.Conflict("wrong_state", "The group "+g.Name+" has nothing to back up")
	}
	list := []jobs.NewJob{}
	for _, m := range members {
		n, err := newBackup(ctx, tx, m, "scheduled", nil, to, by)
		if err != nil {
			return none, err
		}
		list = append(list, n)
	}
	return s.Runner.StartBatch(ctx, tx, jobs.NewBatch{Kind: jobs.GroupBackup, GroupID: g.ID, Label: g.Name, Jobs: list}, by)
}
