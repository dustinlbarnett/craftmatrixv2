package hosts

import (
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/pkg/enroll"

	"github.com/jackc/pgx/v5"
)

const (
	statusTimeout = 10 * time.Second
	renewRetry    = 10 * time.Minute
	reconnectTime = 30 * time.Second
)

// poll makes sure that a host is asked by one goroutine at a time.
type poll struct{ again bool }

// Kick reads a host's status soon, instead of at the next round.
func (s *Service) Kick(hostID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return
	}
	if p := s.polls[hostID]; p != nil {
		p.again = true
		return
	}
	p := &poll{}
	s.polls[hostID] = p
	s.wg.Go(func() {
		for {
			if err := s.pollNow(s.ctx, hostID, nil); err != nil && s.ctx.Err() == nil && !errors.Is(err, agentapi.ErrNotSent) {
				slog.Warn("reading a host's status", "host", hostID, "error", err)
			}
			s.mu.Lock()
			if !p.again || s.ctx.Err() != nil {
				delete(s.polls, hostID)
				s.mu.Unlock()
				return
			}
			p.again = false
			s.mu.Unlock()
		}
	})
}

// pollAll asks every enrolled host, and marks those offline that have not
// answered for a while.
func (s *Service) pollAll(ctx context.Context) {
	s.syncTunnel(ctx)
	if err := s.endLostUpdates(ctx); err != nil && ctx.Err() == nil {
		slog.Error("looking for updates that never ended", "error", err)
	}
	if err := s.markOffline(ctx); err != nil && ctx.Err() == nil {
		slog.Error("marking hosts as offline", "error", err)
	}
	rows, err := s.Pool.Query(ctx, `SELECT id::text FROM hosts WHERE removed_at IS NULL AND status <> 'pending'`)
	if err == nil {
		var ids []string
		ids, err = pgx.CollectRows(rows, pgx.RowTo[string])
		for _, id := range ids {
			s.Kick(id)
		}
	}
	if err != nil && ctx.Err() == nil {
		slog.Error("finding hosts to read", "error", err)
	}
}

func (s *Service) markOffline(ctx context.Context) error {
	// After our own restart, every host gets the full time to answer.
	limit := time.Now().Add(-s.OfflineAfter)
	if limit.Before(s.started) {
		return nil
	}
	// Hosts behind a firewall first have to notice it, and connect again.
	connecting := time.Since(s.started) < s.OfflineAfter+reconnectTime
	var hosts, instances []string
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `UPDATE hosts SET status = 'offline', updated_at = now()
			WHERE status = 'online' AND removed_at IS NULL AND last_seen_at < $1 AND NOT (behind_firewall AND $2) RETURNING id::text`, limit, connecting)
		if err != nil {
			return err
		}
		if hosts, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil || len(hosts) == 0 {
			return err
		}
		rows, err = tx.Query(ctx, `UPDATE instances SET observed_state = 'unknown', players_online = NULL, players_max = NULL, updated_at = now()
			WHERE host_id = ANY($1::uuid[]) AND removed_at IS NULL AND observed_state <> 'unknown' RETURNING id::text`, hosts)
		if err != nil {
			return err
		}
		instances, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		return err
	}
	for _, id := range hosts {
		slog.Warn("a host is offline", "host", id)
		s.Hub.Changed("host", id)
	}
	for _, id := range instances {
		s.Hub.Changed("instance", id)
	}
	return nil
}

// pollNow reads and stores a host's status. by is set when a person or the
// platform is enrolling the host right now.
func (s *Service) pollNow(ctx context.Context, hostID string, by *audit.Event) error {
	c, err := s.conns.get(ctx, hostID)
	if err != nil {
		return ignoreGone(err)
	}
	var asked time.Time // by the database clock, to compare with finished jobs
	if err := s.Pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&asked); err != nil {
		return err
	}
	var st agentapi.Status
	call, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	if err := c.Call(call, "GET", "/status", nil, &st); err != nil {
		return err
	}
	if st.HostID != hostID {
		return fmt.Errorf("the agent says that it is host %q", st.HostID)
	}
	peer := c.peer()

	var changed []string
	enrolled, cameOnline := false, false
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var name, status string
		if err := tx.QueryRow(ctx, `SELECT name, status FROM hosts WHERE id = $1 AND removed_at IS NULL FOR NO KEY UPDATE`, hostID).Scan(&name, &status); err != nil {
			return err
		}
		if enrolled, err = s.finishEnrollment(ctx, tx, hostID, name, peer, by); err != nil {
			return err
		}
		cameOnline = enrolled || status != "online"
		if st.UsedPorts == nil {
			st.UsedPorts = []int{}
		}
		if _, err := tx.Exec(ctx, `UPDATE hosts SET status = 'online', last_seen_at = now(), agent_version = $2, checks = $3, engine = $4, engine_version = $5,
			rootless = $6, cpu_count = $7, memory_total_mb = $8, memory_free_mb = $9, disk_total_mb = $10, disk_free_mb = $11, used_ports = $12, network_revision = $13, passive_peers = $14
			WHERE id = $1`, hostID, st.AgentVersion, st.Checks, st.Engine.Name, st.Engine.Version, st.Engine.Rootless,
			st.CPUCount, st.MemoryTotalMB, st.MemoryFreeMB, st.DiskTotalMB, st.DiskFreeMB, st.UsedPorts, st.NetworkRevision, st.PassivePeers); err != nil {
			return err
		}
		if err := s.storeUpdate(ctx, tx, hostID, name, &st, asked); err != nil {
			return err
		}
		if changed, err = storeInstances(ctx, tx, hostID, st.Instances, asked); err != nil {
			return err
		}
		for _, f := range s.observers {
			if err := f(ctx, tx, Report{HostID: hostID, Status: &st}); err != nil {
				return err
			}
		}
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // removed in the meantime
	}
	if err != nil {
		return err
	}
	s.Hub.Changed("host", hostID)
	for _, id := range changed {
		s.Hub.Changed("instance", id)
	}
	if enrolled {
		slog.Info("a host is enrolled", "host", hostID)
		s.networkChanged()
	}
	if cameOnline {
		slog.Info("a host is online", "host", hostID)
		for _, f := range s.online {
			s.background(func(ctx context.Context) { f(ctx, hostID) })
		}
	}
	// The status is stored. These two are tried again at the next one.
	if err := s.pushNetwork(call, c, hostID, st.NetworkRevision); err != nil {
		slog.Warn("sending the list of WireGuard hosts", "host", hostID, "error", err)
	}
	if err := s.renew(ctx, c, hostID); err != nil {
		slog.Warn("renewing an agent's certificate", "host", hostID, "error", err)
	}
	return nil
}

