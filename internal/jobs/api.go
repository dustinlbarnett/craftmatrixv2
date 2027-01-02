package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// View is the Job schema.
type View struct {
	ID          string          `json:"id"`
	Type        string          `json:"type"`
	State       string          `json:"state"`
	Progress    int             `json:"progress"`
	Steps       json.RawMessage `json:"steps"`
	HostID      string          `json:"host_id"`
	InstanceID  *string         `json:"instance_id"`
	VolumeID    *string         `json:"volume_id"`
	BatchID     *string         `json:"batch_id"`
	RequestedBy string          `json:"requested_by"`
	Error       *ErrorView      `json:"error"`
	CreatedAt   time.Time       `json:"created_at"`
	StartedAt   *time.Time      `json:"started_at"`
	FinishedAt  *time.Time      `json:"finished_at"`
	position    int
}

type ErrorView struct {
	Code    string   `json:"code"`
	Message string   `json:"message"`
	LogTail []string `json:"log_tail"`
}

// BatchView is the Batch schema.
type BatchView struct {
	ID          string     `json:"id"`
	Kind        string     `json:"kind"`
	Label       string     `json:"label"`
	State       string     `json:"state"`
	Rollback    *string    `json:"rollback"`
	Jobs        []View     `json:"jobs"`
	RequestedBy string     `json:"requested_by"`
	CreatedAt   time.Time  `json:"created_at"`
	FinishedAt  *time.Time `json:"finished_at"`
}

const selectViews = `SELECT id, type, state, progress,
	(SELECT coalesce(json_agg(json_build_object('name', name, 'state', state, 'message', message) ORDER BY position), '[]') FROM job_steps WHERE job_id = j.id),
	host_id, instance_id, volume_id, batch_id, requester_name, error_code, coalesce(error_message, ''), coalesce(log_tail, '{}'),
	created_at, started_at, finished_at, coalesce(batch_position, 0) FROM jobs j`

func queryViews(ctx context.Context, q db.Querier, sql string, args ...any) ([]View, error) {
	rows, err := q.Query(ctx, selectViews+sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (v View, err error) {
		var code *string
		var e ErrorView
		err = row.Scan(&v.ID, &v.Type, &v.State, &v.Progress, &v.Steps, &v.HostID, &v.InstanceID, &v.VolumeID, &v.BatchID, &v.RequestedBy,
			&code, &e.Message, &e.LogTail, &v.CreatedAt, &v.StartedAt, &v.FinishedAt, &v.position)
		if code != nil {
			e.Code = *code
			v.Error = &e
		}
		v.CreatedAt = v.CreatedAt.UTC()
		return v, err
	})
}

// JobView returns a job as the API shows it. Pass the transaction that
// started it to answer a request.
func (r *Runner) JobView(ctx context.Context, q db.Querier, id string) (View, error) {
	list, err := queryViews(ctx, q, ` WHERE id = $1`, id)
	if err == nil && len(list) == 0 {
		return View{}, httpapi.NotFound("job")
	}
	if err != nil {
		return View{}, err
	}
	return list[0], nil
}

// BatchView returns a batch with its jobs in running order.
func (r *Runner) BatchView(ctx context.Context, q db.Querier, id string) (BatchView, error) {
	var b BatchView
	err := q.QueryRow(ctx, `SELECT id, kind, label, state, rollback, requester_name, created_at, finished_at FROM job_batches WHERE id = $1`, id).
		Scan(&b.ID, &b.Kind, &b.Label, &b.State, &b.Rollback, &b.RequestedBy, &b.CreatedAt, &b.FinishedAt)
	if db.NotFound(err) {
		return b, httpapi.NotFound("batch")
	}
	if err != nil {
		return b, err
	}
	b.CreatedAt = b.CreatedAt.UTC()
	b.Jobs, err = queryViews(ctx, q, ` WHERE batch_id = $1 ORDER BY batch_position`, id)
	return b, err
}

// Handlers returns the operations of this package.
func (r *Runner) Handlers() map[string]httpapi.Handler {
	return map[string]httpapi.Handler{
		"listJobs":    r.listJobs,
		"getJob":      func(q *httpapi.Request) (any, error) { return r.JobView(q.Context(), r.cfg.Pool, q.ID()) },
		"getBatch":    func(q *httpapi.Request) (any, error) { return r.BatchView(q.Context(), r.cfg.Pool, q.ID()) },
		"cancelBatch": r.cancelBatch,
	}
}

// Scopes returns how to find the servers of jobs and batches. A batch changes
// several, and only belongs to somebody who has all of them.
func (r *Runner) Scopes() map[string]httpapi.Scope {
	ask := func(sql string) httpapi.Scope {
		return func(ctx context.Context, id string, servers []string) (ok bool, err error) {
			err = r.cfg.Pool.QueryRow(ctx, sql, id, servers).Scan(&ok)
			return ok, err
		}
	}
	return map[string]httpapi.Scope{
		"job":   ask(`SELECT EXISTS (SELECT FROM jobs WHERE id = $1 AND instance_id = ANY($2::uuid[]))`),
		"batch": ask(`SELECT coalesce(bool_and(coalesce(instance_id = ANY($2::uuid[]), false)), false) FROM jobs WHERE batch_id = $1`),
	}
}

