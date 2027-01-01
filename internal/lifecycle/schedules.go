package lifecycle

import (
	"context"
	"errors"
	"strings"
	"time"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
	"github.com/robfig/cron/v3"
)

// tooLate is when a missed run is skipped instead of caught up.
const tooLate = 10 * time.Minute

type target struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

type schedule struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Action         string     `json:"action"`
	Keep           *int       `json:"keep"` // newest backups of each instance
	StorageID      *string    `json:"storage_id"`
	KeepOnHost     bool       `json:"keep_on_host"`
	Target         target     `json:"target"`
	Cron           string     `json:"cron"`
	Timezone       string     `json:"timezone"`
	WarningSeconds int        `json:"warning_seconds"`
	Enabled        bool       `json:"enabled"`
	NextRunAt      *time.Time `json:"next_run_at"`
	UpdatedBy      *string    `json:"updated_by"`
}

func querySchedules(ctx context.Context, q db.Querier, sql string, args ...any) ([]schedule, error) {
	rows, err := q.Query(ctx, `SELECT s.id, s.name, s.action, s.keep, s.storage_id, s.keep_on_host, CASE WHEN s.group_id IS NULL THEN 'instance' ELSE 'group' END, coalesce(s.group_id, s.instance_id), s.cron, s.timezone,
		s.warning_seconds, s.enabled, s.next_run_at, (SELECT username FROM users WHERE id = s.updated_by) FROM schedules s`+sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (x schedule, err error) {
		err = row.Scan(&x.ID, &x.Name, &x.Action, &x.Keep, &x.StorageID, &x.KeepOnHost, &x.Target.Type, &x.Target.ID, &x.Cron, &x.Timezone, &x.WarningSeconds, &x.Enabled, &x.NextRunAt, &x.UpdatedBy)
		x.NextRunAt = utc(x.NextRunAt)
		return x, err
	})
}

func (s *Service) listSchedules(q *httpapi.Request) (any, error) {
	return items(querySchedules(q.Context(), s.Pool, ` WHERE $1::uuid[] IS NULL OR s.instance_id = ANY($1) ORDER BY lower(s.name)`, q.Servers()))
}

// next returns the first time after now, or nil if there is none, such as for
// February 30.
func (x schedule) next(now time.Time) (*time.Time, error) {
	// These two are server settings, not time zones that a person means.
	loc, err := time.LoadLocation(x.Timezone)
	if err != nil || x.Timezone == "" || x.Timezone == "Local" {
		return nil, httpapi.Invalid("This time zone is not known. Use a name such as America/Chicago")
	}
	if strings.Contains(x.Cron, "=") {
		return nil, httpapi.Invalid("The time zone has its own field")
	}
	c, err := cron.ParseStandard(x.Cron)
	if err != nil {
		return nil, httpapi.Invalid("The times are not valid: " + err.Error())
	}
	t := c.Next(now.In(loc))
	if t.IsZero() {
		return nil, httpapi.Invalid("These times never come")
	}
	return &t, nil
}

func (s *Service) createSchedule(q *httpapi.Request) (any, error) {
	return s.saveSchedule(q, `INSERT INTO schedules (name, instance_id, group_id, cron, timezone, warning_seconds, enabled, next_run_at, updated_by, action, keep, storage_id, keep_on_host)
		SELECT $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14 WHERE $1::uuid IS NULL RETURNING id`, nil)
}

func (s *Service) replaceSchedule(q *httpapi.Request) (any, error) {
	return s.saveSchedule(q, `UPDATE schedules SET name = $2, instance_id = $3, group_id = $4, cron = $5, timezone = $6, warning_seconds = $7, enabled = $8,
		next_run_at = $9, updated_by = $10, action = $11, keep = $12, storage_id = $13, keep_on_host = $14, updated_at = now() WHERE id = $1 RETURNING id`, new(q.ID()))
}