func ignoreGone(err error) error {
	var gone *httpapi.Error
	if errors.As(err, &gone) {
		return nil
	}
	return err
}

// storeInstances updates what M2 owns of the instances: their observed state
// and players. It returns the ids that changed.
//
// An instance is left alone if a job on it ended after the agent was asked,
// because the report can be older than the job's result. One that the agent
// does not list is missing, unless a job is still creating or removing it.
func storeInstances(ctx context.Context, tx pgx.Tx, hostID string, list []agentapi.InstanceStatus, asked time.Time) ([]string, error) {
	ids, states := make([]string, len(list)), make([]string, len(list))
	online, most := make([]*int, len(list)), make([]*int, len(list))
	for i, x := range list {
		ids[i], states[i] = x.InstanceID, x.State
		if x.Players != nil {
			online[i], most[i] = &x.Players.Online, &x.Players.Max
		}
	}
	rows, err := tx.Query(ctx, `WITH report AS (
			SELECT * FROM unnest($2::uuid[], $3::text[], $4::integer[], $5::integer[]) AS r (id, state, online, max)
		), wanted AS (
			SELECT i.id, coalesce(r.state, 'missing') AS state, r.online, r.max, i.observed_state AS old_state, i.players_online AS old_online, i.players_max AS old_max
			FROM instances i LEFT JOIN report r ON r.id = i.id
			WHERE i.host_id = $1 AND i.removed_at IS NULL
				AND NOT EXISTS (SELECT FROM jobs j WHERE j.instance_id = i.id AND j.finished_at >= $6)
				AND (r.id IS NOT NULL OR i.observed_state <> 'creating'
					AND NOT EXISTS (SELECT FROM jobs j WHERE j.instance_id = i.id AND j.state IN ('queued', 'running', 'disconnected')))
		), updated AS (
			UPDATE instances i SET observed_state = w.state, players_online = w.online, players_max = w.max, observed_at = now()
			FROM wanted w WHERE i.id = w.id
		)
		SELECT id::text FROM wanted WHERE (state, online, max) IS DISTINCT FROM (old_state, old_online, old_max)`,
		hostID, ids, states, online, most, asked)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// renew replaces the agent's certificate when it expires soon.
func (s *Service) renew(ctx context.Context, c *connection, hostID string) error {
	old := c.peer()
	if old == nil || time.Until(old.NotAfter) > s.RenewBefore {
		return nil
	}
	s.mu.Lock()
	recent := time.Since(s.renewed[hostID]) < renewRetry
	if !recent {
		s.renewed[hostID] = time.Now()
	}
	s.mu.Unlock()
	if recent {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var request struct {
		CSR string `json:"csr_pem"`
	}
	if err := c.Call(ctx, "POST", "/certificate", nil, &request); err != nil {
		return err
	}
	block, _ := pem.Decode([]byte(request.CSR))
	if block == nil {
		return errors.New("the agent sent no certificate request")
	}
	der, err := s.CA.SignAgent(block.Bytes, hostID)
	if err != nil {
		return err
	}
	if err := record(ctx, s.Pool, hostID, der); err != nil {
		return err
	}
	if err := c.Call(ctx, "PUT", "/certificate", obj{"certificate_pem": enroll.CertPEM(der), "ca_pem": enroll.CertPEM(s.CA.Cert.Raw)}, nil); err != nil {
		return err // both certificates stay valid, because the agent may use either
	}
	// The next connection must show the new certificate. Only then the old one
	// is revoked.
	s.conns.forget(hostID)
	if c, err = s.conns.get(ctx, hostID); err != nil {
		return err
	}
	var st agentapi.Status
	if err := c.Call(ctx, "GET", "/status", nil, &st); err != nil {
		return err
	}
	if c.peer().SerialNumber.Cmp(old.SerialNumber) == 0 {
		return errors.New("the agent still uses its old certificate")
	}
	if err := revokeOthers(ctx, s.Pool, hostID, c.peer()); err != nil {
		return err
	}
	slog.Info("renewed an agent's certificate", "host", hostID)
	return audit.System("renewCertificate", audit.Succeeded).On("host", hostID, "").Write(ctx, s.Pool)
}
