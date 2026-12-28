package hosts

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"strconv"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/pkg/enroll"

	"github.com/jackc/pgx/v5"
)

// networkConfig is the NetworkConfig of the agent API for one host.
type networkConfig struct {
	Revision   string `json:"revision"`
	OwnAddress string `json:"own_address"`
	Subnet     string `json:"subnet"`
	Peers      []peer `json:"peers"`
	Panel      *panel `json:"control_plane,omitempty"` // for a host behind a firewall
}

type peer struct {
	HostID    string  `json:"host_id"`
	PublicKey string  `json:"public_key"`
	Endpoint  *string `json:"endpoint"` // nil for a host behind a firewall
	Address   string  `json:"address"`

	firewalled, passive bool
}

// panel is the control plane as a host behind a firewall sees it.
type panel struct {
	PublicKey string   `json:"public_key"`
	Endpoint  string   `json:"endpoint"`
	Address   string   `json:"address"`
	Relay     []string `json:"relay"`
}

// networks returns the wanted configuration of every enrolled WireGuard host.
// The revision is a hash of the content, so it changes exactly when a host
// needs a new list.
//
// Of two hosts, one behind a firewall connects to the other, which needs no
// endpoint for it. If both are, the control plane passes their packets on.
func (s *Service) networks(ctx context.Context, q db.Querier) (map[string]networkConfig, error) {
	var subnet netip.Prefix
	var endpoint *string
	if err := q.QueryRow(ctx, `SELECT subnet, panel_endpoint FROM wireguard_settings`).Scan(&subnet, &endpoint); err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `SELECT id, agent_address, wireguard_public_key, wireguard_endpoint, private_address, behind_firewall, passive_peers FROM hosts
		WHERE removed_at IS NULL AND status <> 'pending' AND network_mode = 'wireguard' AND wireguard_public_key IS NOT NULL AND private_address IS NOT NULL
		ORDER BY id`)
	if err != nil {
		return nil, err
	}
	peers, err := pgx.CollectRows(rows, func(c pgx.CollectableRow) (peer, error) {
		var r row
		var address netip.Addr
		var passive bool
		err := c.Scan(&r.ID, &r.Address, &r.PublicKey, &r.Endpoint, &address, &r.Firewalled, &passive)
		if err != nil {
			return peer{}, err
		}
		return peer{r.ID, *r.PublicKey, r.endpoint(), address.String(), r.Firewalled, passive}, nil
	})
	if err != nil {
		return nil, err
	}
	out := map[string]networkConfig{}
	for _, own := range peers {
		c := networkConfig{OwnAddress: own.Address, Subnet: subnet.String(), Peers: []peer{}}
		if own.firewalled {
			c.Panel = &panel{s.tunnel.PublicKey(), s.panelEndpoint(endpoint), enroll.PanelAddress(subnet).String(), []string{}}
		}
		for _, p := range peers {
			switch {
			case p.HostID == own.HostID:
			case p.firewalled && own.firewalled:
				c.Panel.Relay = append(c.Panel.Relay, p.Address)
			case p.firewalled && !own.passive:
				// An agent from before refuses such a list. It gets the host once it
				// is updated.
			default:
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
		s.syncTunnel(ctx)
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

// syncTunnel lets the hosts behind a firewall connect, and no others. It also
// runs in every round, which tries again if the port was taken.
func (s *Service) syncTunnel(ctx context.Context) {
	s.syncing.Lock() // an older list must not replace a newer one
	defer s.syncing.Unlock()
	var subnet netip.Prefix
	err := s.Pool.QueryRow(ctx, `SELECT subnet FROM wireguard_settings`).Scan(&subnet)
	hosts := map[netip.Addr]string{}
	if err == nil {
		var rows pgx.Rows
		rows, err = s.Pool.Query(ctx, `SELECT private_address, wireguard_public_key FROM hosts
			WHERE removed_at IS NULL AND behind_firewall AND private_address IS NOT NULL AND wireguard_public_key IS NOT NULL`)
		if err == nil {
			var a netip.Addr
			var key string
			_, err = pgx.ForEachRow(rows, []any{&a, &key}, func() error { hosts[a] = key; return nil })
		}
	}
	if err == nil {
		err = s.tunnel.Set(enroll.PanelAddress(subnet), hosts)
	}
	if err != nil && ctx.Err() == nil {
		slog.Error("accepting hosts behind a firewall", "error", err)
	}
}

// panelEndpoint is where hosts behind a firewall connect to.
func (s *Service) panelEndpoint(set *string) string {
	if set != nil {
		return *set
	}
	u, _ := url.Parse(s.PublicURL) // checked by New
	return net.JoinHostPort(u.Hostname(), strconv.Itoa(s.WireguardPort))
}

func checkEndpoint(s string) error {
	host, port, err := net.SplitHostPort(s)
	n, _ := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 || checkAddress(host) != nil {
		return httpapi.Invalid("Use an address with a port, such as panel.example.com:51821")
	}
	return nil
}

// registerWireguardKey is called by the installer of a host behind a firewall.
func (s *Service) registerWireguardKey(q *httpapi.Request) (any, error) {
	var in struct {
		HostID string `json:"host_id"`
		Key    string `json:"public_key"`
		Proof  []byte `json:"proof"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	refused := httpapi.Conflict("enrollment_failed", "The token does not belong to a host behind a firewall, or it has expired. Get a new token in the console")
	ctx := q.Context()
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var secret []byte
		err := tx.QueryRow(ctx, `SELECT t.secret_enc FROM hosts h JOIN host_enrollment_tokens t ON t.host_id = h.id
			WHERE h.id = $1 AND h.removed_at IS NULL AND h.behind_firewall AND t.used_at IS NULL AND t.expires_at > now() FOR NO KEY UPDATE OF h`, in.HostID).Scan(&secret)
		if db.NotFound(err) {
			return refused
		}
		if err != nil {
			return err
		}
		if secret, err = s.Box.Unseal(tokenPlace(in.HostID), secret); err != nil {
			return err
		}
		if !hmac.Equal(in.Proof, enroll.WireGuardProof(secret, in.HostID, in.Key)) {
			return refused
		}
		_, err = tx.Exec(ctx, `UPDATE hosts SET wireguard_public_key = $2 WHERE id = $1`, in.HostID, in.Key)
		if db.IsUnique(err, "hosts_wireguard_key") {
			return httpapi.Conflict("enrollment_failed", "Another host already uses this WireGuard key. Was the machine copied?")
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	s.syncTunnel(ctx)
	s.networkChanged()
	return nil, nil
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
	for range 253 { // the last one is the control plane's
		if a = a.Next(); !taken[a] {
			return a, nil
		}
	}
	return netip.Addr{}, httpapi.Conflict("conflict", "The WireGuard range has no free address")
}

func (s *Service) getWireguardSettings(q *httpapi.Request) (any, error) {
	return s.wireguardSettings(q.Context(), s.Pool)
}

func (s *Service) wireguardSettings(ctx context.Context, q db.Querier) (any, error) {
	var subnet netip.Prefix
	var endpoint *string
	if err := q.QueryRow(ctx, `SELECT subnet, panel_endpoint FROM wireguard_settings`).Scan(&subnet, &endpoint); err != nil {
		return nil, err
	}
	locked, err := networkLocked(ctx, q)
	return obj{"subnet": subnet, "locked": locked, "panel_endpoint": s.panelEndpoint(endpoint), "default_panel_endpoint": s.panelEndpoint(nil)}, err
}

func (s *Service) updateWireguardSettings(q *httpapi.Request) (any, error) {
	in := map[string]*string{}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	endpoint, setEndpoint := in["panel_endpoint"]
	if endpoint != nil {
		if err := checkEndpoint(*endpoint); err != nil {
			return nil, err
		}
	}
	ctx := q.Context()
	var out any
	var moved []string
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		old, locked, err := lockNetwork(ctx, tx)
		if err != nil {
			return err
		}
		e := audit.By(q, audit.Succeeded)
		if in["subnet"] != nil {
			subnet, err := netip.ParsePrefix(*in["subnet"])
			if err != nil {
				return httpapi.Invalid("The range is not valid. Use one such as 10.213.0.0/24")
			}
			if subnet != old {
				if locked {
					return httpapi.Conflict("in_use", "A WireGuard host is already enrolled, so the range cannot change")
				}
				if moved, err = moveHosts(ctx, tx, subnet); err != nil {
					return err
				}
				e = e.With("subnet", subnet).With("previous", old)
			}
		}
		if setEndpoint {
			if _, err := tx.Exec(ctx, `UPDATE wireguard_settings SET panel_endpoint = $1`, endpoint); err != nil {
				return err
			}
			e = e.With("panel_endpoint", s.panelEndpoint(endpoint))
		}
		if out, err = s.wireguardSettings(ctx, tx); err != nil {
			return err
		}
		return e.Write(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	s.syncTunnel(ctx)
	s.networkChanged()
	for _, id := range moved {
		s.Hub.Changed("host", id)
	}
	return out, nil
}

// moveHosts changes the range, and gives the hosts that still wait new
// addresses.
func moveHosts(ctx context.Context, tx pgx.Tx, subnet netip.Prefix) (ids []string, err error) {
	if _, err := tx.Exec(ctx, `UPDATE wireguard_settings SET subnet = $1`, subnet); err != nil {
		return nil, err
	}
	// A host behind a firewall has its private address in both places, unless
	// the Admin entered one for players.
	rows, err := tx.Query(ctx, `WITH old AS (SELECT id, agent_address = host(private_address) AS both FROM hosts WHERE network_mode = 'wireguard' AND removed_at IS NULL)
		UPDATE hosts h SET private_address = NULL, updated_at = now() FROM old WHERE old.id = h.id RETURNING h.id::text, coalesce(old.both, false)`)
	if err != nil {
		return nil, err
	}
	type waiting struct {
		ID   string
		Both bool
	}
	hosts, err := pgx.CollectRows(rows, pgx.RowToStructByPos[waiting])
	if err != nil {
		return nil, err
	}
	for _, h := range hosts {
		ids = append(ids, h.ID)
		a, err := freeAddress(ctx, tx, subnet)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE hosts SET private_address = $2, agent_address = CASE WHEN $3 THEN host($2::inet) ELSE agent_address END WHERE id = $1`, h.ID, a, h.Both); err != nil {
			return nil, addressTaken(err)
		}
	}
	return ids, nil
}

func addressTaken(err error) error {
	if db.IsUnique(err, "hosts_private_address_key") {
		return httpapi.Conflict("conflict", "Another host already uses that private address")
	}
	return err
}
