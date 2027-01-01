package jobs

import (
	"context"
	"encoding/json"
	"fmt"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// Requester is who asked for a job.
type Requester struct {
	UserID     string // empty for a schedule or the platform
	Name       string // user name, schedule name or "system"
	ScheduleID string
}

// ByUser is the requester of an API request.
func ByUser(q *httpapi.Request) Requester { return Requester{UserID: q.User.ID, Name: q.User.Name} }

// BySystem is the requester of work that nobody asked for directly.
func BySystem() Requester { return Requester{Name: "system"} }

// NewJob describes a job to start.
type NewJob struct {
	Type       string
	HostID     string
	InstanceID string // empty only for delete_volume, upload_backup, and a remove of what a move left
	VolumeID   string
	// Params is stored with the job for Action.Request and Action.Done. It
	// must not hold secrets.
	Params any
}

func null(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (r *Runner) insert(ctx context.Context, tx pgx.Tx, n NewJob, by Requester, state string, batch *string, position *int) (Job, error) {
	if _, ok := r.actions[n.Type]; !ok {
		return Job{}, fmt.Errorf("no action is registered for %s jobs", n.Type)
	}
	params := []byte("{}")
	if n.Params != nil {
		var err error
		if params, err = json.Marshal(n.Params); err != nil {
			return Job{}, err
		}
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO jobs (type, host_id, instance_id, volume_id, batch_id, batch_position, schedule_id, requested_by, requester_name, state, params)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING id`, n.Type, n.HostID, null(n.InstanceID), null(n.VolumeID),
		batch, position, null(by.ScheduleID), null(by.UserID), by.Name, state, json.RawMessage(params)).Scan(&id); err != nil {
		return Job{}, err
	}
	return getJob(ctx, tx, id, "")
}

// Start adds a job inside the caller's transaction. It runs once that
// transaction is committed. It returns host_offline or instance_busy if the
// job cannot run now, and the caller must then roll back.
func (r *Runner) Start(ctx context.Context, tx pgx.Tx, n NewJob, by Requester) (Job, error) {
	online, err := hostOnline(ctx, tx, n.HostID)
	if err != nil {
		return Job{}, err
	}
	if !online {
		return Job{}, httpapi.Conflict(CodeHostOffline, "The host is not reachable")
	}
	j, err := r.insert(ctx, tx, n, by, Queued, nil, nil)
	if isBusy(err) {
		return Job{}, httpapi.Conflict(CodeInstanceBusy, "Another job is still running here")
	}
	if err != nil {
		return Job{}, err
	}
	return j, r.enqueue(ctx, tx, j.ID)
}

func isBusy(err error) bool {
	return db.IsUnique(err, "jobs_one_active_per_instance_idx") || db.IsUnique(err, "jobs_one_active_per_volume_idx")
}

func hostOnline(ctx context.Context, q db.Querier, hostID string) (online bool, err error) {
	err = q.QueryRow(ctx, `SELECT EXISTS (SELECT FROM hosts WHERE id = $1 AND status = 'online' AND removed_at IS NULL)`, hostID).Scan(&online)
	return online, err
}

// settle ends a job, stores its effects and writes the audit log.
func (r *Runner) settle(ctx context.Context, tx pgx.Tx, e *effects, j Job, o Outcome) error {
	var code, message *string
	if o.State == Failed {
		if o.Code == "" {
			o.Code = "internal"
		}
		code, message = &o.Code, &o.Message
	}
	if o.LogTail == nil {
		o.LogTail = []string{}
	}
	if _, err := tx.Exec(ctx, `UPDATE jobs SET state = $2, error_code = $3, error_message = $4, log_tail = $5, result = $6, finished_at = now(),
		progress = CASE WHEN $2 = 'succeeded' THEN 100 ELSE progress END WHERE id = $1`,
		j.ID, o.State, code, message, o.LogTail, o.Result); err != nil {
		return err
	}
	j.State = o.State
	if done := r.actions[j.Type].Done; done != nil {
		if err := done(ctx, tx, j, o); err != nil {
			return fmt.Errorf("storing the effects of a %s job: %w", j.Type, err)
		}
	}
	e.job(j)
	if o.State != Succeeded && o.State != Failed {
		return nil // nothing happened. The batch explains why
	}
	ev := audit.System("job."+j.Type, o.State)
	ev.JobID = j.ID
	if code != nil {
		ev = ev.With("error_code", *code)
	}
	ev = ev.With("requested_by", j.RequesterName)
	var name string
	var err error
	if j.InstanceID != nil {
		err = tx.QueryRow(ctx, `SELECT name FROM instances WHERE id = $1`, *j.InstanceID).Scan(&name)
		ev = ev.On("instance", *j.InstanceID, name)
	} else if j.VolumeID == nil {
		err = tx.QueryRow(ctx, `SELECT name FROM hosts WHERE id = $1`, j.HostID).Scan(&name)
		ev = ev.On("host", j.HostID, name)
	} else {
		err = tx.QueryRow(ctx, `SELECT label FROM volumes WHERE id = $1`, *j.VolumeID).Scan(&name)
		ev = ev.On("volume", *j.VolumeID, name)
	}
	if err != nil && !db.NotFound(err) {
		return err
	}
	return ev.Write(ctx, tx)
}

// finish ends a running job and lets its batch continue. It does nothing if
// the job has ended before.
func (r *Runner) finish(ctx context.Context, jobID string, o Outcome) error {
	return r.change(ctx, func(tx pgx.Tx, e *effects) error {
		// A batch is always locked before its jobs.
		var batch *string
		if err := tx.QueryRow(ctx, `SELECT batch_id FROM jobs WHERE id = $1`, jobID).Scan(&batch); err != nil {
			return err
		}
		if batch != nil {
			if _, err := lockBatch(ctx, tx, *batch); err != nil {
				return err
			}
		}
		j, err := getJob(ctx, tx, jobID, "FOR UPDATE")
		if err != nil || j.finished() {
			return err
		}
		if err := r.settle(ctx, tx, e, j, o); err != nil {
			return err
		}
		if batch != nil {
			return r.advance(ctx, tx, e, *batch)
		}
		return nil
	})
}

// HostRemoved is a hosts.RemoveHook. A host without instances can only have
// open jobs that delete volumes or copy backups.
func (r *Runner) HostRemoved(ctx context.Context, tx pgx.Tx, hostID string, _ bool) (func(), error) {
	rows, err := tx.Query(ctx, selectJobs+` WHERE host_id = $1 AND state IN ('queued', 'running', 'disconnected') FOR UPDATE`, hostID)
	if err != nil {
		return nil, err
	}
	open, err := pgx.CollectRows(rows, scanJob)
	if err != nil {
		return nil, err
	}
	var e effects
	for _, j := range open {
		if err := r.settle(ctx, tx, &e, j, Outcome{State: Failed, Code: CodeHostOffline, Message: "The host was removed"}); err != nil {
			return nil, err
		}
	}
	return func() { r.announce(e) }, nil
}
