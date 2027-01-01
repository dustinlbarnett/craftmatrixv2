package identity

import (
	"context"
	"encoding/json"
	"net/netip"
	"strings"
	"time"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

type userView struct {
	ID         string       `json:"id"`
	Username   string       `json:"username"`
	Role       string       `json:"role"`
	Servers    []accessView `json:"servers"`
	MFAEnabled bool         `json:"mfa_enabled"`
	Disabled   bool         `json:"disabled"`
	CreatedAt  time.Time    `json:"created_at"`
}

// accessView is the ServerAccess schema.
type accessView struct {
	InstanceID string `json:"instance_id"`
	Role       string `json:"role"`
}

func (a *account) view() userView {
	servers := []accessView{}
	for _, x := range a.servers {
		servers = append(servers, accessView{x.InstanceID, x.Role})
	}
	return userView{a.id, a.name, a.role, servers, a.mfaConfirmed != nil, a.disabled != nil, a.created.UTC()}
}

const accountsLock = 0x43726d79 // any number that nothing else uses

// changeAccounts runs one change of accounts at a time, so that two admins
// cannot remove each other and leave none.
func (s *Service) changeAccounts(ctx context.Context, f func(tx pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, accountsLock); err != nil {
			return err
		}
		return f(tx)
	})
}

func insertUser(ctx context.Context, tx pgx.Tx, a *account, name, hash, role string, mustChange bool) error {
	err := tx.QueryRow(ctx, `INSERT INTO users AS u (username, password_hash, role, must_change_password)
		VALUES ($1, $2, $3, $4) RETURNING `+accountColumns, name, hash, role, mustChange).Scan(a.fields()...)
	if db.IsUnique(err, "users_username_key") {
		return httpapi.Conflict("name_taken", "That user name is already used")
	}
	return err
}

func getUser(ctx context.Context, tx pgx.Tx, id string) (account, error) {
	var a account
	err := tx.QueryRow(ctx, `SELECT `+accountColumns+` FROM users u WHERE u.id = $1 FOR UPDATE`, id).Scan(a.fields()...)
	if db.NotFound(err) {
		return a, httpapi.NotFound("user")
	}
	return a, err
}

// setServers replaces the roles that a user has on single servers.
func setServers(ctx context.Context, tx pgx.Tx, a *account, list []accessView) error {
	if _, err := tx.Exec(ctx, `DELETE FROM server_access WHERE user_id = $1`, a.id); err != nil {
		return err
	}
	for _, x := range list {
		tag, err := tx.Exec(ctx, `INSERT INTO server_access (user_id, instance_id, role) SELECT $1, id, $3 FROM instances WHERE id = $2 AND removed_at IS NULL`, a.id, x.InstanceID, x.Role)
		if db.IsUnique(err, "server_access_pkey") {
			return httpapi.Invalid("A server is in the list twice")
		}
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return httpapi.NotFound("server or proxy")
		}
	}
	return tx.QueryRow(ctx, `SELECT `+accountColumns+` FROM users u WHERE u.id = $1`, a.id).Scan(a.fields()...)
}

// endSessions signs a user out everywhere, except in the given session.
func endSessions(ctx context.Context, tx pgx.Tx, userID string, except []byte) error {
	_, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1 AND token_hash IS DISTINCT FROM $2`, userID, except)
	return err
}

// keepAdmin fails if no other active admin exists.
func keepAdmin(ctx context.Context, tx pgx.Tx, a account) error {
	if a.role != "admin" || a.disabled != nil {
		return nil
	}
	var other bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM users WHERE role = 'admin' AND disabled_at IS NULL AND id <> $1)`, a.id).Scan(&other)
	if err == nil && !other {
		return httpapi.Conflict("last_admin", "This is the last active admin")
	}
	return err
}

func (s *Service) listUsers(q *httpapi.Request) (any, error) {
	rows, err := s.Pool.Query(q.Context(), `SELECT `+accountColumns+` FROM users u ORDER BY lower(u.username)`)
	if err != nil {
		return nil, err
	}
	items, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (userView, error) {
		var a account
		err := r.Scan(a.fields()...)
		return a.view(), err
	})
	return httpapi.List[userView]{Items: items}, err
}

