package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// A copy is a new server whose first files come from a backup of another one.
//
// A move keeps the instance and its volume, and with them everything that
// belongs to them. Its deploy job makes a container on the new host while the
// database still has the old one. Only when that job has succeeded, doneMove
// switches over. So until then, going back is just a start of the old one.
// Afterwards the old host keeps the container until removeLeftovers, and the
// files as a volume of their own that is pending deletion.

// moveTo is where the deploy job of a move brings a server.
type moveTo struct {
	HostID   string `json:"host_id"`
	Volume   string `json:"volume"` // name on that host
	Bind     string `json:"bind"`
	HostPort *int   `json:"host_port"`
	Start    bool   `json:"start"`
	Revision int    `json:"revision"` // of the plugins
}

// moveBefore is Batch.Previous. The host and port are reserved with it.
type moveBefore struct {
	ID       string `json:"id"`
	Running  bool   `json:"running"`
	HostID   string `json:"host_id"`
	HostPort *int   `json:"host_port"`
}

var errLeftover = httpapi.Conflict("wrong_state", "The old container of this server is still on that host. It is removed as soon as the host is reachable. Try again in a moment")

func onlyServers(i instance, what string) error {
	if i.Kind != "server" {
		return httpapi.Conflict("wrong_state", "A proxy cannot be "+what+". Make a new one on the other host, and assign the servers to it")
	}
	return nil
}

// carry returns the job that packs the files of a server for a copy or move.
func carry(ctx context.Context, tx pgx.Tx, i instance, by jobs.Requester) (jobs.NewJob, string, error) {
	n, err := newBackup(ctx, tx, i.ID, "manual", nil, copyTo{}, by)
	if err != nil {
		return n, "", err
	}
	id := n.Params.(params).BackupID
	_, err = tx.Exec(ctx, `UPDATE backups SET transfer = true WHERE id = $1`, id)
	return n, id, err
}

// spaceFor is the room for the packed and the unpacked files of a volume, in MB.
func spaceFor(ctx context.Context, q db.Querier, volumeID string) (mb *int64, err error) {
	err = q.QueryRow(ctx, `SELECT 2 * size_mb FROM volumes WHERE id = $1`, volumeID).Scan(&mb)
	return mb, err
}

