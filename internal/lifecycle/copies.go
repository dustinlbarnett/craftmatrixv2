package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/platform/s3"

	"github.com/jackc/pgx/v5"
)

// A copy of a backup goes straight from its host to the storage. The control
// plane starts the upload, gives the host a link for each part, and finishes
// it. The state of a copy moves on like this:
//
//	waiting -> uploading (upload_backup job) -> finishing -> ready
//	   ^------------ a failure, up to four times --' `-> failed

const (
	// linksLast is how long a host may take for one upload or download.
	linksLast = 3 * 24 * time.Hour
	// goodParts are few enough that all links fit in one request.
	goodParts = 1000
	minPart   = 32 << 20
)

// retryAfter is the pause after each failed try. After the last one, a person
// has to look at it.
var retryAfter = []time.Duration{15 * time.Minute, time.Hour, 4 * time.Hour}

type backupCopy struct {
	StorageID   string     `json:"storage_id"`
	StorageName string     `json:"storage_name"`
	State       string     `json:"state"`
	Error       *string    `json:"error"`
	RetryAt     *time.Time `json:"retry_at"`
}

// partSize splits a file so that no storage has a problem with it.
func partSize(size int64) (part int64, parts int) {
	part = minPart
	for size > part*goodParts {
		part *= 2
	}
	return part, int((size + part - 1) / part)
}

func objectKey(prefix string, b backup) string {
	key := b.Name + "/" + b.CreatedAt.UTC().Format("2006-01-02-1504") + "-" + b.ID + ".tar.gz"
	if prefix != "" {
		key = prefix + "/" + key
	}
	return key
}