func (s *Service) saveSchedule(q *httpapi.Request, sql string, id *string) (any, error) {
	in := schedule{Action: "restart", WarningSeconds: 300, Enabled: true, KeepOnHost: true}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	// A group can have servers that the user may not change.
	if in.Target.Type == "instance" && !q.User.On(in.Target.ID, "operator") || in.Target.Type == "group" && !httpapi.Allows(q.User.Role, "operator") {
		return nil, httpapi.Forbidden()
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return nil, httpapi.Invalid("The schedule needs a name")
	}
	if in.Action == "backup" && in.Keep == nil {
		return nil, httpapi.Invalid("Say how many backups to keep")
	}
	if in.Action != "backup" {
		in.Keep, in.StorageID = nil, nil
	}
	if in.StorageID == nil {
		in.KeepOnHost = true
	}
	next, err := in.next(time.Now())
	if err != nil {
		return nil, err
	}
	if !in.Enabled {
		next = nil
	}
	ctx := q.Context()
	var out schedule
	err = s.write(ctx, func(tx pgx.Tx) error {
		var server, group *string
		if in.Target.Type == "instance" {
			if _, err := lockInstance(ctx, tx, in.Target.ID); err != nil {
				return err
			}
			server = &in.Target.ID
		} else {
			var x int
			err := tx.QueryRow(ctx, `SELECT 1 FROM groups WHERE id = $1 FOR KEY SHARE`, in.Target.ID).Scan(&x)
			if db.NotFound(err) {
				return httpapi.NotFound("group")
			}
			if err != nil {
				return err
			}
			group = &in.Target.ID
		}
		if in.StorageID != nil {
			if _, err := lockStorage(ctx, tx, *in.StorageID); err != nil {
				return err
			}
		}
		var saved string
		err := tx.QueryRow(ctx, sql, id, in.Name, server, group, in.Cron, in.Timezone, in.WarningSeconds, in.Enabled, next, q.User.ID, in.Action, in.Keep, in.StorageID, in.KeepOnHost).Scan(&saved)
		if db.NotFound(err) {
			return httpapi.NotFound("schedule")
		}
		if db.IsUnique(err, "schedules_name_key") {
			return httpapi.Conflict("name_taken", "Another schedule already has that name")
		}
		if err != nil {
			return err
		}
		list, err := querySchedules(ctx, tx, ` WHERE s.id = $1`, saved)
		if err != nil {
			return err
		}
		out = list[0]
		return audit.By(q, audit.Succeeded).On("schedule", saved, in.Name).With("action", in.Action).With("cron", in.Cron).With("timezone", in.Timezone).
			With("target", in.Target).With("enabled", in.Enabled).Write(ctx, tx)
	})
	return out, err
}

