package alerts

import (
	"context"
	"fmt"
	"strings"
	"time"

	"craftmatrix/internal/platform/db"

	"github.com/jackc/pgx/v5"
)

// Categories are what a person can choose to receive.
const (
	offline     = "offline"
	performance = "performance"
	failure     = "failure"
)

var categoryOf = map[string]string{
	"host_offline": offline, "server_down": offline,
	"host_cpu": performance, "host_memory": performance, "host_disk": performance, "server_cpu": performance, "server_lag": performance,
	"backup_failed": failure, "backup_copy_failed": failure, "schedule_failed": failure,
}

const (
	// hostGrace is longer than an update of the agent, and than most reboots.
	hostGrace = 2 * time.Minute
	// stateGrace is for states that a server can pass through by itself.
	stateGrace = time.Minute
	// startGrace is for a start that nobody asked for. After its own restart,
	// an agent also says "starting" until it has asked each server once.
	startGrace = 20 * time.Second
	// lowDisk is when a host stops writing logs, see logstore.
	lowDisk = 2 << 10
	// newer is how far back a failure still matters.
	newer = 30 * 24 * time.Hour
)

type subject struct{ kind, id string }

type state int

const (
	hold    state = iota // cannot tell right now, so everything stays as it is
	problem              // it is there
	gone                 // it is over
	ended                // it is over, but that is no news, such as after a stop
)

// finding is what one check says about one host, server or schedule.
type finding struct {
	subject
	state state
	cause string        // tells one failure from the next
	group string        // findings of the same kind and group share a message
	after time.Duration // how long the problem must last before it is an alert
	calm  time.Duration // how long it must be gone before that is said

	title, detail, link string
	better              string // title once it is over
}

// check returns a finding for everything that exists. What it leaves out was
// removed, or is of no interest any more.
type check func(ctx context.Context, q db.Querier, set settings) ([]finding, error)

var checks = []check{checkHosts, checkServers, checkHostUse, checkServerUse, checkServerLag, checkBackups, checkCopies, checkSchedules}

func checkHosts(ctx context.Context, q db.Querier, _ settings) ([]finding, error) {
	return many(ctx, q, `SELECT h.id::text, h.name, h.status, coalesce(h.last_seen_at < now() - $1::interval, false),
			(SELECT count(*) FROM instances i WHERE i.host_id = h.id AND i.removed_at IS NULL)
		FROM hosts h WHERE h.removed_at IS NULL AND h.status <> 'pending'`, func(row pgx.CollectableRow) (f finding, err error) {
		var name, status string
		var long bool
		var servers int
		err = row.Scan(&f.id, &name, &status, &long, &servers)
		f.kind, f.link, f.calm = "host_offline", "/hosts/"+f.id, 0
		switch {
		case status == "online":
			f.state = gone
		case long:
			f.state = problem
		}
		f.title, f.better = name+" is offline", name+" is online again"
		f.detail = "The control plane cannot reach this host."
		if servers > 0 {
			f.detail += " Its servers may still run, but nobody is watching them now."
		}
		return f, err
	}, hostGrace)
}

func checkServers(ctx context.Context, q db.Querier, _ settings) ([]finding, error) {
	return many(ctx, q, `SELECT i.id::text, i.name, h.id::text, h.name, h.status = 'online', i.observed_state, i.desired_state,
			EXISTS (SELECT FROM jobs j WHERE j.instance_id = i.id AND j.state IN ('queued', 'running', 'disconnected')),
			EXISTS (SELECT FROM jobs j WHERE j.instance_id = i.id AND j.finished_at > now() - interval '10 minutes')
		FROM instances i JOIN hosts h ON h.id = i.host_id WHERE i.removed_at IS NULL`, func(row pgx.CollectableRow) (f finding, err error) {
		var name, host, state, desired string
		var online, busy, recent bool
		err = row.Scan(&f.id, &name, &f.group, &host, &online, &state, &desired, &busy, &recent)
		f.kind, f.link, f.better, f.calm = "server_down", "/servers/"+f.id, name+" is running again", 2*time.Minute
		f.state = problem
		switch {
		case busy || !online:
			f.state = hold // a job reports by itself, and an offline host has its own alert
		case state == "running":
			f.state = gone
		case state == "crashed":
			f.title, f.detail = name+" has crashed", "The log shows why. A host starts a crashed server again by itself, but players cannot join until that works."
		case state == "unhealthy":
			f.title, f.detail, f.after = name+" does not respond", "It runs, but has stopped answering players.", stateGrace
		case state == "missing":
			f.title, f.detail, f.after = name+" is missing", "Its container was removed outside CraftMatrix.", stateGrace
		case state == "stopped" && desired == "running":
			f.title, f.detail, f.after = name+" has stopped", "Nobody stopped it from the console. Someone may have used the stop command in the game.", stateGrace
		case state == "stopped":
			f.state = ended // a person stopped it
		case state == "starting" && !recent:
			f.title, f.detail, f.after = name+" restarted by itself", "It crashed, or the host was restarted. The log shows more.", startGrace
		default:
			f.state = hold
		}
		f.detail += " It is on " + host + "."
		return f, err
	})
}

