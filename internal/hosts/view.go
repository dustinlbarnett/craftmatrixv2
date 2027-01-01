package hosts

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"slices"
	"time"

	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
	"golang.org/x/mod/semver"
)

// row is a host with the related values that its view needs.
type row struct {
	ID, Name, Address                    string
	Port                                 int
	Mode                                 string
	Private                              *netip.Addr
	Firewalled                           bool
	PublicKey, Endpoint, NetworkRevision *string
	PortMin, PortMax                     int
	Status                               string
	AgentVersion                         *string
	AgentArch                            *string
	AgentUpdate                          *agentUpdate
	Checks                               json.RawMessage
	Engine, EngineVersion                *string
	Rootless                             *bool
	CPU, MemoryTotal, MemoryFree         *int
	DiskTotal, DiskFree                  *int64
	UsedPorts                            []int
	LastSeen                             *time.Time
	TokenExpires, TokenTried             *time.Time
	TokenError                           *string
	Allocated                            int
	UsedCPU                              *float32
	UsedMemory                           *int
	UsedDisk                             *int64
}

// ReservedMemoryMB is what servers cannot get on a host. Linux, the container
// engine and the agent need it, and the control plane if it runs there too.
const ReservedMemoryMB = 400

const selectHosts = `SELECT h.id, h.name, h.agent_address, h.agent_port, h.network_mode, h.private_address, h.behind_firewall,
	h.wireguard_public_key, h.wireguard_endpoint, h.network_revision, h.backend_port_min, h.backend_port_max,
	h.status, h.agent_version, h.agent_arch, h.agent_update, h.checks, h.engine, h.engine_version, h.rootless,
	h.cpu_count, h.memory_total_mb, h.memory_free_mb, h.disk_total_mb, h.disk_free_mb, h.used_ports, h.last_seen_at,
	t.expires_at, t.last_tried_at, t.last_error,
	(SELECT coalesce(sum(r.memory_mb), 0)::integer FROM instances i CROSS JOIN LATERAL (
		SELECT memory_mb FROM settings_revisions WHERE instance_id = i.id ORDER BY state = 'active' DESC, number DESC LIMIT 1) r
		WHERE i.host_id = h.id AND i.removed_at IS NULL),
	m.cpu_avg, m.memory_avg_mb, m.disk_used_mb
	FROM hosts h
	LEFT JOIN host_enrollment_tokens t ON t.host_id = h.id AND t.used_at IS NULL
	LEFT JOIN LATERAL (SELECT cpu_avg, memory_avg_mb, disk_used_mb FROM metric_samples
		WHERE host_id = h.id AND instance_id IS NULL AND minute > now() - interval '5 minutes' ORDER BY minute DESC LIMIT 1) m ON h.status = 'online'
	WHERE h.removed_at IS NULL`

type obj = map[string]any

func queryRows(ctx context.Context, q db.Querier, sql string, args ...any) ([]row, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[row])
}

// endpoint is where other hosts connect to, or nil if they cannot.
func (r *row) endpoint() *string {
	if r.Endpoint != nil || r.Firewalled {
		return r.Endpoint
	}
	e := net.JoinHostPort(r.Address, "51820")
	return &e
}

