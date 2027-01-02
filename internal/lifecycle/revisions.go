package lifecycle

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"time"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// revision is the SettingsRevision schema.
type revision struct {
	Number    int            `json:"number"`
	State     string         `json:"state"`
	Config    InstanceConfig `json:"config"`
	Error     *string        `json:"error"`
	ChangedBy string         `json:"changed_by"`
	CreatedAt time.Time      `json:"created_at"`
}

// revisions returns all of them, newest first.
func revisions(ctx context.Context, q db.Querier, id string) ([]revision, error) {
	rows, err := q.Query(ctx, `SELECT r.number, r.state, r.memory_mb, r.cpu_limit::float8, r.stop_timeout_seconds, r.settings, r.error_message, coalesce(u.username, 'deleted user'), r.created_at
		FROM settings_revisions r LEFT JOIN users u ON u.id = r.changed_by WHERE r.instance_id = $1 ORDER BY r.number DESC`, id)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (r revision, err error) {
		c := &r.Config
		err = row.Scan(&r.Number, &r.State, &c.MemoryMB, &c.CPULimit, &c.StopTimeout, &c.Settings, &r.Error, &r.ChangedBy, &r.CreatedAt)
		r.CreatedAt = r.CreatedAt.UTC()
		return r, err
	})
	if err == nil && len(list) == 0 {
		err = httpapi.NotFound("server or proxy")
	}
	return list, err
}

func (s *Service) listSettingsRevisions(q *httpapi.Request) (any, error) {
	return items(revisions(q.Context(), s.Pool, q.ID()))
}

