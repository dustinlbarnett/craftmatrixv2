package hosts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/netip"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// networkConfig is the NetworkConfig of the agent API for one host.
type networkConfig struct {
	Revision   string `json:"revision"`
	OwnAddress string `json:"own_address"`
	Subnet     string `json:"subnet"`
	Peers      []peer `json:"peers"`
}

type peer struct {
	HostID    string `json:"host_id"`
	PublicKey string `json:"public_key"`
	Endpoint  string `json:"endpoint"`
	Address   string `json:"address"`
}

// networks returns the wanted configuration of every enrolled WireGuard host.
// The revision is a hash of the content, so it changes exactly when a host
// needs a new list.
func (s *Service) networks(ctx context.Context, q db.Querier) (map[string]networkConfig, error) {
	var subnet netip.Prefix
	if err := q.QueryRow(ctx, `SELECT subnet FROM wireguard_settings`).Scan(&subnet); err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `SELECT id, agent_address, wireguard_public_key, wireguard_endpoint, private_address FROM hosts
		WHERE removed_at IS NULL AND status <> 'pending' AND network_mode = 'wireguard' AND wireguard_public_key IS NOT NULL AND private_address IS NOT NULL
		ORDER BY id`)
	if err != nil {
		return nil, err
	}
	peers, err := pgx.CollectRows(rows, func(c pgx.CollectableRow) (peer, error) {
		var r row
		var address netip.Addr
		err := c.Scan(&r.ID, &r.Address, &r.PublicKey, &r.Endpoint, &address)
		if err != nil {
			return peer{}, err
		}
		return peer{r.ID, *r.PublicKey, r.endpoint(), address.String()}, nil
	})
	if err != nil {
		return nil, err
	}
	out := map[string]networkConfig{}
	for _, own := range peers {
		c := networkConfig{OwnAddress: own.Address, Subnet: subnet.String(), Peers: []peer{}}
		for _, p := range peers {
			if p.HostID != own.HostID {
				c.Peers = append(c.Peers, p)
			}
		}
		b, err := json.Marshal(c)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(b)
		c.Revision = hex.EncodeToString(sum[:16])
		out[own.HostID] = c
	}
	return out, nil
}

// pushNetwork sends a host the list of hosts if it has another one.
func (s *Service) pushNetwork(ctx context.Context, c *connection, hostID string, applied *string) error {
	networks, err := s.networks(ctx, s.Pool)
	if err != nil {
		return err
	}
	want, needed := networks[hostID]
	if !needed || applied != nil && *applied == want.Revision {
		return nil
	}
	if err := c.Call(ctx, "PUT", "/network", want, nil); err != nil {
		return err
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE hosts SET network_revision = $2 WHERE id = $1`, hostID, want.Revision); err != nil {
		return err
	}
	slog.Info("sent the list of WireGuard hosts", "host", hostID, "peers", len(want.Peers))
	s.Hub.Changed("host", hostID)
	return nil
}

// networkChanged makes every WireGuard host get the new list soon.
func (s *Service) networkChanged() {
	s.background(func(ctx context.Context) {
		rows, err := s.Pool.Query(ctx, `SELECT id::text FROM hosts WHERE removed_at IS NULL AND status <> 'pending' AND network_mode = 'wireguard'`)
		if err == nil {
			var ids []string
			ids, err = pgx.CollectRows(rows, pgx.RowTo[string])
			for _, id := range ids {
				s.Hub.Changed("host", id) // it is no longer up to date
				s.Kick(id)
			}
		}
		if err != nil && ctx.Err() == nil {
			slog.Error("finding WireGuard hosts", "error", err)
		}
	})
}

// lockNetwork serializes changes of addresses, and returns the subnet and
// whether it is locked because a WireGuard host is enrolled.
func lockNetwork(ctx context.Context, tx pgx.Tx) (subnet netip.Prefix, locked bool, err error) {
	if err = tx.QueryRow(ctx, `SELECT subnet FROM wireguard_settings FOR UPDATE`).Scan(&subnet); err != nil {
		return subnet, false, err
	}
	locked, err = networkLocked(ctx, tx)
	return subnet, locked, err
}

func networkLocked(ctx context.Context, q db.Querier) (locked bool, err error) {
	err = q.QueryRow(ctx, `SELECT EXISTS (SELECT FROM hosts WHERE network_mode = 'wireguard' AND status <> 'pending' AND removed_at IS NULL)`).Scan(&locked)
	return locked, err
}

// freeAddress returns the first unused address of the range.
func freeAddress(ctx context.Context, tx pgx.Tx, subnet netip.Prefix) (netip.Addr, error) {
	rows, err := tx.Query(ctx, `SELECT private_address FROM hosts WHERE removed_at IS NULL AND private_address << $1`, subnet)
	if err != nil {
		return netip.Addr{}, err
	}
	used, err := pgx.CollectRows(rows, pgx.RowTo[netip.Addr])
	if err != nil {
		return netip.Addr{}, err
	}
	taken := map[netip.Addr]bool{}
	for _, a := range used {
		taken[a] = true
	}
	a := subnet.Addr()
	for range 254 {
		if a = a.Next(); !taken[a] {
			return a, nil
		}
	}
	return netip.Addr{}, httpapi.Conflict("conflict", "The WireGuard range has no free address")
}

func (s *Service) getWireguardSettings(q *httpapi.Request) (any, error) {
	var subnet netip.Prefix
	if err := s.Pool.QueryRow(q.Context(), `SELECT subnet FROM wireguard_settings`).Scan(&subnet); err != nil {
		return nil, err
	}
	locked, err := networkLocked(q.Context(), s.Pool)
	return obj{"subnet": subnet, "locked": locked}, err
}

func (s *Service) updateWireguardSettings(q *httpapi.Request) (any, error) {
	var in struct {
		Subnet string `json:"subnet"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	subnet, err := netip.ParsePrefix(in.Subnet)
	if err != nil {
		return nil, httpapi.Invalid("The range is not valid. Use one such as 10.213.0.0/24")
	}
	ctx := q.Context()
	var waiting []string
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		old, locked, err := lockNetwork(ctx, tx)
		if err != nil {
			return err
		}
		if locked {
			return httpapi.Conflict("in_use", "A WireGuard host is already enrolled, so the range cannot change")
		}
		if _, err := tx.Exec(ctx, `UPDATE wireguard_settings SET subnet = $1`, subnet); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `UPDATE hosts SET private_address = NULL, updated_at = now()
			WHERE network_mode = 'wireguard' AND removed_at IS NULL RETURNING id::text`)
		if err != nil {
			return err
		}
		if waiting, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		for _, id := range waiting {
			a, err := freeAddress(ctx, tx, subnet)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE hosts SET private_address = $2 WHERE id = $1`, id, a); err != nil {
				return addressTaken(err)
			}
		}
		return audit.By(q, audit.Succeeded).With("subnet", subnet).With("previous", old).Write(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	for _, id := range waiting {
		s.Hub.Changed("host", id)
	}
	return obj{"subnet": subnet, "locked": false}, nil
}

func addressTaken(err error) error {
	if db.IsUnique(err, "hosts_private_address_key") {
		return httpapi.Conflict("conflict", "Another host already uses that private address")
	}
	return err
}