func (s *Service) copyBackup(q *httpapi.Request) (any, error) {
	in := struct {
		StorageID  string `json:"storage_id"`
		KeepOnHost bool   `json:"keep_on_host"`
	}{KeepOnHost: true}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	var out backup
	err := s.write(ctx, func(tx pgx.Tx) error {
		b, err := lockBackup(ctx, tx, q.ID())
		if err != nil {
			return err
		}
		if !b.OnHost {
			return httpapi.Conflict("wrong_state", "This backup is not on its host any more")
		}
		if b.Copy != nil && b.Copy.State != "failed" && (b.Copy.State != "waiting" || b.Copy.StorageID != in.StorageID) {
			return httpapi.Conflict("wrong_state", "This backup has a copy in "+b.Copy.StorageName+" already, or it is on its way")
		}
		st, err := lockStorage(ctx, tx, in.StorageID)
		if err != nil {
			return err
		}
		// Parts that were sent before are dropped by the storage they are in.
		if b.Copy != nil && b.Copy.StorageID != st.ID {
			var left bool
			if err := tx.QueryRow(ctx, `SELECT upload_id IS NOT NULL FROM backups WHERE id = $1`, b.ID).Scan(&left); err != nil {
				return err
			}
			if left {
				return httpapi.Conflict("wrong_state", "The last try is still being cleaned up in "+b.Copy.StorageName)
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE backups SET storage_id = $2, copy_state = 'waiting', copy_tries = 0, copy_retry_at = NULL, copy_error = NULL,
			keep_on_host = $3 WHERE id = $1`, b.ID, st.ID, in.KeepOnHost); err != nil {
			return err
		}
		if err := audit.By(q, audit.Accepted).On("backup", b.ID, b.Name).With("created_at", b.CreatedAt.UTC()).With("storage", st.Name).Write(ctx, tx); err != nil {
			return err
		}
		out, err = one[backup](ctx, tx, "backup", selectBackups+` WHERE b.id = $1`, b.ID)
		return err
	})
	if err == nil {
		s.wakeCopies()
	}
	return out, err
}

// requestUpload starts the upload at the storage, unless an earlier call has,
// and builds the links for the host.
func (s *Service) requestUpload(ctx context.Context, q db.Querier, j jobs.Job, p params) (any, error) {
	b, err := one[backup](ctx, q, "backup", selectBackups+` WHERE b.id = $1`, p.BackupID)
	if err != nil {
		return nil, err
	}
	if b.Copy == nil || b.Size == nil {
		return nil, httpapi.Conflict("wrong_state", "This backup is not to be copied any more")
	}
	st, err := one[storage](ctx, q, "storage", selectStorage+` WHERE s.id = $1`, b.Copy.StorageID)
	if err != nil {
		return nil, err
	}
	bucket, err := s.bucket(ctx, q, st)
	if err != nil {
		return nil, err
	}
	var key, upload *string
	if err := q.QueryRow(ctx, `SELECT object_key, upload_id FROM backups WHERE id = $1`, b.ID).Scan(&key, &upload); err != nil {
		return nil, err
	}
	if upload == nil {
		name := objectKey(st.Prefix, b)
		id, err := bucket.Begin(ctx, name)
		if err != nil {
			return nil, storageError(err)
		}
		if err := q.QueryRow(ctx, `UPDATE backups SET object_key = $2, upload_id = $3 WHERE id = $1 RETURNING object_key, upload_id`, b.ID, name, id).Scan(&key, &upload); err != nil {
			return nil, err
		}
	}
	part, parts := partSize(*b.Size)
	return obj{"action": j.Type, "backup_id": b.ID, "part_bytes": part, "urls": bucket.PartLinks(*key, *upload, parts, linksLast), "limit_mbit": st.LimitMbit}, nil
}

func (s *Service) doneUpload(ctx context.Context, tx pgx.Tx, p params, o jobs.Outcome) error {
	if o.State != jobs.Succeeded {
		return copyFailed(ctx, tx, p.BackupID, o.Message)
	}
	var result struct {
		SHA256 string          `json:"sha256"`
		Parts  []string        `json:"parts"`
		Info   json.RawMessage `json:"info"`
	}
	if err := json.Unmarshal(o.Result, &result); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE backups SET copy_state = 'finishing', copy_retry_at = NULL, copy_parts = $2, sha256 = $3, agent_info = $4 WHERE id = $1 AND copy_state = 'uploading'`,
		p.BackupID, result.Parts, result.SHA256, result.Info)
	if err == nil {
		s.wakeCopies()
	}
	return err
}

// copyFailed plans the next try, if there is one.
func copyFailed(ctx context.Context, q db.Querier, id, why string) error {
	var tries int
	err := q.QueryRow(ctx, `UPDATE backups SET copy_tries = copy_tries + 1, copy_state = 'failed', copy_error = $2, copy_retry_at = NULL, copy_parts = NULL
		WHERE id = $1 AND copy_state IN ('uploading', 'finishing') RETURNING copy_tries`, id, why).Scan(&tries)
	if db.NotFound(err) {
		return nil
	}
	if err != nil || tries > len(retryAfter) {
		return err
	}
	_, err = q.Exec(ctx, `UPDATE backups SET copy_state = 'waiting', copy_retry_at = now() + $2::interval WHERE id = $1`, id, retryAfter[tries-1])
	return err
}

func (s *Service) wakeCopies() {
	select {
	case s.wake <- struct{}{}:
	default: // it is awake
	}
}

// runCopies moves copies on until ctx ends. It is on its own, because a storage
// can be slow to answer, and schedules cannot wait for that.
func (s *Service) runCopies(ctx context.Context) {
	t := time.NewTicker(s.CheckEvery)
	defer t.Stop()
	for {
		if err := s.moveCopies(ctx); err != nil && ctx.Err() == nil {
			slog.Error("copying backups to a storage", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.wake:
		}
	}
}

func (s *Service) moveCopies(ctx context.Context) error {
	return errors.Join(s.cleanStorage(ctx), s.finishCopies(ctx), s.startCopies(ctx), s.clearHosts(ctx))
}

// startCopies starts one upload for each host that is there and has none.
func (s *Service) startCopies(ctx context.Context) error {
	due, err := column[string](ctx, s.Pool, `SELECT DISTINCT ON (b.host_id) b.id::text FROM backups b JOIN hosts h ON h.id = b.host_id
		WHERE b.state = 'ready' AND b.on_host AND b.copy_state = 'waiting' AND b.upload_id IS NULL AND (b.copy_retry_at IS NULL OR b.copy_retry_at <= now())
			AND h.status = 'online' AND h.removed_at IS NULL
			AND NOT EXISTS (SELECT FROM jobs j WHERE j.host_id = b.host_id AND j.type = 'upload_backup' AND j.finished_at IS NULL)
		ORDER BY b.host_id, b.created_at`)
	for _, id := range due {
		e := s.write(ctx, func(tx pgx.Tx) error {
			var host string
			err := tx.QueryRow(ctx, `UPDATE backups SET copy_state = 'uploading' WHERE id = $1 AND state = 'ready' AND copy_state = 'waiting' RETURNING host_id`, id).Scan(&host)
			if db.NotFound(err) {
				return nil // deleted in the meantime
			}
			if err != nil {
				return err
			}
			_, err = s.Runner.Start(ctx, tx, jobs.NewJob{Type: "upload_backup", HostID: host, Params: params{BackupID: id}}, jobs.BySystem())
			return err
		})
		var refused *httpapi.Error
		if e != nil && !errors.As(e, &refused) {
			err = errors.Join(err, e)
		}
	}
	return err
}

// copyWork is an entry whose storage has to do something.
type copyWork struct {
	ID, StorageID string
	Key           *string
	Version       *string
	Upload        *string
	Tags          []string
	Size          *int64
}

const selectCopies = `SELECT b.id::text, b.storage_id::text, b.object_key, b.object_version, b.upload_id, coalesce(b.copy_parts, '{}'), b.size_bytes FROM backups b `

// each calls f for every entry with its bucket. After a storage has failed, the
// others in it wait for the next round.
func (s *Service) each(ctx context.Context, where string, f func(copyWork, s3.Bucket) error) error {
	list, err := collect[copyWork](ctx, s.Pool, selectCopies+where)
	if err != nil {
		return err
	}
	down := map[string]bool{}
	for _, w := range list {
		if down[w.StorageID] || ctx.Err() != nil {
			continue
		}
		st, err := one[storage](ctx, s.Pool, "storage", selectStorage+` WHERE s.id = $1`, w.StorageID)
		if err != nil {
			return err
		}
		bucket, err := s.bucket(ctx, s.Pool, st)
		if err == nil {
			err = f(w, bucket)
		}
		if err != nil && ctx.Err() == nil {
			down[w.StorageID] = true
			slog.Warn("a storage for backups does not do what it should. The next try follows", "storage", st.Name, "backup", w.ID, "error", err)
		}
	}
	return nil
}

func (s *Service) finishCopies(ctx context.Context) error {
	return s.each(ctx, `WHERE b.state = 'ready' AND b.copy_state = 'finishing' ORDER BY b.created_at`, func(w copyWork, bucket s3.Bucket) error {
		o, err := bucket.Finish(ctx, *w.Key, *w.Upload, w.Tags, *w.Size)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if s3.Refused(err) {
			err = errors.Join(err, copyFailed(ctx, s.Pool, w.ID, "The upload could not be finished: "+err.Error()))
		}
		if err != nil {
			return err // all parts are there, so this alone is tried again
		}
		s.keepContents(ctx, w.ID)
		return s.write(ctx, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE backups SET copy_state = 'ready', copy_error = NULL, copy_parts = NULL, upload_id = NULL, object_version = nullif($2, '')
				WHERE id = $1`, w.ID, o.Version); err != nil {
				return err
			}
			return retire(ctx, tx, w.ID)
		})
	})
}

// cleanStorage drops the parts of uploads that failed, and the copies of
// backups that are being deleted. An entry without anything left goes too.
func (s *Service) cleanStorage(ctx context.Context) error {
	err := s.each(ctx, `WHERE b.upload_id IS NOT NULL AND (b.copy_state IN ('waiting', 'failed') OR b.state = 'deleting') AND NOT `+inUse, func(w copyWork, bucket s3.Bucket) error {
		if err := bucket.Abort(ctx, *w.Key, *w.Upload); err != nil {
			return err
		}
		_, err := s.Pool.Exec(ctx, `UPDATE backups SET upload_id = NULL WHERE id = $1 AND upload_id = $2`, w.ID, *w.Upload)
		return err
	})
	err = errors.Join(err, s.each(ctx, `WHERE b.state = 'deleting' AND b.upload_id IS NULL AND b.object_key IS NOT NULL AND NOT `+inUse, func(w copyWork, bucket s3.Bucket) error {
		o := s3.Object{Key: *w.Key}
		if w.Version != nil {
			o.Version = *w.Version
		}
		if err := bucket.Delete(ctx, o); err != nil {
			return err
		}
		_, err := s.Pool.Exec(ctx, `UPDATE backups SET object_key = NULL, storage_id = NULL, copy_state = NULL WHERE id = $1`, w.ID)
		return err
	}))
	_, e := s.Pool.Exec(ctx, `DELETE FROM backups b WHERE state = 'deleting' AND NOT on_host AND upload_id IS NULL AND object_key IS NULL AND NOT `+inUse)
	return errors.Join(err, e)
}

// clearHosts deletes the file of a backup that shall only be in the storage.
func (s *Service) clearHosts(ctx context.Context) error {
	list, err := column[string](ctx, s.Pool, `SELECT b.id::text FROM backups b JOIN hosts h ON h.id = b.host_id
		WHERE b.state = 'ready' AND b.copy_state = 'ready' AND b.on_host AND NOT b.keep_on_host AND h.status = 'online' AND NOT `+inUse)
	for _, id := range list {
		s.keepContents(ctx, id)
		e := s.write(ctx, func(tx pgx.Tx) error {
			// The lock keeps a restore from starting with the file.
			var host string
			err := tx.QueryRow(ctx, `SELECT host_id FROM backups b WHERE id = $1 AND state = 'ready' AND copy_state = 'ready' AND NOT `+inUse+` FOR UPDATE`, id).Scan(&host)
			if db.NotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			call, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			c, err := s.client(call, host)
			if err != nil {
				return err
			}
			if err := c.Call(call, "DELETE", "/backups/"+id, nil, nil); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE backups SET on_host = false WHERE id = $1`, id)
			return err
		})
		if e != nil && ctx.Err() == nil {
			slog.Warn("a host could not delete a backup that is in a storage. The next try follows", "backup", id, "error", e)
		}
	}
	return err
}

// copyOf returns the copy of a backup in its storage.
func (s *Service) copyOf(ctx context.Context, q db.Querier, id string) (bucket s3.Bucket, o s3.Object, err error) {
	var storageID string
	var version *string
	err = q.QueryRow(ctx, `SELECT storage_id, object_key, object_version FROM backups WHERE id = $1 AND copy_state = 'ready'`, id).Scan(&storageID, &o.Key, &version)
	if db.NotFound(err) {
		return bucket, o, httpapi.NotFound("copy of this backup")
	}
	if err != nil {
		return bucket, o, err
	}
	if version != nil {
		o.Version = *version
	}
	st, err := one[storage](ctx, q, "storage", selectStorage+` WHERE s.id = $1`, storageID)
	if err != nil {
		return bucket, o, err
	}
	bucket, err = s.bucket(ctx, q, st)
	return bucket, o, err
}

// openCopy streams a copy from its storage.
func (s *Service) openCopy(ctx context.Context, id string) (io.ReadCloser, string, error) {
	bucket, o, err := s.copyOf(ctx, s.Pool, id)
	if err != nil {
		return nil, "", err
	}
	res, err := bucket.Get(ctx, o)
	if err != nil {
		return nil, "", storageError(err)
	}
	return res.Body, res.Header.Get("Content-Length"), nil
}

// download is what a host needs to restore a backup that it does not have.
func (s *Service) download(ctx context.Context, q db.Querier, id string) (obj, error) {
	bucket, o, err := s.copyOf(ctx, q, id)
	if err != nil {
		return nil, err
	}
	var size int64
	var sum string
	var info json.RawMessage
	err = q.QueryRow(ctx, `SELECT size_bytes, sha256, agent_info FROM backups WHERE id = $1`, id).Scan(&size, &sum, &info)
	return obj{"url": bucket.GetLink(o, linksLast), "size_bytes": size, "sha256": sum, "info": info}, err
}

func storageError(err error) error {
	var known *httpapi.Error
	if errors.As(err, &known) {
		return err
	}
	return httpapi.Conflict("storage_refused", fmt.Sprintf("This did not work: %v", err))
}