// level decides about a use in percent. It has to fall a bit below the limit
// before it is over, so that a value close to the limit is one alert.
func level(used float64, limit, slack int) state {
	switch {
	case used >= float64(limit):
		return problem
	case used < float64(limit-slack):
		return gone
	}
	return hold
}

// window selects the latest minutes of samples, if they are complete and new.
// The speed needs as many minutes with a value of its own.
// The first limit on m.minute says nothing new, but only a limit that does not
// depend on another table keeps PostgreSQL from reading the whole history.
const window = ` LEFT JOIN LATERAL (
		SELECT avg(cpu_avg)::float8 AS cpu, avg(memory_avg_mb)::float8 AS memory,
				CASE WHEN count(tps_avg) >= $1::int - 1 - $1::int / 10 THEN avg(tps_avg)::float8 END AS tps FROM metric_samples m,
			(SELECT max(minute) AS last FROM metric_samples WHERE host_id = h.id AND minute > now() - interval '5 minutes' AND minute <= now()) l
		WHERE m.host_id = h.id AND m.instance_id IS NOT DISTINCT FROM %s AND m.minute > now() - ($1::int + 5) * interval '1 minute'
			AND m.minute > l.last - $1::int * interval '1 minute' AND m.minute <= l.last
		HAVING count(*) >= $1::int - 1 - $1::int / 10) u ON true `

func checkHostUse(ctx context.Context, q db.Querier, set settings) ([]finding, error) {
	type host struct {
		id, name             string
		cpu, memory          *float64 // percent
		diskFree, diskTotal  *int64
		cpuCount, memTotalMB *int
	}
	hosts, err := many(ctx, q, `SELECT h.id::text, h.name, u.cpu, u.memory, h.disk_free_mb, h.disk_total_mb, h.cpu_count, h.memory_total_mb FROM hosts h`+
		fmt.Sprintf(window, "NULL::uuid")+`WHERE h.removed_at IS NULL AND h.status <> 'pending'`, func(row pgx.CollectableRow) (h host, err error) {
		return h, row.Scan(&h.id, &h.name, &h.cpu, &h.memory, &h.diskFree, &h.diskTotal, &h.cpuCount, &h.memTotalMB)
	}, set.Minutes)
	if err != nil {
		return nil, err
	}
	var out []finding
	for _, h := range hosts {
		add := func(kind, what string) *finding {
			out = append(out, finding{subject: subject{kind, h.id}, group: h.id, link: "/hosts/" + h.id + "/performance", better: what + " on " + h.name + " is back to normal"})
			return &out[len(out)-1]
		}
		f := add("host_cpu", "CPU use")
		if h.cpu != nil && h.cpuCount != nil && *h.cpuCount > 0 {
			use := *h.cpu / float64(*h.cpuCount) * 100
			f.state, f.title = level(use, set.CPU, 5), "High CPU use on "+h.name
			f.detail = fmt.Sprintf("%.0f%% on average for %d minutes. Its servers may lag.", use, set.Minutes)
		}
		f = add("host_memory", "Memory use")
		if h.memory != nil && h.memTotalMB != nil && *h.memTotalMB > 0 {
			use := *h.memory / float64(*h.memTotalMB) * 100
			f.state, f.title = level(use, set.Memory, 5), "High memory use on "+h.name
			f.detail = fmt.Sprintf("%.0f%% of %s on average for %d minutes. If it runs out, Linux ends a server.", use, size(int64(*h.memTotalMB)), set.Minutes)
		}
		f = add("host_disk", "Disk space")
		f.link = "/hosts/" + h.id
		if h.diskFree != nil && h.diskTotal != nil && *h.diskTotal > 0 {
			use := float64(*h.diskTotal-*h.diskFree) / float64(*h.diskTotal) * 100
			f.state, f.title = level(use, set.Disk, 2), "Little disk space on "+h.name
			if *h.diskFree < lowDisk {
				f.state = problem
			} else if f.state == gone && *h.diskFree < lowDisk+lowDisk/2 {
				f.state = hold
			}
			f.detail = fmt.Sprintf("Only %s of %s is free. Worlds, backups and logs need space.", size(*h.diskFree), size(*h.diskTotal))
		}
	}
	return out, nil
}

