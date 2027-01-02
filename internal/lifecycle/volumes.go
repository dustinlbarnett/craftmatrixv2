package lifecycle

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"craftmatrix/internal/hosts"
	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

type volume struct {
	ID          string     `json:"id"`
	HostID      string     `json:"host_id"`
	Label       string     `json:"label"`
	State       string     `json:"state"`
	TemplateID  *string    `json:"template_id"`
	Version     *string    `json:"minecraft_version"`
	SizeMB      *int64     `json:"size_mb"`
	InstanceID  *string    `json:"instance_id"`
	DeleteAfter *time.Time `json:"delete_after"`
	CreatedAt   time.Time  `json:"created_at"`
}

const selectVolumes = `SELECT v.id, v.host_id, v.label, v.state, v.template_id, v.minecraft_version, v.size_mb,
	(SELECT id FROM instances WHERE volume_id = v.id), v.delete_after, v.created_at FROM volumes v`

func getVolume(ctx context.Context, q db.Querier, id string) (volume, error) {
	return one[volume](ctx, q, "volume", selectVolumes+` WHERE v.id = $1`, id)
}

// listVolumes leaves out deleted ones unless they are asked for.
func (s *Service) listVolumes(q *httpapi.Request) (any, error) {
	return items(collect[volume](q.Context(), s.Pool, selectVolumes+` WHERE CASE WHEN $1::text IS NULL THEN v.state <> 'deleted' ELSE v.state = $1 END
		ORDER BY lower(v.label), v.created_at`, q.Query("state")))
}

// changeVolume runs f with the locked volume, unless its data is being
// deleted right now.
func (s *Service) changeVolume(q *httpapi.Request, outcome string, f func(tx pgx.Tx, v volume, e *audit.Event) error) (any, error) {
	ctx := q.Context()
	var out volume
	err := s.write(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT FROM volumes WHERE id = $1 FOR UPDATE`, q.ID()); err != nil {
			return err
		}
		v, err := getVolume(ctx, tx, q.ID())
		if err != nil {
			return err
		}
		var busy bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM jobs WHERE volume_id = $1 AND type = 'delete_volume' AND finished_at IS NULL)`, v.ID).Scan(&busy); err != nil {
			return err
		}
		if busy {
			return httpapi.Conflict("wrong_state", "This data is being deleted right now")
		}
		e := audit.By(q, outcome).On("volume", v.ID, v.Label)
		if err := f(tx, v, &e); err != nil {
			return err
		}
		if out, err = getVolume(ctx, tx, v.ID); err != nil {
			return err
		}
		return e.Write(ctx, tx)
	})
	return out, err
}

func (s *Service) deleteVolume(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	return s.changeVolume(q, audit.Accepted, func(tx pgx.Tx, v volume, e *audit.Event) error {
		if err := confirmName(q, v.Label); err != nil {
			return err
		}
		if now := q.Query("immediately"); now == nil || *now != "true" {
			if v.State != "retained" {
				return httpapi.Conflict("wrong_state", "Only the data of a removed server can be deleted")
			}
			_, err := tx.Exec(ctx, `UPDATE volumes SET state = 'pending_deletion', delete_after = now() + $2::interval WHERE id = $1`, v.ID, s.UndoFor)
			return err
		}
		if v.State != "pending_deletion" {
			return httpapi.Conflict("wrong_state", "Mark the data for deletion first")
		}
		var left bool
		if err := tx.QueryRow(ctx, `UPDATE volumes SET delete_after = now() WHERE id = $1 RETURNING left_by IS NOT NULL`, v.ID).Scan(&left); err != nil {
			return err
		}
		*e = e.With("immediately", true)
		if left {
			return nil // first removeLeftovers, and then deleteDueVolumes
		}
		j, err := s.Runner.Start(ctx, tx, jobs.NewJob{Type: "delete_volume", HostID: v.HostID, VolumeID: v.ID}, jobs.ByUser(q))
		e.JobID = j.ID
		return err
	})
}

func (s *Service) restoreVolume(q *httpapi.Request) (any, error) {
	return s.changeVolume(q, audit.Succeeded, func(tx pgx.Tx, v volume, _ *audit.Event) error {
		if v.State != "pending_deletion" {
			return httpapi.Conflict("wrong_state", "This data is not marked for deletion")
		}
		_, err := tx.Exec(q.Context(), `UPDATE volumes SET state = 'retained', delete_after = NULL WHERE id = $1`, v.ID)
		return err
	})
}