// view builds the Host schema.
func (s *Service) viewOf(r *row, networks map[string]networkConfig) obj {
	v := obj{"id": r.ID, "name": r.Name, "agent_address": r.Address, "agent_port": r.Port, "private_address": r.Private,
		"backend_port_min": r.PortMin, "backend_port_max": r.PortMax, "status": r.Status, "last_seen_at": utc(r.LastSeen),
		"agent_version": r.AgentVersion, "agent_outdated": Outdated(r.AgentVersion, s.Version), "checks": r.Checks,
		"agent_updatable": r.AgentArch != nil, "agent_update": nil,
		"enrollment": r.enrollment(time.Now()), "engine": nil, "capacity": nil, "usage": nil}
	network := obj{"mode": r.Mode, "public_key": r.PublicKey, "endpoint": nil, "behind_firewall": r.Firewalled, "up_to_date": true}
	if r.Mode == "wireguard" {
		network["endpoint"] = r.endpoint()
		n, enrolled := networks[r.ID]
		network["up_to_date"] = enrolled && r.NetworkRevision != nil && *r.NetworkRevision == n.Revision
	}
	v["network"] = network
	if r.Engine != nil {
		v["engine"] = obj{"name": r.Engine, "version": r.EngineVersion, "rootless": r.Rootless}
	}
	if u := r.AgentUpdate; u != nil {
		v["agent_update"] = obj{"state": u.State, "version": u.Version, "message": u.Message, "started_at": u.StartedAt.UTC()}
	}
	if r.CPU != nil {
		v["capacity"] = obj{"cpu_count": r.CPU, "memory_total_mb": r.MemoryTotal, "memory_free_mb": r.MemoryFree, "memory_allocated_mb": r.Allocated, "memory_reserved_mb": ReservedMemoryMB,
			"disk_total_mb": r.DiskTotal, "disk_free_mb": r.DiskFree, "used_ports": r.UsedPorts}
	}
	if r.UsedCPU != nil {
		v["usage"] = obj{"cpu_cores": r.UsedCPU, "memory_mb": r.UsedMemory, "disk_used_mb": r.UsedDisk}
	}
	return v
}

// enrollment is null once a host is enrolled, unless it is offline and has a
// new token, which means that somebody is enrolling a rebuilt machine.
func (r *row) enrollment(now time.Time) any {
	if r.TokenExpires == nil || r.Status == "online" {
		return nil
	}
	state := "waiting_for_agent"
	switch {
	case r.TokenExpires.Before(now) && r.Status != "pending":
		return nil
	case r.TokenExpires.Before(now):
		state = "token_expired"
	case r.TokenError != nil:
		state = "failed"
	}
	return obj{"state": state, "message": r.TokenError, "token_expires_at": utc(r.TokenExpires), "last_tried_at": utc(r.TokenTried)}
}

func utc(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC()
}

// Outdated is false when either version is not a release number.
func Outdated(agent *string, own string) bool {
	return agent != nil && semver.IsValid("v"+*agent) && semver.IsValid("v"+own) && semver.Compare("v"+*agent, "v"+own) < 0
}

func (s *Service) view(ctx context.Context, q db.Querier, id string) (obj, error) {
	rows, err := queryRows(ctx, q, selectHosts+` AND h.id = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, httpapi.NotFound("host")
	}
	networks, err := s.networks(ctx, q)
	if err != nil {
		return nil, err
	}
	return s.viewOf(&rows[0], networks), nil
}

func (s *Service) listHosts(q *httpapi.Request) (any, error) {
	rows, err := queryRows(q.Context(), s.Pool, selectHosts+` AND ($1::uuid[] IS NULL OR h.id IN (SELECT host_id FROM instances WHERE id = ANY($1))) ORDER BY lower(h.name)`, q.Servers())
	if err != nil {
		return nil, err
	}
	networks, err := s.networks(q.Context(), s.Pool)
	if err != nil {
		return nil, err
	}
	items := []obj{}
	for i := range rows {
		items = append(items, s.viewOf(&rows[i], networks))
	}
	return httpapi.List[obj]{Items: items}, nil
}

func (s *Service) getHost(q *httpapi.Request) (any, error) {
	return s.view(q.Context(), s.Pool, q.ID())
}

// Scopes returns how to find the servers of a host. One is enough to see it,
// because its address is where players connect.
func (s *Service) Scopes() map[string]httpapi.Scope {
	return map[string]httpapi.Scope{"host": func(ctx context.Context, id string, servers []string) (ok bool, err error) {
		err = s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM instances WHERE host_id = $1 AND id = ANY($2::uuid[]))`, id, servers).Scan(&ok)
		return ok, err
	}}
}

// hostEvent is a host in the event stream, with the servers on it.
type hostEvent struct {
	obj
	servers []string
}

func (e hostEvent) MarshalJSON() ([]byte, error) { return json.Marshal(e.obj) }

func (e hostEvent) ForServers(may func(string) bool) any {
	if !slices.ContainsFunc(e.servers, may) {
		return nil
	}
	return e
}