// checkServerUse only knows servers with a CPU limit. The others share the CPU
// of the host, which has its own alert. There is none for the memory of a
// server, because Java keeps what it once used, so it is always high.
func checkServerUse(ctx context.Context, q db.Querier, set settings) ([]finding, error) {
	return many(ctx, q, `SELECT i.id::text, i.name, h.id::text, r.cpu_limit::float8, CASE WHEN i.observed_state = 'stopped' THEN 0 ELSE u.cpu END, i.observed_state = 'stopped'
		FROM instances i JOIN hosts h ON h.id = i.host_id JOIN settings_revisions r ON r.instance_id = i.id AND r.state = 'active' AND r.cpu_limit IS NOT NULL`+
		fmt.Sprintf(window, "i.id")+`WHERE i.removed_at IS NULL`, func(row pgx.CollectableRow) (f finding, err error) {
		var name string
		var limit float64
		var used *float64
		var stopped bool
		err = row.Scan(&f.id, &name, &f.group, &limit, &used, &stopped)
		f.kind, f.link = "server_cpu", "/servers/"+f.id+"/performance"
		f.title, f.better = "High CPU use of "+name, "CPU use of "+name+" is back to normal"
		if stopped {
			f.state = ended
		} else if used != nil {
			use := *used / limit * 100
			f.state = level(use, set.CPU, 5)
			f.detail = fmt.Sprintf("%.0f%% of its limit on average for %d minutes. Players may notice lag.", use, set.Minutes)
		}
		return f, err
	}, set.Minutes)
}

// normalSpeed is how many ticks per second above the limit a server has to run
// before its lag is over.
const normalSpeed = 1

// checkServerLag only knows Java servers, because nothing measures the speed of
// the others. A server that nobody plays on pauses, so it has no speed then.
func checkServerLag(ctx context.Context, q db.Querier, set settings) ([]finding, error) {
	return many(ctx, q, `SELECT i.id::text, i.name, h.id::text, i.observed_state, i.players_online = 0, u.tps
		FROM instances i JOIN hosts h ON h.id = i.host_id`+
		fmt.Sprintf(window, "i.id")+`WHERE i.removed_at IS NULL AND i.kind = 'server' AND i.software <> 'bedrock'`, func(row pgx.CollectableRow) (f finding, err error) {
		var name, state string
		var empty *bool
		var tps *float64
		err = row.Scan(&f.id, &name, &f.group, &state, &empty, &tps)
		f.kind, f.link = "server_lag", "/servers/"+f.id+"/performance"
		f.title, f.better = name+" is lagging", "The speed of "+name+" is back to normal"
		switch {
		case state == "stopped":
			f.state = ended
		case state != "running":
			f.state = hold // it has an alert of its own, or is about to run again
		case tps == nil && empty != nil && *empty:
			f.state = ended // it pauses, so nobody notices lag
		case tps == nil:
			f.state = hold
		case *tps < float64(set.MinTPS):
			f.state = problem
			f.detail = fmt.Sprintf("It ran at %.1f ticks per second on average for %d minutes. Full speed is 20, so players notice this.", *tps, set.Minutes)
		case *tps >= float64(set.MinTPS+normalSpeed):
			f.state = gone
		}
		return f, err
	}, set.Minutes)
}

// failed fills in a finding about work that ends well or not.
func (f *finding) failed(bad bool, cause, why string) {
	f.cause, f.state = cause, gone
	if bad {
		f.state = problem
	}
	f.detail = strings.TrimSpace(why)
	if f.detail == "" {
		f.detail = "Open it to see the reason."
	}
}

func checkBackups(ctx context.Context, q db.Querier, _ settings) ([]finding, error) {
	return many(ctx, q, `SELECT i.id::text, i.name, i.host_id::text, j.id::text, j.state = 'failed', coalesce(j.error_message, '')
		FROM instances i JOIN LATERAL (SELECT * FROM jobs WHERE instance_id = i.id AND type = 'backup' AND state IN ('succeeded', 'failed') ORDER BY created_at DESC LIMIT 1) j ON true
		WHERE i.removed_at IS NULL AND j.finished_at > now() - $1::interval`, func(row pgx.CollectableRow) (f finding, err error) {
		var name, job, why string
		var bad bool
		err = row.Scan(&f.id, &name, &f.group, &job, &bad, &why)
		f.failed(bad, job, why)
		f.kind, f.link, f.title, f.better = "backup_failed", "/activity/jobs/"+job, "The backup of "+name+" failed", name+" is backed up again"
		return f, err
	}, newer)
}

