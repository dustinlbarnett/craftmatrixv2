// Package jobs is the second half of module M2: it runs jobs on hosts, one
// after the other in batches, and serves live updates. See README.md.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/events"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"
)

// States of a job. README.md of the repository explains them.
const (
	Waiting      = "waiting"
	Queued       = "queued"
	Running      = "running"
	Disconnected = "disconnected"
	Succeeded    = "succeeded"
	Failed       = "failed"
	Canceled     = "canceled"
	Skipped      = "skipped"
)

// Error codes that the control plane adds to those of the agent.
const (
	CodeHostOffline  = "host_offline"
	CodeInstanceBusy = "instance_busy"
)

// Agents finds the connection to a host. *hosts.Service implements it.
type Agents interface {
	Client(ctx context.Context, hostID string) (*agentapi.Client, error)
	Kick(hostID string)
}

// Job is one operation on one host.
type Job struct {
	ID            string
	Type          string
	HostID        string
	InstanceID    *string
	VolumeID      *string
	BatchID       *string
	Position      *int
	ScheduleID    *string
	RequestedBy   *string
	RequesterName string
	State         string
	Params        json.RawMessage
	StartedAt     *time.Time
	riverID       *int64
}

// Outcome is how a job ended.
type Outcome struct {
	State   string // Succeeded, Failed, Canceled or Skipped
	Code    string // error code, if it failed
	Message string
	LogTail []string
	Result  json.RawMessage // result of the operation, if it succeeded
}

// Action tells the runner how one type of job works. The module that starts
// such jobs registers it.
type Action struct {
	// Prepare may be nil. It runs before Request and may take long, such as
	// to download files and send them to the host. After an interruption it
	// runs again. What it tells note is shown as the first step of the job. Its
	// errors are treated like those of Request.
	Prepare func(ctx context.Context, j Job, note func(message string)) error

	// Request builds the agent's OperationRequest when the job is about to be
	// sent. It may read secrets, which must not go into Job.Params. An
	// *httpapi.Error fails the job. Any other error is tried again.
	Request func(ctx context.Context, q db.Querier, j Job) (any, error)

	// Done stores the effects of the outcome, in the same transaction. It runs
	// exactly once for every job, also if the job was never sent. It must not
	// refuse an outcome: an error is logged and everything is tried again.
	Done func(ctx context.Context, tx pgx.Tx, j Job, o Outcome) error
}

// Rollback returns the jobs that put everything back after a proxy_assignment
// or change_version failed. done holds the batch's jobs in their final states.
type Rollback func(ctx context.Context, tx pgx.Tx, b Batch, done []Job) ([]NewJob, error)

type Config struct {
	Pool   *pgxpool.Pool
	Hub    *events.Hub
	Agents Agents
	Auth   httpapi.Auth // checks open event streams again from time to time

	// River lets other modules add workers and periodic jobs.
	River func(*river.Config)

	// Timing. Zero uses the default.
	RetryEvery   time.Duration // 5 seconds
	OfflineAfter time.Duration // 30 seconds without a connection before a job is sent
}

type Runner struct {
	cfg      Config
	river    *river.Client[pgx.Tx]
	actions  map[string]Action
	rollback Rollback

	mu     sync.Mutex
	active map[string]bool // jobs that a worker follows now
}

func New(cfg Config) (*Runner, error) {
	if cfg.RetryEvery == 0 {
		cfg.RetryEvery = 5 * time.Second
	}
	if cfg.OfflineAfter == 0 {
		cfg.OfflineAfter = 30 * time.Second
	}
	r := &Runner{cfg: cfg, actions: map[string]Action{}, active: map[string]bool{}}
	rc := &river.Config{
		Workers:      river.NewWorkers(),
		Queues:       map[string]river.QueueConfig{river.QueueDefault: {MaxWorkers: 200}}, // they mostly wait for agents
		PeriodicJobs: nil,
		Logger:       slog.Default(),
	}
	if cfg.River != nil {
		cfg.River(rc)
	}
	river.AddWorker(rc.Workers, &worker{r: r})
	var err error
	if r.river, err = river.NewClient(riverpgxv5.New(cfg.Pool), rc); err != nil {
		return nil, err
	}
	cfg.Hub.Register("job", "viewer", func(ctx context.Context, id string) (any, error) { return exists(r.JobView(ctx, cfg.Pool, id)) })
	cfg.Hub.Register("batch", "viewer", func(ctx context.Context, id string) (any, error) { return exists(r.BatchView(ctx, cfg.Pool, id)) })
	return r, nil
}

func exists(v any, err error) (any, error) {
	var e *httpapi.Error
	if errors.As(err, &e) {
		return nil, nil
	}
	return v, err
}

// River is the queue, for modules that insert their own jobs.
func (r *Runner) River() *river.Client[pgx.Tx] { return r.river }

