package lifecycle

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// geyserMemoryMB is the least a proxy needs. Measured without players, Velocity
// alone uses 115 MB, and 420 to 470 MB with Geyser.
const geyserMemoryMB = 768

// bedrockAccess is how Bedrock players reach a proxy, as in ProxyConfig.
type bedrockAccess struct {
	Port    int    `json:"port"`
	Address string `json:"address"` // what they type in
	// Consoles have no way to type it in. They see the proxy as the game of a
	// friend instead. This is not stored here, but follows from the plugins.
	ConsolePlayers bool `json:"console_players"`
}

// bedrockOf returns nil if Bedrock players cannot join.
func bedrockOf(ctx context.Context, q db.Querier, id string) (*bedrockAccess, error) {
	var b bedrockAccess
	err := q.QueryRow(ctx, `SELECT p.host_port, coalesce(c.bedrock_address, '') FROM instance_ports p JOIN proxy_configs c ON c.proxy_id = p.instance_id
		WHERE p.instance_id = $1 AND p.purpose = 'bedrock' AND p.protocol = 'tcp'`, id).Scan(&b.Port, &b.Address)
	if db.NotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

func (b bedrockAccess) check() error {
	if a, err := netip.ParseAddr(b.Address); err == nil && (a.IsLoopback() || a.IsUnspecified()) || b.Address == "localhost" {
		return httpapi.Invalid("Players cannot reach the host at " + b.Address)
	}
	return nil
}

// portFree refuses a port that the proxy cannot have. The caller holds
// lockHost.
func (b bedrockAccess) portFree(ctx context.Context, tx pgx.Tx, proxy instance) error {
	free, err := publicPortFree(ctx, tx, proxy.HostID, b.Port, proxy.ID)
	// Java has the number of serverPort inside the container.
	if err == nil && (!free || b.Port == serverPort || proxy.HostPort != nil && *proxy.HostPort == b.Port) {
		err = errPort(b.Port)
	}
	return err
}

// store replaces the setup. Without one, it closes the port.
func (b *bedrockAccess) store(ctx context.Context, tx pgx.Tx, id string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM instance_ports WHERE instance_id = $1 AND purpose = 'bedrock'`, id); err != nil {
		return err
	}
	var address *string
	if b != nil {
		address = &b.Address
		// Geyser tells players its port, so it is the same inside the container.
		if _, err := tx.Exec(ctx, `INSERT INTO instance_ports (instance_id, host_id, purpose, container_port, host_port, bind, protocol)
			SELECT id, host_id, 'bedrock', $2, $2, 'public', unnest(ARRAY['tcp', 'udp']) FROM instances WHERE id = $1`, id, b.Port); err != nil {
			return portError(err, &b.Port)
		}
	}
	_, err := tx.Exec(ctx, `UPDATE proxy_configs SET bedrock_address = $2, updated_at = now() WHERE proxy_id = $1`, id, address)
	return err
}

// bedrockNetwork is the part of the same name of the agent's InstanceSpec.
type bedrockNetwork struct {
	Port      int      `json:"port"`
	Addresses []string `json:"addresses"`
}

// bedrockFor adds the address of the host in a home or office network. Players
// there may not reach the public address, because many routers do not allow it.
func bedrockFor(ctx context.Context, q db.Querier, id string) (*bedrockNetwork, error) {
	b, err := bedrockOf(ctx, q, id)
	if b == nil || err != nil {
		return nil, err
	}
	out := &bedrockNetwork{Port: b.Port, Addresses: []string{b.Address}}
	var host string
	if err := q.QueryRow(ctx, `SELECT `+shownAddress+` FROM hosts h JOIN instances i ON i.host_id = h.id WHERE i.id = $1`, id).Scan(&host); err != nil {
		return nil, err
	}
	if a, err := netip.ParseAddr(host); err == nil && a.Is4() && a.IsPrivate() && host != b.Address {
		out.Addresses = append(out.Addresses, host)
	}
	return out, nil
}

// bedrockBefore is what a failed change puts back.
type bedrockBefore struct {
	ID      string          `json:"id"`
	Bedrock *bedrockAccess  `json:"bedrock"`
	Plugins json.RawMessage `json:"plugins"`
	Memory  map[int]int     `json:"memory"` // by number of a settings revision, only those that were raised
}

// raiseMemory gives a proxy enough for Geyser, in the settings in use and those
// that wait. It returns what they had. The caller holds lockHost.
func (s *Service) raiseMemory(ctx context.Context, tx pgx.Tx, i instance) (map[int]int, error) {
	rows, err := tx.Query(ctx, `SELECT number, memory_mb FROM settings_revisions WHERE instance_id = $1 AND state IN ('active', 'pending')`, i.ID)
	if err != nil {
		return nil, err
	}
	was, number, mb, most := map[int]int{}, 0, 0, 0
	if _, err := pgx.ForEachRow(rows, []any{&number, &mb}, func() error {
		if most = max(most, mb); mb < geyserMemoryMB {
			was[number] = mb
		}
		return nil
	}); err != nil || len(was) == 0 {
		return nil, err
	}
	if most < geyserMemoryMB {
		h, err := one[hostRoom](ctx, tx, "host", selectRoom+` AND h.id = $2`, i.ID, i.HostID)
		if err != nil {
			return nil, err
		}
		if h.MemoryMB < geyserMemoryMB {
			return nil, httpapi.Conflict("insufficient_capacity", fmt.Sprintf("With Bedrock players, %s needs %d MB of memory. The host has only %d MB for it",
				i.Name, geyserMemoryMB, max(h.MemoryMB, 0)))
		}
	}
	_, err = tx.Exec(ctx, `UPDATE settings_revisions SET memory_mb = $2 WHERE instance_id = $1 AND state IN ('active', 'pending') AND memory_mb < $2`, i.ID, geyserMemoryMB)
	return was, err
}

// setProxyBedrock lets Bedrock players join through a proxy, or stops that.
// The new setup is stored at once, so that nobody else gets the port.
func (s *Service) setProxyBedrock(q *httpapi.Request) (any, error) {
	var in struct {
		Bedrock        *bedrockAccess `json:"bedrock"`
		ConfirmRestart bool           `json:"confirm_restart"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx, on := q.Context(), in.Bedrock != nil
	if on {
		if err := in.Bedrock.check(); err != nil {
			return nil, err
		}
	}
	first, err := getInstance(ctx, s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	if first.Kind != "proxy" || s.Plugins == nil {
		return nil, httpapi.Conflict("wrong_state", "Bedrock players can only join through a proxy")
	}
	if err := first.available(); err != nil {
		return nil, err
	}
	if !slices.Contains(fitting["bedrock"], first.State) {
		return nil, httpapi.Conflict("wrong_state", first.Name+" cannot change this while it is "+first.State)
	}
	if !in.ConfirmRestart && !first.stopped() {
		return nil, httpapi.Conflict("confirmation_mismatch", "The proxy restarts, so this needs a confirmation")
	}
	if on {
		var agent *string
		if err := s.Pool.QueryRow(ctx, `SELECT agent_version FROM hosts WHERE id = $1`, first.HostID).Scan(&agent); err != nil {
			return nil, err
		}
		if s.AgentOutdated != nil && s.AgentOutdated(agent) {
			return nil, httpapi.Conflict("agent_outdated", "The agent on this host is too old for this. Update it on the host's page")
		}
	}
	// Files are downloaded and sent before the proxy is touched.
	plugins, err := s.Plugins.PrepareBedrock(ctx, first.ID, on, on && in.Bedrock.ConsolePlayers, q.User.ID)
	if err != nil {
		return nil, err
	}
	var out jobs.BatchView
	err = s.write(ctx, func(tx pgx.Tx) error {
		i, err := lockInstance(ctx, tx, first.ID)
		if err != nil {
			return err
		}
		if err := i.available(); err != nil {
			return err
		}
		before := bedrockBefore{ID: i.ID}
		if before.Bedrock, err = bedrockOf(ctx, tx, i.ID); err != nil {
			return err
		}
		if before.Bedrock == nil && !on {
			return httpapi.Conflict("wrong_state", "Bedrock players cannot join "+i.Name+" now")
		}
		if before.Plugins, err = s.Plugins.Snapshot(ctx, tx, *i.VolumeID); err != nil {
			return err
		}
		if err := s.lockHost(ctx, tx, i.HostID); err != nil {
			return err
		}
		if on {
			if err := in.Bedrock.portFree(ctx, tx, i); err != nil {
				return err
			}
			if before.Memory, err = s.raiseMemory(ctx, tx, i); err != nil {
				return err
			}
		}
		if err := in.Bedrock.store(ctx, tx, i.ID); err != nil {
			return err
		}
		list := []jobs.NewJob{}
		sync, err := plugins(ctx, tx)
		if err != nil {
			return err
		}
		if sync != nil {
			list = append(list, *sync)
		}
		list = append(list, jobs.NewJob{Type: "configure_instance", HostID: i.HostID, InstanceID: i.ID, Params: params{WarningSeconds: defaultWarning}})
		b, err := s.Runner.StartBatch(ctx, tx, jobs.NewBatch{Kind: jobs.BedrockPlayers, Label: i.Name, Previous: before, Jobs: list}, jobs.ByUser(q))
		if err != nil {
			return err
		}
		if err := audit.By(q, audit.Accepted).On("instance", i.ID, i.Name).With("bedrock", in.Bedrock).With("batch_id", b.ID).Write(ctx, tx); err != nil {
			return err
		}
		out, err = s.Runner.BatchView(ctx, tx, b.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.changed(first.ID)
	return out, nil
}

// rollbackBedrock puts the stored setup back, and returns the jobs that bring
// it to the host.
func (s *Service) rollbackBedrock(ctx context.Context, tx pgx.Tx, b jobs.Batch, done []jobs.Job) ([]jobs.NewJob, error) {
	var before bedrockBefore
	if err := json.Unmarshal(b.Previous, &before); err != nil {
		return nil, err
	}
	if err := before.Bedrock.store(ctx, tx, before.ID); err != nil {
		return nil, err
	}
	for number, mb := range before.Memory {
		if _, err := tx.Exec(ctx, `UPDATE settings_revisions SET memory_mb = $3 WHERE instance_id = $1 AND number = $2`, before.ID, number, mb); err != nil {
			return nil, err
		}
	}
	undo := []jobs.NewJob{}
	sync, err := s.Plugins.PutBack(ctx, tx, before.ID, before.Plugins)
	if err != nil {
		return nil, err
	}
	if sync != nil {
		undo = append(undo, *sync)
	}
	last := done[len(done)-1]
	var code string
	if err := tx.QueryRow(ctx, `SELECT coalesce(error_code, '') FROM jobs WHERE id = $1`, last.ID).Scan(&code); err != nil {
		return nil, err
	}
	if touched(last, code) {
		undo = append(undo, jobs.NewJob{Type: "configure_instance", HostID: last.HostID, InstanceID: before.ID, Params: params{}})
	}
	return undo, nil
}