func checkCopies(ctx context.Context, q db.Querier, _ settings) ([]finding, error) {
	return many(ctx, q, `SELECT i.id::text, i.name, b.storage, b.id::text, b.copy_state = 'failed', coalesce(b.copy_error, '')
		FROM instances i JOIN LATERAL (SELECT b.*, s.name AS storage FROM backups b JOIN backup_storage s ON s.id = b.storage_id
			WHERE b.instance_id = i.id AND b.copy_state IN ('ready', 'failed') ORDER BY b.created_at DESC LIMIT 1) b ON true
		WHERE i.removed_at IS NULL AND b.created_at > now() - $1::interval`, func(row pgx.CollectableRow) (f finding, err error) {
		var name, storage, backup, why string
		var bad bool
		err = row.Scan(&f.id, &name, &storage, &backup, &bad, &why)
		f.failed(bad, backup, why)
		f.kind, f.group, f.link = "backup_copy_failed", storage, "/servers/"+f.id+"/backups"
		f.title, f.better = "The backup of "+name+" is not in "+storage, "Backups of "+name+" reach "+storage+" again"
		return f, err
	}, newer)
}

// checkSchedules reports what failed, and anything that did not even start. A backup that failed is reported for its server.
func checkSchedules(ctx context.Context, q db.Querier, _ settings) ([]finding, error) {
	return many(ctx, q, `SELECT s.id::text, s.name, s.action, r.due_at, r.outcome, coalesce(r.reason, ''), coalesce(j.id, f.id)::text, r.batch_id::text, coalesce(j.state, b.state, ''),
			coalesce(j.error_message, f.error_message, r.message, ''), coalesce(n.name, '')
		FROM schedules s JOIN LATERAL (SELECT * FROM schedule_runs WHERE schedule_id = s.id ORDER BY due_at DESC LIMIT 1) r ON true
		LEFT JOIN jobs j ON j.id = r.job_id LEFT JOIN job_batches b ON b.id = r.batch_id
		LEFT JOIN LATERAL (SELECT * FROM jobs WHERE batch_id = b.id AND state = 'failed' ORDER BY batch_position LIMIT 1) f ON true
		LEFT JOIN instances n ON n.id = coalesce(j.instance_id, f.instance_id)
		WHERE s.enabled AND r.due_at > now() - $1::interval`, func(row pgx.CollectableRow) (f finding, err error) {
		var name, action, outcome, skipped, state, why, server string
		var job, batch *string
		var due time.Time
		err = row.Scan(&f.id, &name, &action, &due, &outcome, &skipped, &job, &batch, &state, &why, &server)
		f.kind, f.link = "schedule_failed", "/groups"
		f.title, f.better = "The scheduled "+action+" "+name+" failed", "The scheduled "+action+" "+name+" works again"
		if server != "" && why != "" {
			why = server + ": " + why
		}
		cause := due.UTC().Format(time.RFC3339)
		switch {
		case outcome == "skipped" && skipped == "wrong_state":
			f.state = ended // nothing to do, such as a restart of a stopped server
		case outcome == "skipped":
			f.failed(true, cause, notStarted(skipped))
			f.title = "The scheduled " + action + " " + name + " did not run"
		case outcome == "failed":
			f.failed(true, cause, why)
		case action == "backup" || action == "command" || state == "succeeded":
			f.failed(false, cause, "")
		case state == "failed":
			f.failed(true, cause, why)
			if batch != nil {
				f.link = "/activity/batches/" + *batch
			} else if job != nil {
				f.link = "/activity/jobs/" + *job
			}
		case state == "canceled":
			f.state = ended
		}
		return f, err
	}, newer)
}

func notStarted(reason string) string {
	switch reason {
	case "missed":
		return "The control plane was not running at that time."
	case "host_offline":
		return "The host was offline."
	case "instance_busy":
		return "Another job was still running on the server."
	}
	return "The reason was: " + strings.ReplaceAll(reason, "_", " ") + "."
}

func size(mb int64) string {
	if mb < 1000 {
		return fmt.Sprintf("%d MB", mb)
	}
	if mb < 10<<10 {
		return fmt.Sprintf("%.1f GB", float64(mb)/1024)
	}
	return fmt.Sprintf("%.0f GB", float64(mb)/1024)
}
