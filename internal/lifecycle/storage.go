package lifecycle

import (
	"context"
	"strings"
	"time"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/platform/s3"

	"github.com/jackc/pgx/v5"
)

// storage is a bucket for copies of backups.
type storage struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Provider    string    `json:"provider"`
	Endpoint    string    `json:"endpoint"`
	Region      string    `json:"region"`
	Bucket      string    `json:"bucket"`
	Prefix      string    `json:"prefix"`
	AccessKeyID string    `json:"access_key_id"`
	LimitMbit   *int      `json:"upload_limit_mbit"`
	Copies      int       `json:"copies"`
	CopiesBytes int64     `json:"copies_bytes"`
	CreatedAt   time.Time `json:"created_at"`
}

const selectStorage = `SELECT s.id, s.name, s.provider, s.endpoint, s.region, s.bucket, s.prefix, s.access_key_id, s.upload_limit_mbit,
	(SELECT count(*) FROM backups WHERE storage_id = s.id AND copy_state = 'ready'),
	(SELECT coalesce(sum(size_bytes), 0)::bigint FROM backups WHERE storage_id = s.id AND copy_state = 'ready'), s.created_at FROM backup_storage s`

func storagePlace(id string) string { return "backup_storage.secret_key_enc/" + id }

func lockStorage(ctx context.Context, tx pgx.Tx, id string) (storage, error) {
	return one[storage](ctx, tx, "storage", selectStorage+` WHERE s.id = $1 FOR UPDATE OF s`, id)
}

func (s *Service) bucket(ctx context.Context, q db.Querier, st storage) (s3.Bucket, error) {
	b := s3.Bucket{Endpoint: st.Endpoint, Region: st.Region, Name: st.Bucket, AccessKey: st.AccessKeyID}
	var sealed []byte
	if err := q.QueryRow(ctx, `SELECT secret_key_enc FROM backup_storage WHERE id = $1`, st.ID).Scan(&sealed); err != nil {
		return b, err
	}
	plain, err := s.Box.Unseal(storagePlace(st.ID), sealed)
	b.SecretKey = string(plain)
	return b, err
}

func (s *Service) listBackupStorage(q *httpapi.Request) (any, error) {
	return items(collect[storage](q.Context(), s.Pool, selectStorage+` ORDER BY lower(s.name)`))
}

func (s *Service) createBackupStorage(q *httpapi.Request) (any, error) {
	return s.saveStorage(q, "")
}

func (s *Service) replaceBackupStorage(q *httpapi.Request) (any, error) {
	return s.saveStorage(q, q.ID())
}

