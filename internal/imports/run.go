package imports

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// Run follows inspections, brings worlds from CurseForge and deletes expired imports until ctx ends.
func (s *Service) Run(ctx context.Context) {
	defer s.work.Wait()
	var swept time.Time
	for {
		all := time.Since(swept) > 30*time.Second
		if all {
			swept = time.Now()
		}
		open, err := s.due(ctx, all)
		if err != nil && ctx.Err() == nil {
			slog.Error("following imports", "error", err)
		}
		wait := 30 * time.Second
		if open {
			wait = s.PollEvery
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-time.After(wait):
		}
	}
}

// due does what is due. It reports whether an inspection is still running.
func (s *Service) due(ctx context.Context, all bool) (open bool, err error) {
	if all {
		if _, err := s.Pool.Exec(ctx, `UPDATE imports SET state = 'expired', error_code = NULL, error_message = NULL
			WHERE expires_at < now() AND state NOT IN ('consumed', 'expired')`); err != nil {
			return false, err
		}
	}
	if err := s.startFetches(ctx); err != nil {
		return false, err
	}
	due, err := query(ctx, s.Pool, `WHERE state IN ('inspecting', 'expired')
		AND host_id IN (SELECT id FROM hosts WHERE status = 'online' AND removed_at IS NULL)`)
	if err != nil {
		return false, err
	}
	for _, r := range due {
		if r.State == "expired" {
			err = s.cleanUp(ctx, r.ID)
		} else if r, err = s.sync(ctx, r); err == nil && r.State == "inspecting" {
			open = true
		}
		if e := (*httpapi.Error)(nil); err != nil && ctx.Err() == nil && !errors.As(err, &e) {
			slog.Error("following an import", "error", err)
		}
	}
	return open, nil
}

// ImportDone is called for every outcome of a job that takes the files, in the transaction
// that stores it. After a failure the archive is still on the host, so the
// Admin can try again without another upload.
func (s *Service) ImportDone(ctx context.Context, tx pgx.Tx, uploadID string, succeeded bool) error {
	if succeeded {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE imports SET state = 'ready', instance_id = NULL, expires_at = $2 WHERE id = $1 AND state = 'consumed'`,
		uploadID, time.Now().Add(lifetime))
	if err == nil {
		// The caller commits right after this.
		time.AfterFunc(time.Second, func() { s.Hub.Changed("import", uploadID) })
	}
	return err
}

// HostRemoved forgets the uploads of a host that is being removed. It is a hosts.RemoveHook.
func (s *Service) HostRemoved(ctx context.Context, tx pgx.Tx, hostID string, _ bool) (func(), error) {
	_, err := tx.Exec(ctx, `DELETE FROM imports WHERE host_id = $1 AND state <> 'consumed'`, hostID)
	return nil, err
}