func (s *Service) createUser(q *httpapi.Request) (any, error) {
	var in struct {
		Username string       `json:"username"`
		Role     string       `json:"role"`
		Servers  []accessView `json:"servers"`
		Password string       `json:"temporary_password"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	hash, err := hashPassword(ctx, in.Password)
	if err != nil {
		return nil, err
	}
	var a account
	err = s.changeAccounts(ctx, func(tx pgx.Tx) error {
		if err := insertUser(ctx, tx, &a, in.Username, hash, in.Role, true); err != nil {
			return err
		}
		e := audit.By(q, audit.Succeeded).On("user", a.id, a.name).With("role", a.role)
		if len(in.Servers) > 0 && a.role != "admin" {
			if err := setServers(ctx, tx, &a, in.Servers); err != nil {
				return err
			}
			e = e.With("servers", a.servers)
		}
		return e.Write(ctx, tx)
	})
	return a.view(), err
}

func (s *Service) updateUser(q *httpapi.Request) (any, error) {
	var in struct {
		Role     *string       `json:"role"`
		Servers  *[]accessView `json:"servers"`
		Disabled *bool         `json:"disabled"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	var a account
	err := s.changeAccounts(ctx, func(tx pgx.Tx) error {
		var err error
		if a, err = getUser(ctx, tx, q.ID()); err != nil {
			return err
		}
		e := audit.By(q, audit.Succeeded).On("user", a.id, a.name)
		disable := in.Disabled != nil && *in.Disabled
		if disable || in.Role != nil && *in.Role != "admin" {
			if err := keepAdmin(ctx, tx, a); err != nil {
				return err
			}
		}
		if in.Role != nil {
			e = e.With("role", *in.Role).With("previous_role", a.role)
			a.role = *in.Role
		}
		if in.Disabled != nil {
			e = e.With("disabled", disable)
			if !disable {
				a.disabled = nil
			} else if a.disabled == nil {
				now := s.Now()
				a.disabled = &now
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET role = $2, disabled_at = $3, updated_at = now() WHERE id = $1`, a.id, a.role, a.disabled); err != nil {
			return err
		}
		if a.role == "admin" {
			in.Servers = &[]accessView{} // that role has everything
		}
		if in.Servers != nil {
			before := a.servers
			if err := setServers(ctx, tx, &a, *in.Servers); err != nil {
				return err
			}
			if len(before)+len(a.servers) > 0 {
				e = e.With("servers", a.servers).With("previous_servers", before)
			}
		}
		if disable {
			if err := endSessions(ctx, tx, a.id, nil); err != nil {
				return err
			}
			if err := forgetDevices(ctx, tx, a.id, nil); err != nil {
				return err
			}
		}
		return e.Write(ctx, tx)
	})
	return a.view(), err
}

func (s *Service) deleteUser(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	return nil, s.changeAccounts(ctx, func(tx pgx.Tx) error {
		a, err := getUser(ctx, tx, q.ID())
		if err != nil {
			return err
		}
		if err := keepAdmin(ctx, tx, a); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM users WHERE id = $1`, a.id); err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).On("user", a.id, a.name).Write(ctx, tx)
	})
}

func (s *Service) resetUserCredentials(q *httpapi.Request) (any, error) {
	var in struct {
		Password string `json:"temporary_password"`
		ClearMFA bool   `json:"clear_mfa"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	hash, err := hashPassword(ctx, in.Password)
	if err != nil {
		return nil, err
	}
	return nil, s.changeAccounts(ctx, func(tx pgx.Tx) error {
		a, err := getUser(ctx, tx, q.ID())
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2, must_change_password = true, updated_at = now() WHERE id = $1`, a.id, hash); err != nil {
			return err
		}
		if in.ClearMFA {
			if _, err := tx.Exec(ctx, `UPDATE users SET mfa_secret_enc = NULL, mfa_confirmed_at = NULL, mfa_last_step = NULL WHERE id = $1`, a.id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM user_recovery_codes WHERE user_id = $1`, a.id); err != nil {
				return err
			}
		}
		if err := endSessions(ctx, tx, a.id, nil); err != nil {
			return err
		}
		if err := forgetDevices(ctx, tx, a.id, nil); err != nil {
			return err
		}
		// The person was locked out and now has a new password.
		if _, err := tx.Exec(ctx, `DELETE FROM login_throttles WHERE key = $1`, userKey(a.name)); err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).On("user", a.id, a.name).With("clear_mfa", in.ClearMFA).Write(ctx, tx)
	})
}

type auditView struct {
	ID         int64           `json:"id"`
	OccurredAt time.Time       `json:"occurred_at"`
	ActorType  string          `json:"actor_type"`
	ActorID    *string         `json:"actor_id"`
	ActorName  string          `json:"actor_name"`
	SourceIP   *netip.Addr     `json:"source_ip"`
	Action     string          `json:"action"`
	TargetType *string         `json:"target_type"`
	TargetID   *string         `json:"target_id"`
	TargetName *string         `json:"target_name"`
	Outcome    string          `json:"outcome"`
	JobID      *string         `json:"job_id"`
	Details    json.RawMessage `json:"details"`
	Result     *string         `json:"result"`
}

// acceptedResult is what came of an accepted event e. The log only grows, so
// the event itself never changes, and its result is looked up when it is read.
// Work that starts with the event has the same time, because now() is the time
// of the transaction. That finds the jobs of events that name none.
const acceptedResult = `CASE
	WHEN e.outcome <> 'accepted' THEN NULL
	WHEN e.action = 'updateAgent' THEN coalesce(
		(SELECT nullif(n.outcome, 'accepted') FROM audit_events n WHERE n.target_type = 'host' AND n.target_id = e.target_id
			AND n.action = e.action AND n.id > e.id ORDER BY n.id LIMIT 1),
		(SELECT 'running' FROM hosts h WHERE h.id = e.target_id::uuid AND h.removed_at IS NULL
			AND h.agent_update ->> 'state' = 'running' AND (h.agent_update ->> 'started_at')::timestamptz = e.occurred_at))
	WHEN e.action = 'copyBackup' THEN
		(SELECT CASE b.copy_state WHEN 'ready' THEN 'succeeded' WHEN 'failed' THEN 'failed' ELSE 'running' END FROM backups b
			WHERE b.id = e.target_id::uuid AND b.copy_state IS NOT NULL AND NOT EXISTS (SELECT FROM audit_events n
				WHERE n.target_type = 'backup' AND n.target_id = e.target_id AND n.action = e.action AND n.id > e.id))
	ELSE (SELECT CASE WHEN w.state IN ('succeeded', 'failed', 'canceled') THEN w.state WHEN w.state = 'skipped' THEN 'canceled' ELSE 'running' END
		FROM (SELECT coalesce(
			(SELECT state FROM job_batches WHERE id = (e.details ->> 'batch_id')::uuid),
			(SELECT state FROM jobs WHERE id = e.job_id),
			(SELECT coalesce(b.state, j.state) FROM jobs j LEFT JOIN job_batches b ON b.id = j.batch_id
				WHERE j.instance_id = CASE WHEN e.target_type = 'instance' THEN e.target_id::uuid END AND j.created_at = e.occurred_at
				ORDER BY j.batch_position LIMIT 1)) AS state) w
		WHERE w.state IS NOT NULL)
	END`

func (s *Service) listAuditEvents(q *httpapi.Request) (any, error) {
	before, err := httpapi.Cursor[int64](q)
	if err != nil {
		return nil, err
	}
	from, err := q.Time("from")
	if err != nil {
		return nil, err
	}
	to, err := q.Time("to")
	if err != nil {
		return nil, err
	}
	target := q.Query("target_id")
	if target != nil && httpapi.IsUUID(*target) {
		*target = strings.ToLower(*target)
	}
	rows, err := s.Pool.Query(q.Context(), `SELECT id, occurred_at, actor_type, actor_id, actor_name, source_ip, action,
			target_type, target_id, target_name, outcome, job_id, details, `+acceptedResult+`
		FROM audit_events e
		WHERE ($1::bigint IS NULL OR id < $1) AND ($2::uuid IS NULL OR actor_id = $2) AND ($3::text IS NULL OR target_id = $3)
			AND ($4::text IS NULL OR action = $4) AND ($5::timestamptz IS NULL OR occurred_at >= $5) AND ($6::timestamptz IS NULL OR occurred_at <= $6)
		ORDER BY id DESC LIMIT $7`,
		before, q.Query("actor_id"), target, q.Query("action"), from, to, q.Limit()+1)
	if err != nil {
		return nil, err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[auditView])
	return httpapi.NewPage(items, q.Limit(), func(e auditView) int64 { return e.ID }), err
}
