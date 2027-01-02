package lifecycle

import (
	"context"
	"fmt"
	"strconv"

	"craftmatrix/internal/hosts"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// logReserveMB is kept free for the logs of each instance.
const logReserveMB = 500

// lockHost lets one request at a time pick ports and memory on a host. It
// also keeps the host from being removed meanwhile.
func (s *Service) lockHost(ctx context.Context, tx pgx.Tx, id string) error {
	var x int
	err := tx.QueryRow(ctx, `SELECT 1 FROM hosts WHERE id = $1 AND removed_at IS NULL FOR KEY SHARE`, id).Scan(&x)
	if db.NotFound(err) {
		return httpapi.NotFound("host")
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('craftmatrix placement ' || $1::text, 0))`, id)
	return err
}

type hostRoom struct {
	ID       string
	Online   bool
	MemoryMB int // left after the limits of all instances and what is reserved
	DiskMB   int64
}

// Memory counts the limits of all instances, also of stopped ones and of those
// that are on their way here, and the larger one if a change is waiting. except is left out.
var selectRoom = `SELECT h.id, h.status = 'online' AND h.memory_total_mb IS NOT NULL, coalesce(h.memory_total_mb, 0) - ` + strconv.Itoa(hosts.ReservedMemoryMB) + ` - coalesce((SELECT sum(m.mb) FROM instances i
		CROSS JOIN LATERAL (SELECT max(memory_mb) AS mb FROM settings_revisions WHERE instance_id = i.id AND state IN ('active', 'pending')) m
		WHERE (i.host_id = h.id OR i.id IN (SELECT (previous ->> 'id')::uuid FROM job_batches WHERE kind = 'move_server' AND state = 'running' AND previous ->> 'host_id' = h.id::text)) AND i.removed_at IS NULL AND i.id IS DISTINCT FROM $1::uuid), 0)::integer, coalesce(h.disk_free_mb, 0)
	FROM hosts h WHERE h.removed_at IS NULL`

// need is what an instance takes. The port and disk may be nil.
type need struct {
	MemoryMB int    `json:"memory_mb"`
	HostPort *int   `json:"host_port"`
	DiskMB   *int64 `json:"disk_mb"`
}

func (s *Service) problems(ctx context.Context, q db.Querier, h hostRoom, n need) ([]string, error) {
	if !h.Online {
		return []string{"host_offline"}, nil
	}
	out := []string{}
	if h.MemoryMB < n.MemoryMB {
		out = append(out, "not_enough_memory")
	}
	disk := int64(logReserveMB)
	if n.DiskMB != nil {
		disk += *n.DiskMB
	}
	if h.DiskMB < disk {
		out = append(out, "not_enough_disk")
	}
	if n.HostPort != nil {
		free, err := publicPortFree(ctx, q, h.ID, *n.HostPort, "")
		if err != nil {
			return nil, err
		}
		if !free {
			out = append(out, "port_used")
		}
	}
	return out, nil
}

func (s *Service) checkPlacement(q *httpapi.Request) (any, error) {
	var in need
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	rooms, err := collect[hostRoom](ctx, s.Pool, selectRoom+` ORDER BY lower(h.name)`, nil)
	list := []obj{}
	for _, h := range rooms {
		p, err := s.problems(ctx, s.Pool, h, in)
		if err != nil {
			return nil, err
		}
		list = append(list, obj{"host_id": h.ID, "fits": len(p) == 0, "problems": p})
	}
	return items(list, err)
}

// requireRoom refuses a host that cannot fit an instance. The caller holds
// lockHost.
func (s *Service) requireRoom(ctx context.Context, tx pgx.Tx, hostID string, n need) error {
	h, err := one[hostRoom](ctx, tx, "host", selectRoom+` AND h.id = $2`, nil, hostID)
	if err != nil {
		return err
	}
	p, err := s.problems(ctx, tx, h, n)
	if err != nil || len(p) == 0 {
		return err
	}
	switch p[0] {
	case "host_offline":
		return errOffline
	case "port_used":
		return errPort(*n.HostPort)
	case "not_enough_memory":
		return httpapi.Conflict("insufficient_capacity", fmt.Sprintf("The host has only %d MB of memory left for servers", max(h.MemoryMB, 0)))
	}
	return httpapi.Conflict("insufficient_capacity", "The host does not have enough free disk space")
}

func errPort(port int) error {
	return httpapi.Conflict("port_unavailable", fmt.Sprintf("Port %d is already used on this host", port))
}

func portError(err error, port *int) error {
	if db.IsUnique(err, "instance_ports_host_id_host_port_protocol_key") && port != nil {
		return errPort(*port)
	}
	return err
}

// takenPorts lists ports on a host that belong to an instance other than
// except: those in use, those that a running change may have to give back, and
// those of servers that are on their way to this host.
const takenPorts = `SELECT host_port FROM instance_ports WHERE host_id = $1 AND host_port IS NOT NULL AND instance_id IS DISTINCT FROM $2::uuid
	UNION ALL SELECT (j.params #>> '{previous,host_port}')::integer FROM jobs j
		WHERE j.host_id = $1 AND j.type = 'configure_instance' AND j.finished_at IS NULL AND j.instance_id IS DISTINCT FROM $2::uuid
	UNION ALL SELECT (x ->> 'host_port')::integer FROM job_batches b CROSS JOIN LATERAL jsonb_array_elements(b.previous -> 'servers') x
		JOIN instances i ON i.id = (x ->> 'id')::uuid
		WHERE b.kind = 'proxy_assignment' AND b.state = 'running' AND i.host_id = $1 AND i.id IS DISTINCT FROM $2::uuid
	UNION ALL SELECT (b.previous #>> '{bedrock,port}')::integer FROM job_batches b JOIN instances i ON i.id = (b.previous ->> 'id')::uuid
		WHERE b.kind = 'bedrock_players' AND b.state = 'running' AND i.host_id = $1 AND i.id IS DISTINCT FROM $2::uuid
	UNION ALL SELECT (b.previous ->> 'host_port')::integer FROM job_batches b
		WHERE b.kind = 'move_server' AND b.state = 'running' AND b.previous ->> 'host_id' = $1::text AND b.previous ->> 'id' IS DISTINCT FROM $2::text AND b.previous ->> 'host_port' IS NOT NULL`

func nullID(id string) *string {
	if id == "" {
		return nil
	}
	return &id
}

// publicPortFree reports whether players could reach an instance on a port.
// The backend range is out, because the host's firewall closes it to them.
func publicPortFree(ctx context.Context, q db.Querier, hostID string, port int, instanceID string) (free bool, err error) {
	err = q.QueryRow(ctx, `SELECT NOT EXISTS (SELECT FROM (`+takenPorts+`) t WHERE host_port = $3)
		AND NOT EXISTS (SELECT FROM hosts WHERE id = $1 AND ($3 BETWEEN backend_port_min AND backend_port_max
			OR $3 = ANY(used_ports) AND NOT EXISTS (SELECT FROM instance_ports WHERE instance_id = $2 AND host_port = $3)))`,
		hostID, nullID(instanceID), port).Scan(&free)
	return free, err
}

// backendPort picks a port of the backend range, for a server whose proxy is
// on another host. It returns nil if none is left.
func backendPort(ctx context.Context, q db.Querier, hostID, instanceID string) (*int, error) {
	list, err := column[int](ctx, q, `SELECT p FROM hosts h, generate_series(h.backend_port_min, h.backend_port_max) p
		WHERE h.id = $1 AND NOT p = ANY(h.used_ports) AND NOT EXISTS (SELECT FROM (`+takenPorts+`) t WHERE host_port = p) ORDER BY p LIMIT 1`,
		hostID, nullID(instanceID))
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}