// Register sets the action of a job type. Call it before Run.
func (r *Runner) Register(jobType string, a Action) {
	if _, twice := r.actions[jobType]; twice || a.Request == nil {
		panic("bad or second action for " + jobType)
	}
	r.actions[jobType] = a
}

// RegisterRollback is needed before a proxy_assignment or change_version can start.
func (r *Runner) RegisterRollback(f Rollback) { r.rollback = f }

// Run works on jobs until ctx ends. It continues those that were open when the
// control plane stopped.
func (r *Runner) Run(ctx context.Context) error {
	if err := r.recover(ctx); err != nil {
		return fmt.Errorf("continuing open jobs: %w", err)
	}
	// River gets its own context, because ctx ends before it has stopped.
	if err := r.river.Start(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	t := time.NewTicker(r.cfg.RetryEvery)
	defer t.Stop()
	for {
		if err := r.sweep(ctx); err != nil && ctx.Err() == nil {
			slog.Error("continuing batches", "error", err)
		}
		select {
		case <-ctx.Done():
			// Agents carry on by themselves, so there is nothing to wait for.
			stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			return r.river.StopAndCancel(stop)
		case <-t.C:
		}
	}
}

// recover gives every open job a queue entry again. After a crash, River keeps
// the old entry as running for an hour. The worker ignores that one, because
// the job names another.
func (r *Runner) recover(ctx context.Context) error {
	return pgx.BeginFunc(ctx, r.cfg.Pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, selectJobs+` WHERE state IN ('queued', 'running', 'disconnected') FOR UPDATE`)
		if err != nil {
			return err
		}
		open, err := pgx.CollectRows(rows, scanJob)
		if err != nil {
			return err
		}
		for _, j := range open {
			if j.riverID != nil {
				entry, err := r.river.JobGetTx(ctx, tx, *j.riverID)
				if err != nil && !errors.Is(err, river.ErrNotFound) {
					return err
				}
				if err == nil {
					switch entry.State {
					case rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable, rivertype.JobStateScheduled:
						if entry.Attempt == 0 {
							continue // never picked up
						}
					}
				}
			}
			// It can have reached the agent without us knowing.
			if _, err := tx.Exec(ctx, `UPDATE jobs SET state = 'disconnected' WHERE id = $1`, j.ID); err != nil {
				return err
			}
			if err := r.enqueue(ctx, tx, j.ID); err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *Runner) enqueue(ctx context.Context, tx pgx.Tx, jobID string) error {
	res, err := r.river.InsertTx(ctx, tx, args{JobID: jobID}, nil)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE jobs SET river_job_id = $2 WHERE id = $1`, jobID, res.Job.ID)
	return err
}

const selectJobs = `SELECT id, type, host_id, instance_id, volume_id, batch_id, batch_position, schedule_id, requested_by, requester_name, state, params, started_at, river_job_id FROM jobs`

func scanJob(row pgx.CollectableRow) (j Job, err error) {
	err = row.Scan(&j.ID, &j.Type, &j.HostID, &j.InstanceID, &j.VolumeID, &j.BatchID, &j.Position, &j.ScheduleID,
		&j.RequestedBy, &j.RequesterName, &j.State, &j.Params, &j.StartedAt, &j.riverID)
	return j, err
}

func getJob(ctx context.Context, q db.Querier, id, lock string) (Job, error) {
	rows, err := q.Query(ctx, selectJobs+` WHERE id = $1 `+lock, id)
	if err != nil {
		return Job{}, err
	}
	return pgx.CollectExactlyOneRow(rows, scanJob)
}

func (j Job) finished() bool {
	return j.State == Succeeded || j.State == Failed || j.State == Canceled || j.State == Skipped
}

// effects are announced after the commit.
type effects struct {
	events [][2]string
	hosts  []string
}

func (e *effects) job(j Job) {
	e.events = append(e.events, [2]string{"job", j.ID})
	if j.InstanceID != nil {
		e.events = append(e.events, [2]string{"instance", *j.InstanceID}) // its active_job_id
	}
	if j.BatchID != nil {
		e.events = append(e.events, [2]string{"batch", *j.BatchID})
	}
	e.hosts = append(e.hosts, j.HostID)
}

func (r *Runner) announce(e effects) {
	for _, x := range e.events {
		r.cfg.Hub.Changed(x[0], x[1])
	}
	for _, id := range e.hosts {
		r.cfg.Agents.Kick(id)
	}
}

// change runs f in a transaction and then announces its effects.
func (r *Runner) change(ctx context.Context, f func(tx pgx.Tx, e *effects) error) error {
	var e effects
	err := pgx.BeginFunc(ctx, r.cfg.Pool, func(tx pgx.Tx) error { return f(tx, &e) })
	if err == nil {
		r.announce(e)
	}
	return err
}
