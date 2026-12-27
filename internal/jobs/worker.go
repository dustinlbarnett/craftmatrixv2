package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
)

const (
	waitSeconds = 20 // of getOperation
	callTimeout = 30 * time.Second
	// stint is how long one queue entry works. River takes an entry for stuck
	// after an hour, and some jobs take longer.
	stint = 30 * time.Minute
)

type args struct {
	JobID string `json:"job_id"`
}

func (args) Kind() string { return "agent_operation" }

func (args) InsertOpts() river.InsertOpts { return river.InsertOpts{MaxAttempts: 10_000} }

type worker struct {
	river.WorkerDefaults[args]
	r *Runner
}

func (w *worker) Timeout(*river.Job[args]) time.Duration { return -1 }
func (w *worker) NextRetry(*river.Job[args]) time.Time   { return time.Now().Add(w.r.cfg.RetryEvery) }
func (w *worker) Work(ctx context.Context, e *river.Job[args]) error {
	r, id := w.r, e.Args.JobID
	r.mu.Lock()
	taken := r.active[id]
	r.active[id] = true
	r.mu.Unlock()
	if taken {
		return river.JobSnooze(r.cfg.RetryEvery)
	}
	defer func() {
		r.mu.Lock()
		delete(r.active, id)
		r.mu.Unlock()
	}()
	j, err := getJob(ctx, r.cfg.Pool, id, "")
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if j.finished() || j.riverID == nil || *j.riverID != e.ID {
		return nil // an old entry
	}
	return r.follow(ctx, j)
}

// follow brings a job to its end. Every step can be repeated, so it does not
// matter where an earlier try stopped.
//
// Until StartedAt is set, the agent may or may not know the job. It is always
// asked first, because the request must not change once it has arrived.
func (r *Runner) follow(ctx context.Context, j Job) error {
	stop := time.Now().Add(stint)
	offline := time.Time{} // since when
	undoing, err := r.isRollback(ctx, j)
	if err != nil {
		return err
	}
	for revision := 0; ; {
		if time.Now().After(stop) {
			return river.JobSnooze(0)
		}
		c, err := r.cfg.Agents.Client(ctx, j.HostID)
		var gone *httpapi.Error
		if errors.As(err, &gone) {
			return r.finish(ctx, j.ID, Outcome{State: Failed, Code: CodeHostOffline, Message: "The host was removed"})
		}
		if err != nil {
			return err
		}

		op, err := r.next(ctx, c, &j, revision)
		var refused *agentapi.Error
		var local *failure
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err == nil:
			offline = time.Time{}
			if op.State != Running {
				if err := r.finish(ctx, j.ID, outcome(op)); err != nil {
					return err
				}
				r.acknowledge(ctx, c, j.ID)
				return nil
			}
			revision = op.Revision
			continue
		case errors.As(err, &local):
			return r.finish(ctx, j.ID, Outcome{State: Failed, Code: local.code, Message: local.message})
		case errors.As(err, &refused) && refused.Status < 500:
			return r.finish(ctx, j.ID, Outcome{State: Failed, Code: refused.Code, Message: refused.Message})
		}

		var internal *databaseError
		if errors.As(err, &internal) {
			return err // River tries again
		}
		// The connection failed. A job that never left may fail. Any other
		// carries on at the host, so its result has to be fetched later.
		if offline.IsZero() {
			offline = time.Now()
			slog.Warn("lost the connection during a job", "job", j.ID, "host", j.HostID, "error", err)
		}
		if j.State == Queued && errors.Is(err, agentapi.ErrNotSent) && !undoing {
			if time.Since(offline) >= r.cfg.OfflineAfter {
				return r.finish(ctx, j.ID, Outcome{State: Failed, Code: CodeHostOffline, Message: "The host is not reachable"})
			}
		} else if j.State != Disconnected {
			if err := r.disconnected(ctx, &j); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(r.cfg.RetryEvery):
		}
	}
}

// failure ends a job for a reason that did not come from the agent.
type failure struct{ code, message string }

