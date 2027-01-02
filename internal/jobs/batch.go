package jobs

import (
	"context"
	"encoding/json"
	"errors"

	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// Kinds of batches.
const (
	GroupRestart    = "group_restart"
	ProxyAssignment = "proxy_assignment"
	DeployWithProxy = "deploy_with_proxy"
	RemoveWithProxy = "remove_with_proxy"
	GroupBackup     = "group_backup"
	RestoreBackup   = "restore_backup"
	ChangeVersion   = "change_version"
	ReplaceWorld    = "replace_world"
	BedrockPlayers  = "bedrock_players"
	GroupStart      = "group_start"
	GroupStop       = "group_stop"
	CopyServer      = "copy_server"
	MoveServer      = "move_server"
)

// Batch is a list of jobs that run one at a time.
type Batch struct {
	ID       string
	Kind     string
	GroupID  *string
	Label    string
	State    string
	Previous json.RawMessage
	Rollback *string
	by       Requester
}

// NewBatch describes a batch to start.
type NewBatch struct {
	Kind    string
	GroupID string // for a kind that acts on a group
	Label   string // name of the group, server or proxy
	// Previous is what a Rollback restores. Required if the batch is
	// undoable, and never holds secrets.
	Previous any
	Jobs     []NewJob
}

// StartBatch adds a batch inside the caller's transaction. The first job that
// fails ends it, and the rest is skipped, unless the jobs are independent. A
// group also skips a server that needs nothing any more. It returns
// instance_busy if the group still has a batch, and the caller must then roll
// back.
func (r *Runner) StartBatch(ctx context.Context, tx pgx.Tx, n NewBatch, by Requester) (Batch, error) {
	if len(n.Jobs) == 0 {
		return Batch{}, errors.New("a batch needs a job")
	}
	if undoable(n.Kind) && r.rollback == nil {
		return Batch{}, errors.New("no rollback is registered for " + n.Kind)
	}
	var previous []byte
	if n.Previous != nil {
		var err error
		if previous, err = json.Marshal(n.Previous); err != nil {
			return Batch{}, err
		}
	}
	var id string
	err := tx.QueryRow(ctx, `INSERT INTO job_batches (kind, group_id, label, requested_by, requester_name, schedule_id, previous)
		VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`,
		n.Kind, null(n.GroupID), n.Label, null(by.UserID), by.Name, null(by.ScheduleID), json.RawMessage(previous)).Scan(&id)
	if db.IsUnique(err, "job_batches_one_per_group_idx") {
		return Batch{}, httpapi.Conflict(CodeInstanceBusy, "Another job is not finished on this group")
	}
	if err != nil {
		return Batch{}, err
	}
	for i, j := range n.Jobs {
		position := i + 1
		if _, err := r.insert(ctx, tx, j, by, Waiting, &id, &position); err != nil {
			return Batch{}, err
		}
	}
	// The events of this first step are not needed. The caller answers with
	// the batch, and the worker announces the job when it starts.
	if err := r.advance(ctx, tx, &effects{}, id); err != nil {
		return Batch{}, err
	}
	return lockBatch(ctx, tx, id)
}

// undoable batches are put back as a whole if a job fails, and cannot be
// stopped halfway.
func undoable(kind string) bool {
	return kind == ProxyAssignment || kind == ChangeVersion || kind == BedrockPlayers || kind == MoveServer
}

// independent batches go on with the next server after one that failed. A group
// restart does not, because what broke one server could break them all.
func independent(kind string) bool {
	return kind == GroupBackup || kind == GroupStart || kind == GroupStop
}

func lockBatch(ctx context.Context, tx pgx.Tx, id string) (Batch, error) {
	var b Batch
	var user, schedule *string
	err := tx.QueryRow(ctx, `SELECT id, kind, group_id, label, state, previous, rollback, requested_by, requester_name, schedule_id
		FROM job_batches WHERE id = $1 FOR UPDATE`, id).
		Scan(&b.ID, &b.Kind, &b.GroupID, &b.Label, &b.State, &b.Previous, &b.Rollback, &user, &b.by.Name, &schedule)
	if db.NotFound(err) {
		return b, httpapi.NotFound("batch")
	}
	if user != nil {
		b.by.UserID = *user
	}
	if schedule != nil {
		b.by.ScheduleID = *schedule
	}
	return b, err
}

func batchJobs(ctx context.Context, tx pgx.Tx, id string) ([]Job, error) {
	rows, err := tx.Query(ctx, selectJobs+` WHERE batch_id = $1 ORDER BY batch_position FOR UPDATE`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanJob)
}

// advance starts the next job of a batch, or ends the batch. The caller holds
// the lock of the batch, or has just created it.
func (r *Runner) advance(ctx context.Context, tx pgx.Tx, e *effects, id string) error {
	nothing := false // to undo
	for {
		b, err := lockBatch(ctx, tx, id)
		if err != nil || b.State != Running {
			return err
		}
		list, err := batchJobs(ctx, tx, id)
		if err != nil {
			return err
		}
		var next *Job
		failed, undoFailed, canceled := false, false, false
		for i := range list {
			switch j := &list[i]; j.State {
			case Queued, Running, Disconnected:
				return nil // finish calls advance again
			case Failed:
				// The jobs of a rollback come after the one that failed.
				undoFailed = undoFailed || failed
				failed = true
			case Canceled:
				canceled = true
			case Waiting:
				if next == nil {
					next = j
				}
			}
		}
		undoing := b.Rollback != nil

		if next != nil && failed && !undoing && !independent(b.Kind) {
			for _, j := range list {
				if j.State == Waiting {
					if err := r.settle(ctx, tx, e, j, Outcome{State: Skipped}); err != nil {
						return err
					}
				}
			}
			continue
		}
		if next != nil {
			if yes, err := pointless(ctx, tx, b.Kind, *next); err != nil {
				return err
			} else if yes {
				if err := r.settle(ctx, tx, e, *next, Outcome{State: Skipped}); err != nil {
					return err
				}
				continue
			}
		}
		if next != nil {
			if stop, err := r.startNext(ctx, tx, e, *next, undoing); err != nil || stop {
				return err
			}
			continue
		}
		if failed && !undoing && !nothing && undoable(b.Kind) {
			undo, err := r.rollback(ctx, tx, b, list)
			if err != nil {
				return err
			}
			if len(undo) == 0 && (b.Kind == ChangeVersion || b.Kind == MoveServer) {
				nothing = true // it failed before it changed anything, or after all that matters
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE job_batches SET rollback = 'running' WHERE id = $1`, id); err != nil {
				return err
			}
			for i, n := range undo {
				position := len(list) + i + 1
				if _, err := r.insert(ctx, tx, n, BySystem(), Waiting, &id, &position); err != nil {
					return err
				}
			}
			continue
		}

		state := Succeeded
		if failed {
			state = Failed
		} else if canceled {
			state = Canceled
		}
		var rollback *string
		if undoing {
			s := Succeeded
			if undoFailed {
				s = Failed
			}
			rollback = &s
		}
		e.events = append(e.events, [2]string{"batch", id})
		_, err = tx.Exec(ctx, `UPDATE job_batches SET state = $2, rollback = $3, finished_at = now() WHERE id = $1`, id, state, rollback)
		return err
	}
}

// pointless reports whether a server needs the job of its group no more,
// because of what happened while it waited.
func pointless(ctx context.Context, tx pgx.Tx, kind string, j Job) (yes bool, err error) {
	switch kind {
	case GroupRestart, GroupStop:
		return stopped(ctx, tx, j)
	case GroupStart:
		// The observed state follows a moment after somebody else's start.
		err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM instances WHERE id = $1 AND observed_state NOT IN ('stopped', 'crashed')) OR EXISTS (SELECT FROM jobs
			WHERE instance_id = $1 AND type = 'start' AND state IN ('queued', 'running', 'disconnected', 'succeeded')
			AND created_at > (SELECT created_at FROM jobs WHERE id = $2))`, j.InstanceID, j.ID).Scan(&yes)
	}
	return yes, err
}

// stopped reports whether somebody stopped or removed the server of a waiting
// job, or is doing so.
func stopped(ctx context.Context, tx pgx.Tx, j Job) (off bool, err error) {
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM instances WHERE id = $1 AND desired_state = 'stopped') OR EXISTS (SELECT FROM jobs
		WHERE instance_id = $1 AND type IN ('stop', 'kill', 'remove') AND state IN ('queued', 'running', 'disconnected'))`, j.InstanceID).Scan(&off)
	return off, err
}

// startNext queues a waiting job. stop means that the batch has to wait now.
// A job of a rollback waits for its host and instance, while any other fails
// if they are not available.
func (r *Runner) startNext(ctx context.Context, tx pgx.Tx, e *effects, j Job, undoing bool) (stop bool, err error) {
	online, err := hostOnline(ctx, tx, j.HostID)
	if err != nil {
		return false, err
	}
	refused := Outcome{State: Failed, Code: CodeHostOffline, Message: "The host is not reachable"}
	if online {
		err := pgx.BeginFunc(ctx, tx, func(tx pgx.Tx) error { // a savepoint, because this can fail
			if _, err := tx.Exec(ctx, `UPDATE jobs SET state = 'queued' WHERE id = $1`, j.ID); err != nil {
				return err
			}
			return r.enqueue(ctx, tx, j.ID)
		})
		if err == nil {
			e.job(j)
			return true, nil
		}
		if !isBusy(err) {
			return false, err
		}
		refused = Outcome{State: Failed, Code: CodeInstanceBusy, Message: "Another job is still running here"}
	}
	if undoing {
		return true, nil // sweep tries again
	}
	return false, r.settle(ctx, tx, e, j, refused)
}

// sweep continues batches in which no job is active.
func (r *Runner) sweep(ctx context.Context) error {
	rows, err := r.cfg.Pool.Query(ctx, `SELECT id::text FROM job_batches b WHERE state = 'running' AND NOT EXISTS (
		SELECT FROM jobs WHERE batch_id = b.id AND state IN ('queued', 'running', 'disconnected'))`)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	for _, id := range ids {
		if e := r.change(ctx, func(tx pgx.Tx, e *effects) error { return r.advance(ctx, tx, e, id) }); e != nil {
			err = errors.Join(err, e)
		}
	}
	return err
}