// saveStorage tries the bucket before it stores anything, because a mistake
// would otherwise only show in the next night.
func (s *Service) saveStorage(q *httpapi.Request, id string) (any, error) {
	var in struct {
		storage
		SecretKey *string `json:"secret_access_key"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	in.Name, in.Endpoint = strings.TrimSpace(in.Name), strings.ToLower(in.Endpoint)
	if in.Name == "" {
		return nil, httpapi.Invalid("The storage needs a name")
	}
	ctx := q.Context()
	bucket := s3.Bucket{Endpoint: in.Endpoint, Region: in.Region, Name: in.Bucket, AccessKey: strings.TrimSpace(in.AccessKeyID)}
	switch {
	case in.SecretKey != nil:
		bucket.SecretKey = strings.TrimSpace(*in.SecretKey)
	case id == "":
		return nil, httpapi.Invalid("The secret key is missing")
	default:
		old, err := one[storage](ctx, s.Pool, "storage", selectStorage+` WHERE s.id = $1`, id)
		if err != nil {
			return nil, err
		}
		known, err := s.bucket(ctx, s.Pool, old)
		if err != nil {
			return nil, err
		}
		bucket.SecretKey = known.SecretKey
	}
	test := ".craftmatrix-check"
	if in.Prefix != "" {
		test = in.Prefix + "/" + test
	}
	check, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := bucket.Check(check, test); err != nil {
		return nil, storageError(err)
	}

	var out storage
	err := s.write(ctx, func(tx pgx.Tx) error {
		var err error
		if id == "" {
			// The place of the key names the row, so the id comes first.
			if err := tx.QueryRow(ctx, `SELECT gen_random_uuid()`).Scan(&in.ID); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO backup_storage (id, name, provider, endpoint, region, bucket, prefix, access_key_id, secret_key_enc, upload_limit_mbit)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`, in.ID, in.Name, in.Provider, in.Endpoint, in.Region, in.Bucket, in.Prefix, bucket.AccessKey,
				s.Box.Seal(storagePlace(in.ID), []byte(bucket.SecretKey)), in.LimitMbit)
		} else {
			in.ID = id
			old, e := lockStorage(ctx, tx, id)
			if e != nil {
				return e
			}
			if old.Endpoint != in.Endpoint || old.Bucket != in.Bucket {
				var used bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM backups WHERE storage_id = $1)`, id).Scan(&used); err != nil {
					return err
				}
				if used {
					return httpapi.Conflict("in_use", "There are copies in the bucket "+old.Bucket+". Add the other bucket as a new storage")
				}
			}
			_, err = tx.Exec(ctx, `UPDATE backup_storage SET name = $2, provider = $3, endpoint = $4, region = $5, bucket = $6, prefix = $7, access_key_id = $8,
				secret_key_enc = $9, upload_limit_mbit = $10 WHERE id = $1`, id, in.Name, in.Provider, in.Endpoint, in.Region, in.Bucket, in.Prefix, bucket.AccessKey,
				s.Box.Seal(storagePlace(id), []byte(bucket.SecretKey)), in.LimitMbit)
		}
		if db.IsUnique(err, "backup_storage_name_key") {
			return httpapi.Conflict("name_taken", "Another storage already has that name")
		}
		if err != nil {
			return err
		}
		if out, err = one[storage](ctx, tx, "storage", selectStorage+` WHERE s.id = $1`, in.ID); err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).On("backup_storage", out.ID, out.Name).With("endpoint", out.Endpoint).With("bucket", out.Bucket).
			With("new_key", in.SecretKey != nil).Write(ctx, tx)
	})
	if err == nil {
		s.wakeCopies() // what failed may work with the new keys
	}
	return out, err
}

func (s *Service) deleteBackupStorage(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	abandon := q.Query("abandon_copies")
	return nil, s.write(ctx, func(tx pgx.Tx) error {
		st, err := lockStorage(ctx, tx, q.ID())
		if err != nil {
			return err
		}
		names, err := column[string](ctx, tx, `SELECT name FROM schedules WHERE storage_id = $1 ORDER BY name`, st.ID)
		if err != nil {
			return err
		}
		if len(names) > 0 {
			return httpapi.Conflict("in_use", "These schedules use it: "+strings.Join(names, ", "))
		}
		var busy bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM backups b WHERE storage_id = $1 AND `+inUse+`)`, st.ID).Scan(&busy); err != nil {
			return err
		}
		if busy {
			return httpapi.Conflict("in_use", "A backup is on its way to or from this storage right now")
		}
		if st.Copies > 0 && (abandon == nil || *abandon != "true") {
			e := httpapi.Conflict("in_use", "There are copies of backups in this storage")
			e.Details = obj{"copies": st.Copies}
			return e
		}
		for _, sql := range []string{
			`UPDATE backups SET storage_id = NULL, copy_state = NULL, copy_error = NULL, copy_retry_at = NULL, copy_parts = NULL, upload_id = NULL, object_key = NULL,
				object_version = NULL, keep_on_host = true, state = CASE WHEN on_host THEN state ELSE 'deleting' END WHERE storage_id = $1`,
			`DELETE FROM backup_storage WHERE id = $1`,
		} {
			if _, err := tx.Exec(ctx, sql, st.ID); err != nil {
				return err
			}
		}
		return audit.By(q, audit.Succeeded).On("backup_storage", st.ID, st.Name).With("abandoned_copies", st.Copies).Write(ctx, tx)
	})
}