func (f *failure) Error() string { return f.code + ": " + f.message }

type databaseError struct{ error }

func (e *databaseError) Unwrap() error { return e.error }

// next returns newer progress than revision, after sending the job if the
// agent does not know it yet.
func (r *Runner) next(ctx context.Context, c *agentapi.Client, j *Job, revision int) (*agentapi.Operation, error) {
	path := "/operations/" + j.ID
	wait := 0
	if revision > 0 {
		wait = waitSeconds
	}
	call, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var op agentapi.Operation
	err := c.Call(call, "GET", fmt.Sprintf("%s?after_revision=%d&wait_seconds=%d", path, revision, wait), nil, &op)
	if agentapi.HasCode(err, "not_found") {
		if j.StartedAt != nil {
			return nil, &failure{"agent_restarted", "The host no longer knows this job, so its result is not known"}
		}
		var body any
		buildErr := r.prepare(ctx, *j)
		if buildErr == nil {
			body, buildErr = r.actions[j.Type].Request(ctx, r.cfg.Pool, *j)
		}
		var refused *httpapi.Error
		if errors.As(buildErr, &refused) {
			return nil, &failure{refused.Code, refused.Message}
		}
		if buildErr != nil {
			return nil, &databaseError{fmt.Errorf("building the request of a %s job: %w", j.Type, buildErr)}
		}
		// Preparing can take longer than a call.
		call, cancel := context.WithTimeout(ctx, callTimeout)
		defer cancel()
		err = c.Call(call, "PUT", path, body, &op)
		if agentapi.HasCode(err, "operation_mismatch") {
			// An earlier request arrived late, after the agent was asked.
			err = c.Call(call, "GET", path, nil, &op)
		}
		var no *agentapi.Error
		if errors.As(err, &no) {
			return nil, &failure{no.Code, no.Message} // the agent did not accept it
		}
	}
	if err != nil {
		return nil, err
	}
	if op.State == "" {
		return nil, errors.New("the agent sent an incomplete operation")
	}
	// Unchanged progress is stored again only to leave "disconnected".
	if op.Revision == revision && j.State == Running {
		return &op, nil
	}
	return &op, r.progress(ctx, j, &op)
}

// prepareStep is the step for what Prepare does. The agent's steps follow it.
const prepareStep = "get_files"