// deleteDueVolumes starts the deletion of data whose time to undo is over.
// While its host is offline nothing happens, and it can still be restored. A
// failed deletion is tried again after an hour.
func (s *Service) deleteDueVolumes(ctx context.Context) error {
	due, err := column[string](ctx, s.Pool, `SELECT v.id::text FROM volumes v JOIN hosts h ON h.id = v.host_id
		WHERE v.state = 'pending_deletion' AND v.delete_after <= now() AND v.left_by IS NULL AND h.status = 'online' AND h.removed_at IS NULL
			AND NOT EXISTS (SELECT FROM jobs WHERE volume_id = v.id AND type = 'delete_volume' AND (finished_at IS NULL OR finished_at > now() - interval '1 hour'))`)
	for _, id := range due {
		e := s.write(ctx, func(tx pgx.Tx) error {
			var host string
			err := tx.QueryRow(ctx, `SELECT host_id FROM volumes WHERE id = $1 AND state = 'pending_deletion' AND delete_after <= now() FOR UPDATE`, id).Scan(&host)
			if db.NotFound(err) {
				return nil // restored in the meantime
			}
			if err != nil {
				return err
			}
			_, err = s.Runner.Start(ctx, tx, jobs.NewJob{Type: "delete_volume", HostID: host, VolumeID: id}, jobs.BySystem())
			return err
		})
		var refused *httpapi.Error
		if errors.As(e, &refused) {
			slog.Info("a volume is deleted later", "volume", id, "reason", refused.Code)
		} else {
			err = errors.Join(err, e)
		}
	}
	return err
}

// HostRemoved is a hosts.RemoveHook. It gives up the data and backups on a host that
// an Admin removes, and what the platform knew about addresses there.
func (s *Service) HostRemoved(ctx context.Context, tx pgx.Tx, hostID string, _ bool) (func(), error) {
	if _, err := tx.Exec(ctx, `UPDATE volumes SET state = 'deleted', deleted_at = now() WHERE host_id = $1 AND state <> 'deleted'`, hostID); err != nil {
		return nil, err
	}
	// What is in a storage can still be restored on another host.
	if _, err := tx.Exec(ctx, `UPDATE backups SET on_host = false, state = CASE WHEN copy_state IN ('finishing', 'ready') THEN state ELSE 'deleting' END WHERE host_id = $1`, hostID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM backups WHERE host_id = $1 AND state = 'deleting' AND upload_id IS NULL AND object_key IS NULL`, hostID); err != nil {
		return nil, err
	}
	_, err := tx.Exec(ctx, `UPDATE proxy_backends SET host_id = NULL WHERE host_id = $1`, hostID)
	return nil, err
}

// Observe stores volume sizes and what a proxy found out about servers that
// the platform does not run. Pass it to hosts.Service.Observe.
func (s *Service) Observe(ctx context.Context, tx pgx.Tx, r hosts.Report) error {
	var ids, proxies, aliases []string
	var sizes []int64
	var online []bool
	var versions []*string
	for _, i := range r.Status.Instances {
		if i.VolumeSizeMB != nil {
			ids, sizes = append(ids, i.InstanceID), append(sizes, *i.VolumeSizeMB)
		}
		for _, o := range i.OutsideServers {
			proxies, aliases, online, versions = append(proxies, i.InstanceID), append(aliases, o.Alias), append(online, o.Online), append(versions, o.Version)
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE volumes v SET size_mb = r.size FROM unnest($2::uuid[], $3::bigint[]) r (id, size) JOIN instances i ON i.id = r.id
		WHERE v.id = i.volume_id AND i.host_id = $1 AND v.size_mb IS DISTINCT FROM r.size`, r.HostID, ids, sizes); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE proxy_backends b SET online = r.online, seen_version = coalesce(r.version, b.seen_version)
		FROM unnest($2::uuid[], $3::text[], $4::boolean[], $5::text[]) r (proxy, alias, online, version) JOIN instances i ON i.id = r.proxy
		WHERE b.proxy_id = i.id AND i.host_id = $1 AND lower(b.alias) = lower(r.alias) AND b.server_id IS NULL
			AND (b.online, b.seen_version) IS DISTINCT FROM (r.online, coalesce(r.version, b.seen_version))`,
		r.HostID, proxies, aliases, online, versions)
	return err
}