func (s *Service) deleteSchedule(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	return nil, s.write(ctx, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM schedules WHERE id = $1 RETURNING name`, q.ID()).Scan(&name)
		if db.NotFound(err) {
			return httpapi.NotFound("schedule")
		}
		if err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).On("schedule", q.ID(), name).Write(ctx, tx)
	})
}

type scheduleRun struct {
	DueAt   time.Time `json:"due_at"`
	Outcome string    `json:"outcome"`
	Reason  *string   `json:"reason"`
	JobID   *string   `json:"job_id"`
	BatchID *string   `json:"batch_id"`
}

func (s *Service) listScheduleRuns(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	if list, err := querySchedules(ctx, s.Pool, ` WHERE s.id = $1`, q.ID()); err != nil {
		return nil, err
	} else if len(list) == 0 {
		return nil, httpapi.NotFound("schedule")
	}
	return items(collect[scheduleRun](ctx, s.Pool, `SELECT due_at, outcome, reason, job_id, batch_id FROM schedule_runs WHERE schedule_id = $1 ORDER BY due_at DESC LIMIT 100`, q.ID()))
}

// runSchedules starts what is due. Each due time is recorded once, together
// with its job and the next time.
func (s *Service) runSchedules(ctx context.Context, now time.Time) error {
	due, err := column[string](ctx, s.Pool, `SELECT id::text FROM schedules WHERE enabled AND next_run_at <= $1 ORDER BY next_run_at`, now)
	for _, id := range due {
		var started string
		e := s.write(ctx, func(tx pgx.Tx) (err error) {
			started, err = s.runSchedule(ctx, tx, id, now)
			return err
		})
		if e == nil && started != "" {
			s.changed(started)
		}
		err = errors.Join(err, e)
	}
	return err
}

func (s *Service) runSchedule(ctx context.Context, tx pgx.Tx, id string, now time.Time) (started string, err error) {
	list, err := querySchedules(ctx, tx, ` WHERE s.id = $1 AND s.enabled AND s.next_run_at <= $2 FOR UPDATE SKIP LOCKED`, id, now)
	if err != nil || len(list) == 0 {
		return "", err
	}
	x := list[0]
	run := scheduleRun{DueAt: *x.NextRunAt, Outcome: "started"}
	if now.Sub(run.DueAt) > tooLate {
		run.Outcome, run.Reason = "skipped", new("missed")
	} else {
		// A refusal undoes what was written so far, but not the record of it.
		err := pgx.BeginFunc(ctx, tx, func(tx pgx.Tx) error { return s.startScheduled(ctx, tx, x, &run) })
		var refused *httpapi.Error
		if errors.As(err, &refused) {
			run = scheduleRun{DueAt: run.DueAt, Outcome: "skipped", Reason: &refused.Code}
		} else if err != nil {
			return "", err
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO schedule_runs (schedule_id, due_at, outcome, reason, job_id, batch_id) VALUES ($1, $2, $3, $4, $5, $6)`,
		x.ID, run.DueAt, run.Outcome, run.Reason, run.JobID, run.BatchID); err != nil {
		return "", err
	}
	next, err := x.next(now)
	var never *httpapi.Error
	if errors.As(err, &never) {
		next = nil // the time zone was dropped from the system, for example
	}
	if _, err := tx.Exec(ctx, `UPDATE schedules SET next_run_at = $2, enabled = $2::timestamptz IS NOT NULL WHERE id = $1`, x.ID, next); err != nil {
		return "", err
	}

	e := audit.Event{ActorType: "schedule", ActorID: x.ID, ActorName: x.Name, Action: "restartGroup", TargetType: "group", TargetID: x.Target.ID, Outcome: audit.Accepted}
	name := `SELECT name FROM groups WHERE id = $1`
	if x.Target.Type == "instance" {
		e.Action, e.TargetType, name = "restartInstance", "instance", `SELECT name FROM instances WHERE id = $1`
	}
	if x.Action == "backup" {
		e.Action = "createBackup"
	}
	if err := tx.QueryRow(ctx, name, x.Target.ID).Scan(&e.TargetName); err != nil {
		return "", err
	}
	if run.Reason != nil {
		e.Outcome = audit.Failed
		e = e.With("skipped", *run.Reason)
	}
	if run.JobID != nil {
		e.JobID = *run.JobID
	}
	if run.BatchID != nil {
		e = e.With("batch_id", *run.BatchID)
	}
	if x.UpdatedBy != nil {
		e = e.With("last_changed_by", *x.UpdatedBy)
	}
	if run.JobID != nil {
		started = x.Target.ID
	}
	return started, e.Write(ctx, tx)
}

func (s *Service) startScheduled(ctx context.Context, tx pgx.Tx, x schedule, run *scheduleRun) error {
	by := jobs.Requester{Name: x.Name, ScheduleID: x.ID}
	p, to := params{WarningSeconds: x.WarningSeconds}, copyTo{x.StorageID, &x.KeepOnHost}
	if x.Target.Type == "group" {
		start := func() (jobs.Batch, error) { return s.startGroup(ctx, tx, x.Target.ID, p, by) }
		if x.Action == "backup" {
			start = func() (jobs.Batch, error) { return s.startGroupBackup(ctx, tx, x.Target.ID, to, by) }
		}
		b, err := start()
		run.BatchID = &b.ID
		return err
	}
	i, err := lockInstance(ctx, tx, x.Target.ID)
	if err != nil {
		return err
	}
	if err := i.available(); err != nil {
		return err
	}
	if err := i.fits(x.Action); err != nil {
		return err
	}
	n := jobs.NewJob{Type: "restart", HostID: i.HostID, InstanceID: i.ID, Params: p}
	if x.Action == "backup" {
		if n, err = newBackup(ctx, tx, i.ID, "scheduled", nil, to, by); err != nil {
			return err
		}
	}
	j, err := s.Runner.Start(ctx, tx, n, by)
	run.JobID = &j.ID
	return err
}