func (s *Service) moveInstance(q *httpapi.Request) (any, error) {
	in := struct {
		HostID         string  `json:"host_id"`
		HostPort       *int    `json:"host_port"`
		Confirmed      bool    `json:"confirm_restarts"`
		WarningSeconds int     `json:"warning_seconds"`
		Message        *string `json:"message"`
	}{WarningSeconds: defaultWarning}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	first, err := getInstance(ctx, s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	if err := onlyServers(first, "moved yet"); err != nil {
		return nil, err
	}
	if first.HostID == in.HostID {
		return nil, httpapi.Conflict("wrong_state", first.Name+" is on this host already")
	}
	if err := first.available(); err != nil {
		return nil, err
	}
	if err := s.noWaitingFiles(q, first); err != nil {
		return nil, err
	}
	var out jobs.BatchView
	err = s.write(ctx, func(tx pgx.Tx) error {
		ids := []string{first.ID}
		if first.ProxyID != nil {
			ids = append(ids, *first.ProxyID)
		}
		if err := lockInstances(ctx, tx, ids...); err != nil {
			return err
		}
		i, err := getInstance(ctx, tx, first.ID)
		if err != nil {
			return err
		}
		if !same(i.ProxyID, first.ProxyID) || i.HostID != first.HostID {
			return httpapi.Conflict("instance_busy", "The setup of "+i.Name+" has just changed. Try again")
		}
		if err := i.available(); err != nil {
			return err
		}
		if err := i.fits("move"); err != nil {
			return err
		}
		to := moveTo{HostID: in.HostID, Bind: "none", Start: i.State == "running" || i.State == "unhealthy"}
		if i.Exposure == "direct" {
			if in.HostPort == nil {
				return httpapi.Invalid("Direct access needs a port")
			}
			to.Bind, to.HostPort = "public", in.HostPort
		}
		var proxy *instance
		if i.ProxyID != nil {
			if !in.Confirmed {
				return httpapi.Conflict("confirmation_mismatch", "The proxy restarts too, so this needs a confirmation")
			}
			p, err := getInstance(ctx, tx, *i.ProxyID)
			if err != nil {
				return err
			}
			if err := p.available(); err != nil {
				return err
			}
			proxy = &p
		}
		if err := s.lockHost(ctx, tx, in.HostID); err != nil {
			return err
		}
		if err := s.canCarry(ctx, tx, i.HostID, in.HostID); err != nil {
			return err
		}
		if err := s.canMove(ctx, tx, i, in.HostID, to.HostPort); err != nil {
			return err
		}
		if proxy != nil && proxy.HostID != in.HostID {
			to.Bind = "private"
			if to.HostPort, err = s.backendAccess(ctx, tx, in.HostID, i.ID); err != nil {
				return err
			}
		}
		if err := tx.QueryRow(ctx, `SELECT 'cm-' || gen_random_uuid(), coalesce((SELECT applied_revision FROM plugin_syncs WHERE volume_id = $1), 0)`, i.VolumeID).
			Scan(&to.Volume, &to.Revision); err != nil {
			return err
		}

		by, list := jobs.ByUser(q), []jobs.NewJob{}
		if !i.stopped() {
			list = append(list, jobs.NewJob{Type: "stop", HostID: i.HostID, InstanceID: i.ID, Params: params{WarningSeconds: in.WarningSeconds, Message: in.Message}})
		}
		pack, backupID, err := carry(ctx, tx, i, by)
		if err != nil {
			return err
		}
		list = append(list, pack, jobs.NewJob{Type: "deploy", HostID: in.HostID, InstanceID: i.ID, VolumeID: *i.VolumeID, Params: params{BackupID: backupID, Move: &to}})
		if proxy != nil {
			list = append(list, jobs.NewJob{Type: "configure_proxy", HostID: proxy.HostID, InstanceID: proxy.ID, Params: params{}})
		}
		b, err := s.Runner.StartBatch(ctx, tx, jobs.NewBatch{Kind: jobs.MoveServer, Label: i.Name, Jobs: list,
			Previous: moveBefore{ID: i.ID, Running: to.Start, HostID: to.HostID, HostPort: to.HostPort}}, by)
		if err != nil {
			return err
		}
		if err := audit.By(q, audit.Accepted).On("instance", i.ID, i.Name).With("from_host", i.HostID).With("to_host", in.HostID).With("batch_id", b.ID).Write(ctx, tx); err != nil {
			return err
		}
		out, err = s.Runner.BatchView(ctx, tx, b.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.changed(first.ID)
	return out, nil
}

// noWaitingFiles refuses a server with edited texts that wait for a restart,
// because those are not part of its files.
func (s *Service) noWaitingFiles(q *httpapi.Request, i instance) error {
	_, raw, err := s.ask(q, "GET", "/config-files", nil)
	if err != nil {
		return err
	}
	files, err := decode[struct {
		Items []struct {
			Path     string   `json:"path"`
			Versions []string `json:"versions"`
		} `json:"items"`
	}](raw)
	if err != nil {
		return err
	}
	for _, f := range files.Items {
		for _, v := range f.Versions {
			if v == "waiting" {
				return httpapi.Conflict("wrong_state", "A change to "+f.Path+" waits for a restart. Restart "+i.Name+" or discard the change first")
			}
		}
	}
	return nil
}

// canMove checks what a move needs, apart from the agents. The caller holds
// lockHost of the new host.
func (s *Service) canMove(ctx context.Context, tx pgx.Tx, i instance, hostID string, port *int) error {
	var staged, left bool
	var memory int
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM plugin_syncs WHERE volume_id = $1 AND state = 'staged'),
		EXISTS (SELECT FROM volumes WHERE left_by = $2 AND host_id = $3 AND state <> 'deleted'),
		(SELECT max(memory_mb) FROM settings_revisions WHERE instance_id = $2 AND state IN ('active', 'pending'))`, i.VolumeID, i.ID, hostID).Scan(&staged, &left, &memory); err != nil {
		return err
	}
	if staged {
		return httpapi.Conflict("wrong_state", "Changes to the plugins wait for a restart. Restart "+i.Name+" or discard them first")
	}
	if left {
		return errLeftover
	}
	disk, err := spaceFor(ctx, tx, *i.VolumeID)
	if err != nil {
		return err
	}
	return s.requireRoom(ctx, tx, hostID, need{MemoryMB: memory, HostPort: port, DiskMB: disk})
}

// fromBackup completes the request of a deploy whose files come from a backup.
func (s *Service) fromBackup(ctx context.Context, q db.Querier, body obj, volumeID string, p params) (any, error) {
	revision := 0
	if p.Move != nil {
		revision, body["start"] = p.Move.Revision, p.Move.Start
	} else if s.Plugins != nil {
		var err error
		if revision, err = s.Plugins.NextRevision(ctx, q, volumeID); err != nil {
			return nil, err
		}
	}
	body["volume"], body["backup"] = obj{"create": true}, obj{"id": p.BackupID, "revision": revision}
	return body, nil
}

// doneMove switches a server over to its new host.
func (s *Service) doneMove(ctx context.Context, tx pgx.Tx, j jobs.Job, p params, o jobs.Outcome) error {
	to := p.Move
	left := strings.TrimPrefix(to.Volume, "cm-")
	if o.State != jobs.Succeeded {
		if o.Code != "agent_restarted" {
			return nil // the agent has removed everything
		}
		// Perhaps not everything is gone there.
		_, err := tx.Exec(ctx, `INSERT INTO volumes (id, host_id, engine_name, label, template_id, minecraft_version, state, delete_after, left_by)
			SELECT $1, $2, $3, v.label, v.template_id, v.minecraft_version, 'pending_deletion', now(), $4 FROM volumes v WHERE v.id = $5`,
			left, to.HostID, to.Volume, j.InstanceID, j.VolumeID)
		return err
	}
	var oldHost, oldName string
	if err := tx.QueryRow(ctx, `SELECT host_id, engine_name FROM volumes WHERE id = $1 FOR UPDATE`, j.VolumeID).Scan(&oldHost, &oldName); err != nil {
		return err
	}
	type port struct {
		Purpose   string
		Container int
		Protocol  string
	}
	ports, err := collect[port](ctx, tx, `DELETE FROM instance_ports WHERE instance_id = $1 RETURNING purpose, container_port, protocol`, j.InstanceID)
	if err != nil {
		return err
	}
	state := "stopped"
	if to.Start {
		state = "running"
	}
	// An instance and its volume must be on the same host after every
	// statement, so one statement changes both.
	if _, err := tx.Exec(ctx, `WITH v AS (UPDATE volumes SET host_id = $3, engine_name = $4 WHERE id = $2)
		UPDATE instances SET host_id = $3, image_digest = $5::jsonb ->> 'image_digest', desired_state = $6, observed_state = $6, observed_at = now(),
			players_online = NULL, players_max = NULL, updated_at = now() WHERE id = $1`, j.InstanceID, j.VolumeID, to.HostID, to.Volume, o.Result, state); err != nil {
		return err
	}
	for _, x := range ports {
		if _, err := tx.Exec(ctx, `INSERT INTO instance_ports (instance_id, host_id, purpose, container_port, host_port, bind, protocol) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			j.InstanceID, to.HostID, x.Purpose, x.Container, to.HostPort, to.Bind, x.Protocol); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO volumes (id, host_id, engine_name, label, template_id, minecraft_version, size_mb, state, delete_after, left_by)
		SELECT $1, $2, $3, v.label, v.template_id, v.minecraft_version, v.size_mb, 'pending_deletion', now() + $4::interval, $5 FROM volumes v WHERE v.id = $6`,
		left, oldHost, oldName, s.UndoFor, j.InstanceID, j.VolumeID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE proxy_configs SET revision = revision + 1, updated_at = now() WHERE proxy_id = (SELECT proxy_id FROM proxy_backends WHERE server_id = $1)`, j.InstanceID)
	return err
}

// rollbackMove starts the server again where it was, unless it is on its new
// host already. Then only the proxy has not got the new list yet, and that
// waits for its next restart.
func rollbackMove(b jobs.Batch, done []jobs.Job) ([]jobs.NewJob, error) {
	var before moveBefore
	if err := json.Unmarshal(b.Previous, &before); err != nil {
		return nil, err
	}
	stopped := false
	for _, j := range done {
		if j.Type == "deploy" && j.State == jobs.Succeeded {
			return nil, nil
		}
		stopped = stopped || j.Type == "stop" && j.State == jobs.Succeeded
	}
	if !stopped || !before.Running {
		return nil, nil
	}
	return []jobs.NewJob{{Type: "start", HostID: done[0].HostID, InstanceID: before.ID, Params: params{AfterRestore: true}}}, nil
}

// removeLeftovers removes the containers that moved servers have left on their
// old hosts. What fails is tried again after an hour.
func (s *Service) removeLeftovers(ctx context.Context) error {
	due, err := column[string](ctx, s.Pool, `SELECT v.id::text FROM volumes v JOIN hosts h ON h.id = v.host_id
		WHERE v.left_by IS NOT NULL AND v.state <> 'deleted' AND h.status = 'online' AND h.removed_at IS NULL
			AND NOT EXISTS (SELECT FROM jobs WHERE volume_id = v.id AND type = 'remove' AND (finished_at IS NULL OR finished_at > now() - interval '1 hour'))`)
	for _, id := range due {
		e := s.write(ctx, func(tx pgx.Tx) error {
			var host, instanceID string
			err := tx.QueryRow(ctx, `SELECT host_id, left_by FROM volumes WHERE id = $1 AND left_by IS NOT NULL AND state <> 'deleted' FOR UPDATE`, id).Scan(&host, &instanceID)
			if db.NotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			_, err = s.Runner.Start(ctx, tx, jobs.NewJob{Type: "remove", HostID: host, VolumeID: id, Params: params{Leftover: instanceID}}, jobs.BySystem())
			return err
		})
		var refused *httpapi.Error
		if errors.As(e, &refused) {
			slog.Info("what a moved server left is removed later", "volume", id, "reason", refused.Code)
		} else {
			err = errors.Join(err, e)
		}
	}
	return err
}

// ---------------------------------------------------------------- copy

func (s *Service) copyInstance(q *httpapi.Request) (any, error) {
	var in struct {
		CreateBody
		HostID string `json:"host_id"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	var out Accepted
	err := s.write(ctx, func(tx pgx.Tx) error {
		i, err := lockInstance(ctx, tx, q.ID())
		if err != nil {
			return err
		}
		if err := onlyServers(i, "copied"); err != nil {
			return err
		}
		if err := i.available(); err != nil {
			return err
		}
		if err := i.fits("copy"); err != nil {
			return err
		}
		if err := s.canCarry(ctx, tx, i.HostID, in.HostID); db.NotFound(err) {
			return httpapi.NotFound("host")
		} else if err != nil {
			return err
		}
		c, err := s.copyOfServer(ctx, tx, i, in.CreateBody, in.HostID)
		if err != nil {
			return err
		}
		by := jobs.ByUser(q)
		pack, backupID, err := carry(ctx, tx, i, by)
		if err != nil {
			return err
		}
		c.params.BackupID = backupID
		made, err := s.insert(q, tx, c)
		if err != nil {
			return err
		}
		// The modpack also says which version of Fabric or Forge every start
		// installs. Those rows are the same for both, apart from the volume.
		for _, table := range []string{"volume_modpacks", "data_packs"} {
			if _, err := tx.Exec(ctx, `INSERT INTO `+table+` SELECT (jsonb_populate_record(NULL::`+table+`, to_jsonb(x) || jsonb_build_object('volume_id', $1::uuid))).*
				FROM `+table+` x WHERE x.volume_id = $2`, made.job.VolumeID, i.VolumeID); err != nil {
				return err
			}
		}
		list := []jobs.NewJob{pack, made.job}
		if made.proxy != nil {
			list = append(list, jobs.NewJob{Type: "configure_proxy", HostID: made.proxy.HostID, InstanceID: made.proxy.ID, Params: params{}})
		}
		b, err := s.Runner.StartBatch(ctx, tx, jobs.NewBatch{Kind: jobs.CopyServer, Label: in.Name, Jobs: list}, by)
		if err != nil {
			return err
		}
		if err := s.fillBatch(ctx, tx, &out, b.ID, "deploy"); err != nil {
			return err
		}
		if err := made.event.With("copy_of", i.Name).With("batch_id", b.ID).Write(ctx, tx); err != nil {
			return err
		}
		out.Instance, err = s.instanceView(ctx, tx, made.id)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.AfterCommit(out)
	return out, nil
}

// copyOfServer is the new server, with everything that the other one has now.
func (s *Service) copyOfServer(ctx context.Context, tx pgx.Tx, i instance, in CreateBody, hostID string) (creation, error) {
	c := creation{CreateBody: in, hostID: hostID, source: "new"}
	list, err := revisions(ctx, tx, i.ID)
	if err != nil {
		return c, err
	}
	now := active(list).Config
	t := template{Name: i.Name, Kind: i.Kind, Software: i.Software, Version: i.Version, MemoryMB: now.MemoryMB, CPULimit: now.CPULimit, StopTimeout: now.StopTimeout}
	if err := tx.QueryRow(ctx, `WITH new AS (INSERT INTO approved_images (reference, kind) SELECT image_reference, 'server' FROM instances WHERE id = $1 ON CONFLICT (reference) DO NOTHING RETURNING id)
		SELECT i.template_id, coalesce((SELECT id FROM new), (SELECT id FROM approved_images WHERE reference = i.image_reference)) FROM instances i WHERE i.id = $1`, i.ID).
		Scan(&t.ID, &t.ImageID); err != nil {
		return c, err
	}
	if hostID != i.HostID {
		now.Settings.PlayerAddress = nil // that of the other host
	}
	c.template, c.Settings, c.EULAAccepted = &t, &now.Settings, true
	if c.diskMB, err = spaceFor(ctx, tx, *i.VolumeID); err != nil {
		return c, err
	}
	if s.Plugins == nil || !needsMod(i.Software) {
		return c, nil
	}
	plugins, err := s.Plugins.Snapshot(ctx, tx, *i.VolumeID)
	if err != nil {
		return c, err
	}
	var unfit *httpapi.Error
	if err := s.Plugins.Fits(i.Software, plugins, in.Proxy != nil); errors.As(err, &unfit) && in.Proxy != nil {
		return c, httpapi.Conflict(unfit.Code, i.Name+" has no mod for a proxy. Copy it with direct access, and then put the copy behind the proxy")
	} else if unfit != nil {
		return c, httpapi.Conflict(unfit.Code, i.Name+" only lets players in through a proxy. Put the copy behind one too")
	} else if err != nil {
		return c, err
	}
	return c, nil
}

// copied gives a copy the plugin list of its files.
func (s *Service) copied(ctx context.Context, tx pgx.Tx, j jobs.Job, p params) error {
	if s.Plugins == nil {
		return nil
	}
	var plugins json.RawMessage
	var software string
	if err := tx.QueryRow(ctx, `SELECT plugins, software FROM backups WHERE id = $1`, p.BackupID).Scan(&plugins, &software); err != nil {
		return err
	}
	revision, err := s.Plugins.NextRevision(ctx, tx, *j.VolumeID)
	if err != nil {
		return err
	}
	return s.Plugins.Restored(ctx, tx, *j.VolumeID, software, plugins, p.Join != nil, revision)
}