// ForServers is for the event stream.
func (v View) ForServers(may func(string) bool) any {
	if v.InstanceID == nil || !may(*v.InstanceID) {
		return nil
	}
	return v
}

// ForServers follows the same rule as the scope of a batch.
func (b BatchView) ForServers(may func(string) bool) any {
	for _, j := range b.Jobs {
		if j.ForServers(may) == nil {
			return nil
		}
	}
	return b
}

// Streams returns the operations that do not answer with JSON.
func (r *Runner) Streams() map[string]httpapi.Stream {
	return map[string]httpapi.Stream{"streamEvents": r.streamEvents}
}

// key is the place of a job in the list. The jobs of a batch have the same
// time, so their order in the batch counts too.
type key struct {
	Time     time.Time
	Position int
	ID       string
}

func (r *Runner) listJobs(q *httpapi.Request) (any, error) {
	after, err := httpapi.Cursor[key](q)
	if err != nil {
		return nil, err
	}
	if after == nil {
		after = &key{Time: time.Now().Add(24 * time.Hour), ID: "00000000-0000-0000-0000-000000000000"}
	} else if !httpapi.IsUUID(after.ID) {
		return nil, httpapi.Invalid("The cursor is not valid")
	}
	items, err := queryViews(q.Context(), r.cfg.Pool, ` WHERE ($1::uuid IS NULL OR instance_id = $1) AND ($2::uuid IS NULL OR batch_id = $2) AND ($3::text IS NULL OR state = $3)
		AND ($8::uuid[] IS NULL OR instance_id = ANY($8))
		AND (created_at, coalesce(batch_position, 0), id) < ($4, $5, $6::uuid)
		ORDER BY created_at DESC, coalesce(batch_position, 0) DESC, id DESC LIMIT $7`,
		q.Query("instance_id"), q.Query("batch_id"), q.Query("state"), after.Time, after.Position, after.ID, q.Limit()+1, q.Servers())
	return httpapi.NewPage(items, q.Limit(), func(v View) key { return key{v.CreatedAt, v.position, v.ID} }), err
}

func (r *Runner) cancelBatch(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	var out BatchView
	err := r.change(ctx, func(tx pgx.Tx, e *effects) error {
		b, err := lockBatch(ctx, tx, q.ID())
		if err != nil {
			return err
		}
		if b.State == Running {
			if b.Kind == ProxyAssignment {
				// Half of the servers would be left with the wrong proxy.
				return httpapi.Conflict("wrong_state", "A change to a proxy's servers cannot be stopped halfway")
			}
			if b.Kind == MoveServer {
				return httpapi.Conflict("wrong_state", "A move to another host cannot be stopped halfway")
			}
			if b.Kind == ChangeVersion {
				return httpapi.Conflict("wrong_state", "A change of the version cannot be stopped halfway")
			}
			list, err := batchJobs(ctx, tx, b.ID)
			if err != nil {
				return err
			}
			for _, j := range list {
				if j.State == Waiting {
					if err := r.settle(ctx, tx, e, j, Outcome{State: Canceled}); err != nil {
						return err
					}
				}
			}
			if err := r.advance(ctx, tx, e, b.ID); err != nil {
				return err
			}
			if err := audit.By(q, audit.Succeeded).On("batch", b.ID, b.Label).Write(ctx, tx); err != nil {
				return err
			}
		}
		out, err = r.BatchView(ctx, tx, b.ID)
		return err
	})
	return out, err
}

const (
	heartbeat    = 20 * time.Second
	writeTimeout = 20 * time.Second
)

func (r *Runner) streamEvents(q *httpapi.Request) error {
	ch, stop := r.cfg.Hub.Subscribe()
	defer stop()
	out := http.NewResponseController(q.W)
	send := func(format string, args ...any) error {
		out.SetWriteDeadline(time.Now().Add(writeTimeout)) // not every writer supports it
		if _, err := fmt.Fprintf(q.W, format, args...); err != nil {
			return err
		}
		return out.Flush()
	}
	q.W.Header().Set("Content-Type", "text/event-stream")
	q.W.Header().Set("X-Accel-Buffering", "no")
	if err := send(": connected\n\n"); err != nil {
		return nil
	}
	user := q.User
	t := time.NewTicker(heartbeat)
	defer t.Stop()
	for {
		var err error
		select {
		case <-q.Context().Done():
			return nil
		case e, open := <-ch:
			if !open {
				return nil // too slow. The browser connects again
			}
			if data := e.For(httpapi.Allows(user.Role, e.MinRole), user.On); data != nil {
				err = send("event: %s\ndata: %s\n\n", e.Name, data)
			}
		case <-t.C:
			// Signing out, or losing a role, also ends what is already open.
			now, authErr := r.cfg.Auth.Authenticate(q.Request)
			if authErr != nil || now == nil || !now.Ready {
				return nil
			}
			user = now
			err = send(": still here\n\n")
		}
		if err != nil {
			return nil
		}
	}
}
