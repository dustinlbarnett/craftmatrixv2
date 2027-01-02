package lifecycle

import (
	"context"
	"fmt"
	"slices"
	"time"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

type obj = map[string]any

// instanceRow is an instance with the related values that its view needs.
type instanceRow struct {
	ID, Name, Kind, Software string
	Version                  *string
	HostID, TemplateID       string
	VolumeID                 *string
	Source, State            string
	ObservedAt               *time.Time
	MemoryMB                 int
	CPULimit                 *float64
	Settings                 Settings
	Exposure                 string
	HostPort                 *int
	ProxyID                  *string
	Online, Most             *int
	UsedCPU                  *float64
	UsedMemory               *int
	UsedDisk                 *int64
	ActiveJob                *string
	CreatedAt                time.Time
}

const selectInstances = `SELECT i.id, i.name, i.kind, i.software, i.minecraft_version, i.host_id, i.template_id, i.volume_id, i.source, i.observed_state, i.observed_at,
	r.memory_mb, r.cpu_limit::float8, r.settings, i.exposure, CASE WHEN p.bind = 'public' THEN p.host_port END, b.proxy_id, i.players_online, i.players_max,
	m.cpu_avg::float8, m.memory_avg_mb, m.disk_used_mb, j.id, i.created_at
	FROM instances i
	JOIN settings_revisions r ON r.instance_id = i.id AND r.state = 'active'
	LEFT JOIN instance_ports p ON p.instance_id = i.id AND p.purpose = 'game' AND p.protocol = 'tcp'
	LEFT JOIN proxy_backends b ON b.server_id = i.id
	LEFT JOIN jobs j ON j.instance_id = i.id AND j.state IN ('queued', 'running', 'disconnected')
	LEFT JOIN LATERAL (SELECT cpu_avg, memory_avg_mb, disk_used_mb FROM metric_samples
		WHERE host_id = i.host_id AND instance_id = i.id AND minute > now() - interval '5 minutes' ORDER BY minute DESC LIMIT 1) m ON i.observed_state = 'running'`

func (r instanceRow) view() obj {
	v := obj{"id": r.ID, "name": r.Name, "kind": r.Kind, "software": r.Software, "minecraft_version": r.Version, "host_id": r.HostID, "template_id": r.TemplateID,
		"volume_id": r.VolumeID, "source": r.Source, "state": r.State, "observed_at": utc(r.ObservedAt), "memory_mb": r.MemoryMB, "cpu_limit": r.CPULimit,
		"settings": r.Settings, "exposure": r.Exposure, "host_port": r.HostPort, "proxy_id": r.ProxyID, "players": nil, "usage": nil,
		"active_job_id": r.ActiveJob, "created_at": r.CreatedAt.UTC()}
	if r.Online != nil && r.Most != nil {
		v["players"] = obj{"online": *r.Online, "max": *r.Most}
	}
	if r.UsedCPU != nil {
		v["usage"] = obj{"cpu_cores": r.UsedCPU, "memory_mb": r.UsedMemory, "disk_used_mb": r.UsedDisk}
	}
	return v
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	return new(t.UTC())
}

func (s *Service) instanceView(ctx context.Context, q db.Querier, id string) (obj, error) {
	r, err := one[instanceRow](ctx, q, "server or proxy", selectInstances+` WHERE i.id = $1`, id)
	if err != nil {
		return nil, err
	}
	return r.view(), nil
}

func (s *Service) listInstances(q *httpapi.Request) (any, error) {
	rows, err := collect[instanceRow](q.Context(), s.Pool, selectInstances+` WHERE i.removed_at IS NULL
		AND ($1::uuid IS NULL OR i.host_id = $1) AND ($2::text IS NULL OR i.kind = $2) AND ($3::uuid[] IS NULL OR i.id = ANY($3)) ORDER BY i.name`, q.Query("host_id"), q.Query("kind"), q.Servers())
	list := []obj{}
	for _, r := range rows {
		list = append(list, r.view())
	}
	return items(list, err)
}

// instance is what a request needs to know before it changes one.
type instance struct {
	ID, Name, Kind, Software string
	Version                  *string
	HostID                   string
	VolumeID                 *string
	Exposure, State          string
	Bind                     string
	HostPort                 *int
	ProxyID                  *string // the proxy in front of it
	PlayersOnline            int
	HostOnline               bool
	Removed, Busy            bool
}

// Busy covers a job that is active, and one that still waits in a batch that
// changes the setup. A job of a group that has not reached it is no obstacle.
const selectInstance = `SELECT i.id, i.name, i.kind, i.software, i.minecraft_version, i.host_id, i.volume_id, i.exposure, i.observed_state,
	coalesce(p.bind, 'none'), p.host_port, (SELECT proxy_id FROM proxy_backends WHERE server_id = i.id), coalesce(i.players_online, 0),
	h.status = 'online' AND h.removed_at IS NULL, i.removed_at IS NOT NULL,
	EXISTS (SELECT FROM jobs j LEFT JOIN job_batches b ON b.id = j.batch_id WHERE j.instance_id = i.id
		AND (j.state IN ('queued', 'running', 'disconnected') OR j.state = 'waiting' AND b.kind NOT IN ('group_restart', 'group_backup', 'group_start', 'group_stop')))
	FROM instances i JOIN hosts h ON h.id = i.host_id
	LEFT JOIN instance_ports p ON p.instance_id = i.id AND p.purpose = 'game' AND p.protocol = 'tcp'`

func getInstance(ctx context.Context, q db.Querier, id string) (instance, error) {
	i, err := one[instance](ctx, q, "server or proxy", selectInstance+` WHERE i.id = $1`, id)
	if err == nil && i.Removed {
		err = httpapi.Conflict("wrong_state", i.Name+" was removed")
	}
	return i, err
}

// lockInstances keeps other requests away from these instances until the end
// of the transaction. The values must be read after it.
func lockInstances(ctx context.Context, tx pgx.Tx, ids ...string) error {
	_, err := tx.Exec(ctx, `SELECT FROM instances WHERE id = ANY($1::uuid[]) ORDER BY id FOR NO KEY UPDATE`, ids)
	return err
}

func lockInstance(ctx context.Context, tx pgx.Tx, id string) (instance, error) {
	if err := lockInstances(ctx, tx, id); err != nil {
		return instance{}, err
	}
	return getInstance(ctx, tx, id)
}

// available refuses an instance that cannot take a job now.
func (i instance) available() error {
	if !i.HostOnline {
		return httpapi.Conflict("host_offline", "The host of "+i.Name+" is not reachable")
	}
	if i.Busy {
		return httpapi.Conflict("instance_busy", "Another job is not finished on "+i.Name)
	}
	return nil
}

func (i instance) stopped() bool { return i.State == "stopped" }

// The states in which each action makes sense. The engine starts a server that
// keeps crashing again, so a crashed one can be stopped too.
var fitting = map[string][]string{
	"start":   {"stopped", "crashed"},
	"stop":    {"running", "unhealthy", "starting", "crashed"},
	"restart": {"running", "unhealthy"},
	"command": {"running", "unhealthy"},
	"kill":    {"running", "unhealthy", "starting", "stopping", "crashed"},

	"backup":         {"running", "unhealthy", "stopped", "crashed"},
	"restore_backup": {"running", "unhealthy", "stopped", "crashed"},
	"restore_files":  {"running", "unhealthy", "stopped", "crashed"},
	"change_version": {"running", "unhealthy", "stopped", "crashed"},
	"replace_world":  {"running", "unhealthy", "stopped", "crashed"},
	"copy":           {"running", "unhealthy", "stopped", "crashed"},
	"move":           {"running", "unhealthy", "stopped", "crashed"},
	"bedrock":        {"running", "unhealthy", "stopped"},
}

func (i instance) fits(action string) error {
	if !slices.Contains(fitting[action], i.State) {
		switch action {
		case "command":
			action = "take a command"
		case "backup":
			action = "be backed up"
		case "restore_backup", "restore_files":
			action = "take a backup back"
		case "change_version":
			action = "change its version"
		case "copy":
			action = "be copied"
		case "replace_world":
			action = "get another world"
		}
		return httpapi.Conflict("wrong_state", fmt.Sprintf("%s cannot %s while it is %s", i.Name, action, i.State))
	}
	return nil
}

const defaultWarning = 30

func bindStop(q *httpapi.Request) (params, error) {
	in := struct {
		WarningSeconds int     `json:"warning_seconds"`
		Message        *string `json:"message"`
	}{WarningSeconds: defaultWarning}
	err := q.Bind(&in)
	return params{WarningSeconds: in.WarningSeconds, Message: in.Message}, err
}

func (s *Service) startInstance(q *httpapi.Request) (any, error) { return s.act(q, "start", params{}) }

func (s *Service) stopInstance(q *httpapi.Request) (any, error) { return s.stopLike(q, "stop") }

func (s *Service) restartInstance(q *httpapi.Request) (any, error) { return s.stopLike(q, "restart") }

func (s *Service) killInstance(q *httpapi.Request) (any, error) { return s.act(q, "kill", params{}) }

func (s *Service) stopLike(q *httpapi.Request, action string) (any, error) {
	in, err := bindStop(q)
	if err != nil {
		return nil, err
	}
	return s.act(q, action, in)
}

func (s *Service) act(q *httpapi.Request, action string, p params) (any, error) {
	return s.startJob(q, func(tx pgx.Tx, i instance) (jobs.NewJob, error) {
		return jobs.NewJob{Type: action, Params: p}, i.fits(action)
	})
}

// startJob starts one job on the instance of the request, and answers with it.
// prepare may refuse, or make changes in the same transaction.
func (s *Service) startJob(q *httpapi.Request, prepare func(tx pgx.Tx, i instance) (jobs.NewJob, error)) (any, error) {
	ctx := q.Context()
	var out jobs.View
	err := s.write(ctx, func(tx pgx.Tx) error {
		i, err := lockInstance(ctx, tx, q.ID())
		if err != nil {
			return err
		}
		if err := i.available(); err != nil {
			return err
		}
		n, err := prepare(tx, i)
		if err != nil {
			return err
		}
		out, err = s.startOn(q, tx, i, n)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.changed(q.ID())
	return out, nil
}

func (s *Service) startOn(q *httpapi.Request, tx pgx.Tx, i instance, n jobs.NewJob) (jobs.View, error) {
	ctx := q.Context()
	n.HostID, n.InstanceID = i.HostID, i.ID
	j, err := s.Runner.Start(ctx, tx, n, jobs.ByUser(q))
	if err != nil {
		return jobs.View{}, err
	}
	e := audit.By(q, audit.Accepted).On("instance", i.ID, i.Name)
	e.JobID = j.ID
	if err := e.Write(ctx, tx); err != nil {
		return jobs.View{}, err
	}
	return s.Runner.JobView(ctx, tx, j.ID)
}

func confirmName(q *httpapi.Request, want string) error {
	if name := q.Query("confirm_name"); name == nil || *name != want {
		return httpapi.Conflict("confirmation_mismatch", "The name does not match")
	}
	return nil
}

func (s *Service) removeInstance(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	var out Accepted
	err := s.write(ctx, func(tx pgx.Tx) error {
		// Lock the proxy as well, but it is only known after a first look.
		first, err := getInstance(ctx, tx, q.ID())
		if err != nil {
			return err
		}
		ids := []string{first.ID}
		if first.ProxyID != nil {
			ids = append(ids, *first.ProxyID)
		}
		if err := lockInstances(ctx, tx, ids...); err != nil {
			return err
		}
		i, err := getInstance(ctx, tx, q.ID())
		if err != nil {
			return err
		}
		if !same(i.ProxyID, first.ProxyID) {
			return httpapi.Conflict("instance_busy", "The proxy of "+i.Name+" has just changed. Try again")
		}
		if err := confirmName(q, i.Name); err != nil {
			return err
		}
		if err := i.available(); err != nil {
			return err
		}
		var servers int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM proxy_backends WHERE proxy_id = $1`, i.ID).Scan(&servers); err != nil {
			return err
		}
		if servers > 0 {
			return httpapi.Conflict("in_use", "Take the servers out from behind this proxy first")
		}
		remove := jobs.NewJob{Type: "remove", HostID: i.HostID, InstanceID: i.ID, Params: params{WarningSeconds: defaultWarning}}
		var proxy *instance
		if i.ProxyID != nil {
			if c := q.Query("confirm_restarts"); c == nil || *c != "true" {
				return httpapi.Conflict("confirmation_mismatch", "The proxy restarts too, so this needs a confirmation")
			}
			p, err := getInstance(ctx, tx, *i.ProxyID)
			if err != nil {
				return err
			}
			if err := p.available(); err != nil {
				return err
			}
			proxy = &p
		}
		if proxy == nil {
			job, err := s.startOn(q, tx, i, remove)
			if err != nil {
				return err
			}
			out.Job = job
		} else {
			b, err := s.Runner.StartBatch(ctx, tx, jobs.NewBatch{Kind: jobs.RemoveWithProxy, Label: i.Name, Jobs: []jobs.NewJob{
				{Type: "configure_proxy", HostID: proxy.HostID, InstanceID: proxy.ID, Params: params{Without: i.ID}}, remove,
			}}, jobs.ByUser(q))
			if err != nil {
				return err
			}
			if err := audit.By(q, audit.Accepted).On("instance", i.ID, i.Name).With("batch_id", b.ID).Write(ctx, tx); err != nil {
				return err
			}
			if err := s.fillBatch(ctx, tx, &out, b.ID, "remove"); err != nil {
				return err
			}
		}
		out.Instance, err = s.instanceView(ctx, tx, i.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.AfterCommit(out)
	return out, nil
}

func same(a, b *string) bool { return a == b || a != nil && b != nil && *a == *b }

// setInstanceExposure stores the new setup at once, so that nobody else gets
// the port. Done puts the old one back if the job fails.
func (s *Service) setInstanceExposure(q *httpapi.Request) (any, error) {
	var in struct {
		Exposure string `json:"exposure"`
		HostPort *int   `json:"host_port"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	return s.startJob(q, func(tx pgx.Tx, i instance) (n jobs.NewJob, err error) {
		if i.Kind != "server" {
			return n, httpapi.Conflict("wrong_state", "Only servers have this setting")
		}
		if i.Software == "bedrock" && in.Exposure != "direct" {
			return n, httpapi.Conflict("unsupported_software", "A Bedrock server cannot be behind a proxy, so players have to reach it directly")
		}
		next := access{ID: i.ID, Exposure: "proxy_only", Bind: "none"}
		if in.Exposure == "direct" {
			if i.ProxyID != nil {
				return n, httpapi.Conflict("already_behind_proxy", "Take the server out from behind its proxy first")
			}
			if in.HostPort == nil {
				return n, httpapi.Invalid("Direct access needs a port")
			}
			if err := s.lockHost(ctx, tx, i.HostID); err != nil {
				return n, err
			}
			free, err := publicPortFree(ctx, tx, i.HostID, *in.HostPort, i.ID)
			if err != nil {
				return n, err
			}
			if !free {
				return n, errPort(*in.HostPort)
			}
			next = access{ID: i.ID, Exposure: "direct", Bind: "public", HostPort: in.HostPort}
		} else if i.ProxyID != nil {
			return n, httpapi.Conflict("already_behind_proxy", "The server is already reachable only through its proxy")
		}
		previous := i.access()
		if err := next.store(ctx, tx); err != nil {
			return n, err
		}
		return jobs.NewJob{Type: "configure_instance", Params: params{WarningSeconds: defaultWarning, Previous: &previous}}, nil
	})
}

// access is how players or a proxy reach a server.
type access struct {
	ID       string `json:"id"`
	Exposure string `json:"exposure"`
	Bind     string `json:"bind"`
	HostPort *int   `json:"host_port"`
}

func (i instance) access() access {
	return access{ID: i.ID, Exposure: i.Exposure, Bind: i.Bind, HostPort: i.HostPort}
}

func (a access) store(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `UPDATE instances SET exposure = $2, updated_at = now() WHERE id = $1`, a.ID, a.Exposure); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE instance_ports SET bind = $2, host_port = $3 WHERE instance_id = $1 AND purpose = 'game'`, a.ID, a.Bind, a.HostPort)
	return portError(err, a.HostPort)
}
