package lifecycle

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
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

// allows reports whether the user has a role on the target. A group can have
// servers that the user may not change, so it needs the role for all of them.
func (t target) allows(u *httpapi.User, needed string) bool {
	if t.Type == "instance" {
		return u.On(t.ID, needed)
	}
	return httpapi.Allows(u.Role, needed)
}

type schedule struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Action         string     `json:"action"`
	Command        *string    `json:"command"`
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
	rows, err := q.Query(ctx, `SELECT s.id, s.name, s.action, s.command, s.keep, s.storage_id, s.keep_on_host, CASE WHEN s.group_id IS NULL THEN 'instance' ELSE 'group' END, coalesce(s.group_id, s.instance_id), s.cron, s.timezone,
		s.warning_seconds, s.enabled, s.next_run_at, (SELECT username FROM users WHERE id = s.updated_by) FROM schedules s`+sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (x schedule, err error) {
		err = row.Scan(&x.ID, &x.Name, &x.Action, &x.Command, &x.Keep, &x.StorageID, &x.KeepOnHost, &x.Target.Type, &x.Target.ID, &x.Cron, &x.Timezone, &x.WarningSeconds, &x.Enabled, &x.NextRunAt, &x.UpdatedBy)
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
	return s.saveSchedule(q, `INSERT INTO schedules (name, instance_id, group_id, cron, timezone, warning_seconds, enabled, next_run_at, updated_by, action, keep, storage_id, keep_on_host, command)
		SELECT $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15 WHERE $1::uuid IS NULL RETURNING id`, nil)
}

func (s *Service) replaceSchedule(q *httpapi.Request) (any, error) {
	return s.saveSchedule(q, `UPDATE schedules SET name = $2, instance_id = $3, group_id = $4, cron = $5, timezone = $6, warning_seconds = $7, enabled = $8,
		next_run_at = $9, updated_by = $10, action = $11, keep = $12, storage_id = $13, keep_on_host = $14, command = $15, updated_at = now() WHERE id = $1 RETURNING id`, new(q.ID()))
}

func (s *Service) saveSchedule(q *httpapi.Request, sql string, id *string) (any, error) {
	in := schedule{Action: "restart", WarningSeconds: 300, Enabled: true, KeepOnHost: true}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	if !in.Target.allows(q.User, "operator") {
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
	if in.Action != "command" {
		in.Command = nil
	} else if !in.Target.allows(q.User, "admin") {
		return nil, httpapi.Fail(403, "forbidden", "Only Admins can schedule commands")
	} else if in.Command == nil {
		return nil, httpapi.Invalid("Say which command to send")
	} else {
		c, err := cleanCommand(*in.Command)
		if err != nil {
			return nil, err
		}
		in.Command = &c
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
			i, err := lockInstance(ctx, tx, in.Target.ID)
			if err != nil {
				return err
			}
			if in.Action == "command" && i.Kind != "server" {
				return httpapi.Invalid("Only servers take commands, not proxies")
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
		err := tx.QueryRow(ctx, sql, id, in.Name, server, group, in.Cron, in.Timezone, in.WarningSeconds, in.Enabled, next, q.User.ID, in.Action, in.Keep, in.StorageID, in.KeepOnHost, in.Command).Scan(&saved)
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
		e := audit.By(q, audit.Succeeded)
		if in.Command != nil {
			e = e.With("command", *in.Command)
		}
		return e.On("schedule", saved, in.Name).With("action", in.Action).With("cron", in.Cron).With("timezone", in.Timezone).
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
	Message *string   `json:"message"` // of a command: the answer, or what went wrong
	JobID   *string   `json:"job_id"`
	BatchID *string   `json:"batch_id"`
}

func (s *Service) listScheduleRuns(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	list, err := querySchedules(ctx, s.Pool, ` WHERE s.id = $1`, q.ID())
	if err != nil {
		return nil, err
	} else if len(list) == 0 {
		return nil, httpapi.NotFound("schedule")
	}
	// The answer to a command is part of the log, which Viewers cannot read.
	return items(collect[scheduleRun](ctx, s.Pool, `SELECT due_at, outcome, reason, CASE WHEN $2 THEN message END, job_id, batch_id FROM schedule_runs WHERE schedule_id = $1 ORDER BY due_at DESC LIMIT 100`,
		q.ID(), list[0].Target.allows(q.User, "operator")))
}

// runSchedules starts what is due. Each due time is recorded once, together
// with its job and the next time.
func (s *Service) runSchedules(ctx context.Context, now time.Time) error {
	due, err := column[string](ctx, s.Pool, `SELECT id::text FROM schedules WHERE enabled AND next_run_at <= $1 ORDER BY next_run_at`, now)
	for _, id := range due {
		var started string
		var send *sending
		e := s.write(ctx, func(tx pgx.Tx) (err error) {
			started, send, err = s.runSchedule(ctx, tx, id, now)
			return err
		})
		if e == nil && started != "" {
			s.changed(started)
		}
		if e == nil && send != nil {
			e = s.sendScheduled(ctx, *send)
		}
		err = errors.Join(err, e)
	}
	return err
}

func (s *Service) runSchedule(ctx context.Context, tx pgx.Tx, id string, now time.Time) (started string, send *sending, err error) {
	list, err := querySchedules(ctx, tx, ` WHERE s.id = $1 AND s.enabled AND s.next_run_at <= $2 FOR UPDATE SKIP LOCKED`, id, now)
	if err != nil || len(list) == 0 {
		return "", nil, err
	}
	x := list[0]
	run := scheduleRun{DueAt: *x.NextRunAt, Outcome: "started"}
	if now.Sub(run.DueAt) > tooLate {
		run.Outcome, run.Reason = "skipped", new("missed")
	} else {
		// A refusal undoes what was written so far, but not the record of it.
		err := pgx.BeginFunc(ctx, tx, func(tx pgx.Tx) (err error) {
			if x.Action == "command" {
				send, err = s.receivers(ctx, tx, x)
				return err
			}
			return s.startScheduled(ctx, tx, x, &run)
		})
		var refused *httpapi.Error
		if errors.As(err, &refused) {
			send = nil
			run = scheduleRun{DueAt: run.DueAt, Outcome: "skipped", Reason: &refused.Code}
		} else if err != nil {
			return "", nil, err
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO schedule_runs (schedule_id, due_at, outcome, reason, job_id, batch_id) VALUES ($1, $2, $3, $4, $5, $6)`,
		x.ID, run.DueAt, run.Outcome, run.Reason, run.JobID, run.BatchID); err != nil {
		return "", nil, err
	}
	next, err := x.next(now)
	var never *httpapi.Error
	if errors.As(err, &never) {
		next = nil // the time zone was dropped from the system, for example
	}
	if _, err := tx.Exec(ctx, `UPDATE schedules SET next_run_at = $2, enabled = $2::timestamptz IS NOT NULL WHERE id = $1`, x.ID, next); err != nil {
		return "", nil, err
	}

	e := audit.Event{ActorType: "schedule", ActorID: x.ID, ActorName: x.Name, Action: x.Action + "Group", TargetType: "group", TargetID: x.Target.ID, Outcome: audit.Accepted}
	// Starts and stops of a group are no operations of the API, but named like one.
	name := `SELECT name FROM groups WHERE id = $1`
	if x.Target.Type == "instance" {
		e.Action, e.TargetType, name = x.Action+"Instance", "instance", `SELECT name FROM instances WHERE id = $1`
	}
	switch x.Action {
	case "backup":
		e.Action = "createBackup"
	case "command":
		e.Action = "sendCommand"
		e = e.With("command", *x.Command)
	}
	if err := tx.QueryRow(ctx, name, x.Target.ID).Scan(&e.TargetName); err != nil {
		return "", nil, err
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
	if send != nil {
		send.event = e
	}
	return started, send, e.Write(ctx, tx)
}

func (s *Service) startScheduled(ctx context.Context, tx pgx.Tx, x schedule, run *scheduleRun) error {
	by := jobs.Requester{Name: x.Name, ScheduleID: x.ID}
	p, to := params{WarningSeconds: x.WarningSeconds}, copyTo{x.StorageID, &x.KeepOnHost}
	if x.Target.Type == "group" {
		start := func() (jobs.Batch, error) { return s.startGroup(ctx, tx, x.Target.ID, x.Action, p, by) }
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
	n := jobs.NewJob{Type: x.Action, HostID: i.HostID, InstanceID: i.ID, Params: p}
	if x.Action == "backup" {
		if n, err = newBackup(ctx, tx, i.ID, "scheduled", nil, to, by); err != nil {
			return err
		}
	}
	j, err := s.Runner.Start(ctx, tx, n, by)
	run.JobID = &j.ID
	return err
}

// sending is a command that is due. It goes out once its run is stored, so that
// it is never sent twice.
type sending struct {
	schedule schedule
	servers  []receiver
	event    audit.Event
}

type receiver struct{ ID, Name string }

// receivers finds the servers that a command can reach now. Those of a group
// that do not run are left out.
func (s *Service) receivers(ctx context.Context, tx pgx.Tx, x schedule) (*sending, error) {
	if x.Target.Type == "instance" {
		i, err := getInstance(ctx, tx, x.Target.ID)
		if err != nil {
			return nil, err
		}
		if !i.HostOnline {
			return nil, httpapi.Conflict("host_offline", "The host of "+i.Name+" is not reachable")
		}
		return &sending{schedule: x, servers: []receiver{{i.ID, i.Name}}}, i.fits("command")
	}
	list, err := collect[receiver](ctx, tx, `SELECT i.id, i.name FROM group_members m JOIN instances i ON i.id = m.instance_id
		WHERE m.group_id = $1 AND i.kind = 'server' AND i.observed_state = ANY($2) AND i.removed_at IS NULL ORDER BY m.position`, x.Target.ID, fitting["command"])
	if err == nil && len(list) == 0 {
		err = httpapi.Conflict("wrong_state", "No server in the group is running")
	}
	return &sending{schedule: x, servers: list}, err
}

// maxMessage is how many characters of the answers to a command are kept.
const maxMessage = 1000

// sendScheduled sends a command to its servers at the same time, and stores
// what they answered.
func (s *Service) sendScheduled(ctx context.Context, x sending) error {
	type answer struct {
		code, text string
	}
	answers := make([]answer, len(x.servers))
	var wait sync.WaitGroup
	for n, to := range x.servers {
		wait.Go(func() {
			out, err := s.sendCommand(ctx, to.ID, *x.schedule.Command)
			var refused *httpapi.Error
			switch {
			case errors.As(err, &refused):
				answers[n] = answer{refused.Code, refused.Message}
			case err != nil:
				slog.Error("sending a scheduled command", "schedule", x.schedule.Name, "server", to.Name, "error", err)
				answers[n] = answer{"internal", "The command could not be sent"}
			case out != nil:
				answers[n].text = strings.TrimSpace(*out)
			}
		})
	}
	wait.Wait()

	outcome := "started"
	var reason *string
	lines := []string{}
	for _, failed := range []bool{true, false} { // first what went wrong
		for n, a := range answers {
			if (a.code != "") != failed || !failed && a.text == "" {
				continue
			}
			if failed && reason == nil {
				outcome, reason = "failed", &a.code
			}
			if x.schedule.Target.Type == "group" {
				a.text = x.servers[n].Name + ": " + a.text
			}
			lines = append(lines, a.text)
		}
	}
	var message *string
	if text := []rune(strings.ReplaceAll(strings.ToValidUTF8(strings.Join(lines, "\n"), ""), "\x00", "")); len(text) > 0 {
		message = new(string(text[:min(len(text), maxMessage)]))
	}
	// This is stored even if the control plane is stopping.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return s.write(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE schedule_runs SET outcome = $3, reason = $4, message = $5 WHERE schedule_id = $1 AND due_at = $2`,
			x.schedule.ID, *x.schedule.NextRunAt, outcome, reason, message); err != nil || reason == nil {
			return err
		}
		e := x.event.With("error_code", *reason)
		e.Outcome = audit.Failed
		return e.Write(ctx, tx)
	})
}