func (r *Runner) prepare(ctx context.Context, j Job) error {
	prepare := r.actions[j.Type].Prepare
	if prepare == nil {
		return nil
	}
	noted := false
	store := func(state string, message *string) error {
		return r.change(ctx, func(tx pgx.Tx, e *effects) error {
			if _, err := tx.Exec(ctx, `INSERT INTO job_steps AS s (job_id, position, name, state, message, started_at, finished_at)
				VALUES ($1, 1, $2, $3, $4, now(), CASE WHEN $3 <> 'running' THEN now() END)
				ON CONFLICT (job_id, position) DO UPDATE SET state = excluded.state, message = coalesce(excluded.message, s.message), finished_at = excluded.finished_at`,
				j.ID, prepareStep, state, message); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE jobs SET state = 'running' WHERE id = $1 AND state IN ('queued', 'disconnected')`, j.ID)
			e.job(j)
			return err
		})
	}
	err := prepare(ctx, j, func(message string) {
		noted = true
		if err := store(Running, &message); err != nil && ctx.Err() == nil {
			slog.Warn("storing the progress of a job", "job", j.ID, "error", err)
		}
	})
	if !noted || ctx.Err() != nil {
		return err
	}
	if err != nil {
		return errors.Join(err, store(Failed, nil))
	}
	return store(Succeeded, nil)
}

// progress stores what the agent reported.
func (r *Runner) progress(ctx context.Context, j *Job, op *agentapi.Operation) error {
	err := r.change(ctx, func(tx pgx.Tx, e *effects) error {
		tag, err := tx.Exec(ctx, `UPDATE jobs SET state = 'running', progress = $2, started_at = coalesce(started_at, now())
			WHERE id = $1 AND state IN ('queued', 'running', 'disconnected')`, j.ID, min(max(op.Progress, 0), 100))
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		names, states, messages := make([]string, len(op.Steps)), make([]string, len(op.Steps)), make([]*string, len(op.Steps))
		for i, s := range op.Steps {
			names[i], states[i], messages[i] = s.Name, s.State, s.Message
		}
		if _, err := tx.Exec(ctx, `INSERT INTO job_steps AS s (job_id, position, name, state, message, started_at, finished_at)
			SELECT $1, n + (SELECT count(*) FROM job_steps WHERE job_id = $1 AND position = 1 AND name = $5), name, state, message, CASE WHEN state NOT IN ('pending', 'skipped') THEN now() END,
				CASE WHEN state IN ('succeeded', 'failed') THEN now() END
			FROM unnest($2::text[], $3::text[], $4::text[]) WITH ORDINALITY AS x (name, state, message, n)
			ON CONFLICT (job_id, position) DO UPDATE SET name = excluded.name, state = excluded.state, message = excluded.message,
				started_at = coalesce(s.started_at, excluded.started_at), finished_at = coalesce(s.finished_at, excluded.finished_at)`,
			j.ID, names, states, messages, prepareStep); err != nil {
			return err
		}
		e.job(*j)
		return nil
	})
	if err != nil {
		return &databaseError{err}
	}
	j.State = Running
	if j.StartedAt == nil {
		now := time.Now()
		j.StartedAt = &now
	}
	return nil
}

func (r *Runner) disconnected(ctx context.Context, j *Job) error {
	err := r.change(ctx, func(tx pgx.Tx, e *effects) error {
		_, err := tx.Exec(ctx, `UPDATE jobs SET state = 'disconnected' WHERE id = $1 AND state IN ('queued', 'running')`, j.ID)
		e.job(*j)
		return err
	})
	if err == nil {
		j.State = Disconnected
	}
	return err
}

// isRollback reports whether a job puts something back. Such a job waits for
// its host, however long that takes.
func (r *Runner) isRollback(ctx context.Context, j Job) (undoing bool, err error) {
	if j.BatchID == nil {
		return false, nil
	}
	err = r.cfg.Pool.QueryRow(ctx, `SELECT rollback IS NOT NULL FROM job_batches WHERE id = $1`, *j.BatchID).Scan(&undoing)
	return undoing, err
}

func outcome(op *agentapi.Operation) Outcome {
	if op.State == Succeeded {
		return Outcome{State: Succeeded, Result: op.Result}
	}
	o := Outcome{State: Failed, Code: "internal", Message: "The host gave no reason"}
	if op.Error != nil {
		o.Code, o.Message, o.LogTail = op.Error.Code, op.Error.Message, op.Error.LogTail
	}
	return o
}

// acknowledge lets the agent forget a job. If this fails, HostOnline does it.
func (r *Runner) acknowledge(ctx context.Context, c *agentapi.Client, jobID string) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	if err := c.Call(ctx, "DELETE", "/operations/"+jobID, nil, nil); err != nil && !agentapi.HasCode(err, "not_found") {
		slog.Warn("acknowledging a job", "job", jobID, "error", err)
	}
}

// HostOnline acknowledges jobs whose result is stored but whose
// acknowledgment was lost. Pass it to hosts.Service.OnOnline.
func (r *Runner) HostOnline(ctx context.Context, hostID string) {
	c, err := r.cfg.Agents.Client(ctx, hostID)
	if err != nil {
		return
	}
	call, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var known struct {
		Items []agentapi.Operation `json:"items"`
	}
	if err := c.Call(call, "GET", "/operations", nil, &known); err != nil {
		slog.Warn("reading a host's operations", "host", hostID, "error", err)
		return
	}
	for _, op := range known.Items {
		if op.State == Running || !httpapi.IsUUID(op.ID) {
			continue
		}
		if j, err := getJob(ctx, r.cfg.Pool, op.ID, ""); err == nil && j.finished() && j.HostID == hostID {
			r.acknowledge(ctx, c, op.ID)
		}
	}
}