func (s *Service) getInstanceSettings(q *httpapi.Request) (any, error) {
	list, err := revisions(q.Context(), s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	out := obj{"latest": list[0].Number, "active": active(list), "waiting": nil}
	if newest := list[0]; newest.State == "pending" || newest.State == "failed" {
		out["waiting"] = newest
	}
	return out, nil
}

func active(list []revision) revision {
	for _, r := range list {
		if r.State == "active" {
			return r
		}
	}
	return revision{} // revision 1 is active from the start, so there always is one
}

func (s *Service) saveInstanceSettings(q *httpapi.Request) (any, error) {
	in := struct {
		BasedOn        int            `json:"based_on"`
		Config         InstanceConfig `json:"config"`
		Restart        bool           `json:"restart"`
		WarningSeconds int            `json:"warning_seconds"`
	}{WarningSeconds: defaultWarning}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	return s.saveSettings(q, in.Restart, in.WarningSeconds, func(list []revision) (InstanceConfig, error) {
		if in.BasedOn != list[0].Number {
			return in.Config, httpapi.Conflict("stale_revision", "Somebody else has changed the settings. Look at theirs first")
		}
		// What a server takes from its host is up to an admin of everything.
		sameLimits := func(c InstanceConfig) bool {
			return in.Config.MemoryMB == c.MemoryMB && reflect.DeepEqual(in.Config.CPULimit, c.CPULimit)
		}
		if !httpapi.Allows(q.User.Role, "admin") && !sameLimits(list[0].Config) && !sameLimits(active(list).Config) {
			return in.Config, httpapi.Fail(403, "forbidden", "Only an admin of all servers can change the memory and the CPU limit")
		}
		return in.Config, nil
	})
}

type savedSettings struct {
	Revision revision   `json:"revision"`
	Job      *jobs.View `json:"job"`
}

// saveSettings stores what build makes of the revisions so far, newest first.
func (s *Service) saveSettings(q *httpapi.Request, restart bool, warning int, build func(list []revision) (InstanceConfig, error)) (savedSettings, error) {
	ctx := q.Context()
	var out savedSettings
	err := s.write(ctx, func(tx pgx.Tx) error {
		out.Job = nil
		i, err := lockInstance(ctx, tx, q.ID())
		if err != nil {
			return err
		}
		if restart {
			if err := i.available(); err != nil {
				return err
			}
		}
		list, err := revisions(ctx, tx, i.ID)
		if err != nil {
			return err
		}
		config, err := build(list)
		if err != nil {
			return err
		}
		now := active(list).Config
		if err := checkSettings(i.Kind, i.Software, config.Settings, &now.Settings); err != nil {
			return err
		}
		if config.Settings.lanVisible() && !now.Settings.lanVisible() {
			if err := s.requireAgent(ctx, tx, i.HostID, "show servers in the local network"); err != nil {
				return err
			}
		}
		if config.MemoryMB < geyserMemoryMB && config.MemoryMB < now.MemoryMB {
			if b, err := bedrockOf(ctx, tx, i.ID); err != nil {
				return err
			} else if b != nil {
				return locked("memory_mb", fmt.Sprintf("cannot be below %d MB while Bedrock players can join", geyserMemoryMB))
			}
		}
		if config.MemoryMB > now.MemoryMB {
			if err := s.lockHost(ctx, tx, i.HostID); err != nil {
				return err
			}
			h, err := one[hostRoom](ctx, tx, "host", selectRoom+` AND h.id = $2`, i.ID, i.HostID)
			if err != nil {
				return err
			}
			if h.MemoryMB < config.MemoryMB {
				return httpapi.Conflict("insufficient_capacity", "The host does not have that much memory left")
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE settings_revisions SET state = 'replaced' WHERE instance_id = $1 AND state = 'pending'`, i.ID); err != nil {
			return err
		}
		number := list[0].Number + 1
		if _, err := tx.Exec(ctx, `INSERT INTO settings_revisions (instance_id, number, memory_mb, cpu_limit, stop_timeout_seconds, settings, changed_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, i.ID, number, config.MemoryMB, config.CPULimit, config.StopTimeout, config.Settings, q.User.ID); err != nil {
			return err
		}
		if list, err = revisions(ctx, tx, i.ID); err != nil {
			return err
		}
		out.Revision = list[0]
		if !restart {
			return audit.By(q, audit.Succeeded).On("instance", i.ID, i.Name).With("revision", number).Write(ctx, tx)
		}
		job, err := s.startOn(q, tx, i, jobs.NewJob{Type: "configure_instance", Params: params{WarningSeconds: warning, UseWaiting: true, Start: true}})
		out.Job = &job
		return err
	})
	if err == nil {
		s.changed(q.ID())
	}
	return out, err
}

// Properties are the entries of server.properties in the settings of a server.
type Properties struct {
	Active map[string]string
	// Waiting is what a newer revision has. State is pending, failed, or empty
	// if there is none.
	Waiting map[string]string
	State   string
	Error   *string
}

// Properties returns the entries in use, and those of a waiting or failed change.
func (s *Service) Properties(ctx context.Context, instanceID string) (Properties, error) {
	list, err := revisions(ctx, s.Pool, instanceID)
	if err != nil {
		return Properties{}, err
	}
	out := Properties{Active: active(list).Config.Settings.Properties}
	if newest := list[0]; newest.State == "pending" || newest.State == "failed" {
		out.Waiting, out.State, out.Error = newest.Config.Settings.Properties, newest.State, newest.Error
	}
	return out, nil
}

// SetProperties saves new values for some entries as a change of the settings,
// for the instance of the request. Settings that wait already are kept. With
// restart, it returns the job that applies them.
func (s *Service) SetProperties(q *httpapi.Request, set map[string]string, restart bool) (*jobs.View, error) {
	out, err := s.saveSettings(q, restart, defaultWarning, func(list []revision) (InstanceConfig, error) {
		config := active(list).Config
		if list[0].State == "pending" {
			config = list[0].Config
		}
		merged := map[string]string{}
		maps.Copy(merged, config.Settings.Properties)
		maps.Copy(merged, set)
		config.Settings.Properties = merged
		return config, nil
	})
	return out.Job, err
}

// discardInstanceSettings drops the waiting revision, or hides a failed one.
func (s *Service) discardInstanceSettings(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	return nil, s.write(ctx, func(tx pgx.Tx) error {
		i, err := lockInstance(ctx, tx, q.ID())
		if err != nil {
			return err
		}
		var applying bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM jobs j JOIN settings_revisions r ON r.instance_id = j.instance_id AND r.state = 'pending'
			WHERE j.instance_id = $1 AND j.finished_at IS NULL AND (j.params ->> 'revision')::integer = r.number)`, i.ID).Scan(&applying); err != nil {
			return err
		}
		if applying {
			return httpapi.Conflict("instance_busy", "These settings are being applied right now")
		}
		tag, err := tx.Exec(ctx, `UPDATE settings_revisions SET state = 'replaced', error_message = NULL WHERE instance_id = $1 AND state IN ('pending', 'failed')
			AND number = (SELECT max(number) FROM settings_revisions WHERE instance_id = $1)`, i.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return httpapi.Conflict("wrong_state", "No settings are waiting")
		}
		return audit.By(q, audit.Succeeded).On("instance", i.ID, i.Name).Write(ctx, tx)
	})
}
