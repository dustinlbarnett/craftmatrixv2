package hosts

import (
	"net/netip"
	"regexp"
	"strings"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

var (
	namePattern = regexp.MustCompile(`^([A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)*[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	hostPattern = regexp.MustCompile(`^[A-Za-z0-9.:\[\]-]+$`)
)

// checkAddress accepts a DNS name or an IP address, without a port.
func checkAddress(s string) error {
	if a, err := netip.ParseAddr(s); err == nil {
		if a.Zone() == "" && !a.IsUnspecified() {
			return nil
		}
	} else if len(s) <= 253 && namePattern.MatchString(s) {
		return nil
	}
	return httpapi.Invalid("The address must be a name or an IP address, without a port")
}

func parsePrivate(s *string) (*netip.Addr, error) {
	if s == nil {
		return nil, nil
	}
	a, err := netip.ParseAddr(*s)
	if err != nil || a.Zone() != "" || a.IsUnspecified() || a.IsLoopback() || a.IsMulticast() {
		return nil, httpapi.Invalid("The private address must be an IP address that other hosts can reach")
	}
	a = a.Unmap()
	return &a, nil
}

func checkPorts(from, to int) error {
	if from > to {
		return httpapi.Invalid("The first backend port must not be higher than the last one")
	}
	return nil
}

func hostError(err error) error {
	if db.IsUnique(err, "hosts_name_key") {
		return httpapi.Conflict("name_taken", "Another host already has that name")
	}
	return addressTaken(err)
}

func (s *Service) createHost(q *httpapi.Request) (any, error) {
	var in struct {
		Name     string  `json:"name"`
		Address  string  `json:"agent_address"`
		Port     int     `json:"agent_port"`
		Mode     string  `json:"network_mode"`
		Firewall bool    `json:"behind_firewall"`
		Private  *string `json:"private_address"`
		Endpoint *string `json:"wireguard_endpoint"`
		PortMin  int     `json:"backend_port_min"`
		PortMax  int     `json:"backend_port_max"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return nil, httpapi.Invalid("The host needs a name")
	}
	if in.Address != "" || !in.Firewall {
		if err := checkAddress(in.Address); err != nil {
			return nil, err
		}
	}
	if err := checkPorts(in.PortMin, in.PortMax); err != nil {
		return nil, err
	}
	private, err := parsePrivate(in.Private)
	if err != nil {
		return nil, err
	}
	if err := checkMode(in.Mode, in.Private != nil, in.Endpoint != nil, in.Firewall); err != nil {
		return nil, err
	}
	ctx := q.Context()
	var out obj
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if in.Mode == "wireguard" {
			subnet, _, err := lockNetwork(ctx, tx)
			if err != nil {
				return err
			}
			a, err := freeAddress(ctx, tx, subnet)
			if err != nil {
				return err
			}
			private = &a
			if in.Address == "" {
				in.Address = a.String()
			}
		}
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO hosts (name, agent_address, agent_port, network_mode, private_address, wireguard_endpoint, backend_port_min, backend_port_max, behind_firewall)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id`,
			in.Name, in.Address, in.Port, in.Mode, private, in.Endpoint, in.PortMin, in.PortMax, in.Firewall).Scan(&id); err != nil {
			return hostError(err)
		}
		if err := audit.By(q, audit.Succeeded).On("host", id, in.Name).With("agent_address", in.Address).With("network_mode", in.Mode).With("behind_firewall", in.Firewall).Write(ctx, tx); err != nil {
			return err
		}
		out, err = s.newToken(q, tx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.Hub.Changed("host", out["host"].(obj)["id"].(string))
	return out, nil
}

func checkMode(mode string, private, endpoint, firewalled bool) error {
	if mode == "shared" && firewalled {
		return httpapi.Invalid("A host behind a firewall needs WireGuard, because it connects to the control plane through it")
	}
	if firewalled && endpoint {
		return httpapi.Invalid("Other hosts cannot connect to a host behind a firewall, so it has no WireGuard endpoint")
	}
	if mode == "wireguard" && private {
		return httpapi.Invalid("The platform picks the private address for WireGuard")
	}
	if mode == "shared" && endpoint {
		return httpapi.Invalid("This host does not use WireGuard, so it has no WireGuard endpoint")
	}
	return nil
}

func (s *Service) updateHost(q *httpapi.Request) (any, error) {
	in := map[string]any{}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	id := q.ID()
	moved := false
	var out obj
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var r row
		err := tx.QueryRow(ctx, `SELECT name, agent_address, agent_port, network_mode, private_address, wireguard_endpoint, backend_port_min, backend_port_max, behind_firewall
			FROM hosts WHERE id = $1 AND removed_at IS NULL FOR NO KEY UPDATE`, id).
			Scan(&r.Name, &r.Address, &r.Port, &r.Mode, &r.Private, &r.Endpoint, &r.PortMin, &r.PortMax, &r.Firewalled)
		if db.NotFound(err) {
			return httpapi.NotFound("host")
		}
		if err != nil {
			return err
		}
		oldEndpoint := r.endpoint()
		_, private := in["private_address"]
		wanted, endpoint := in["wireguard_endpoint"]
		wasFirewalled := r.Firewalled
		if v, ok := in["behind_firewall"].(bool); ok {
			r.Firewalled = v
		}
		if err := checkMode(r.Mode, private, wanted != nil, r.Firewalled); err != nil {
			return err
		}
		if v, ok := in["name"].(string); ok {
			if r.Name = strings.TrimSpace(v); r.Name == "" {
				return httpapi.Invalid("The host needs a name")
			}
		}
		if v, ok := in["agent_address"].(string); ok {
			if err := checkAddress(v); err != nil {
				return err
			}
			r.Address = v
		}
		if v, ok := wanted.(string); ok {
			r.Endpoint = &v
		} else if endpoint {
			r.Endpoint = nil // follows the address again
		}
		if r.Firewalled {
			r.Endpoint = nil
		} else if wasFirewalled && r.Private != nil && r.Address == r.Private.String() {
			return httpapi.Invalid("Enter the address where the control plane reaches this host")
		}
		if private {
			var p *string
			if v, ok := in["private_address"].(string); ok {
				p = &v
			}
			if r.Private, err = parsePrivate(p); err != nil {
				return err
			}
		}
		for name, field := range map[string]*int{"agent_port": &r.Port, "backend_port_min": &r.PortMin, "backend_port_max": &r.PortMax} {
			if v, ok := in[name].(float64); ok {
				*field = int(v)
			}
		}
		if err := checkPorts(r.PortMin, r.PortMax); err != nil {
			return err
		}
		moved = r.Mode == "wireguard" && (r.Firewalled != wasFirewalled || !r.Firewalled && *r.endpoint() != *oldEndpoint)
		if _, err := tx.Exec(ctx, `UPDATE hosts SET name = $2, agent_address = $3, agent_port = $4, private_address = $5, wireguard_endpoint = $6,
			backend_port_min = $7, backend_port_max = $8, behind_firewall = $9, updated_at = now() WHERE id = $1`,
			id, r.Name, r.Address, r.Port, r.Private, r.Endpoint, r.PortMin, r.PortMax, r.Firewalled); err != nil {
			return hostError(err)
		}
		if out, err = s.view(ctx, tx, id); err != nil {
			return err
		}
		e := audit.By(q, audit.Succeeded).On("host", id, r.Name)
		for k, v := range in {
			e = e.With(k, v)
		}
		return e.Write(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	s.Hub.Changed("host", id)
	s.Kick(id)
	if moved {
		s.networkChanged()
	}
	return out, nil
}

func (s *Service) deleteHost(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	id := q.ID()
	abandon := q.URL.Query().Get("abandon_volumes") == "true"
	var after []func()
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `SELECT name FROM hosts WHERE id = $1 AND removed_at IS NULL FOR UPDATE`, id).Scan(&name)
		if db.NotFound(err) {
			return httpapi.NotFound("host")
		}
		if err != nil {
			return err
		}
		var instances int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM instances WHERE host_id = $1 AND removed_at IS NULL`, id).Scan(&instances); err != nil {
			return err
		}
		if instances > 0 {
			e := httpapi.Conflict("host_not_empty", "Remove the servers and proxies on this host first")
			e.Details = obj{"instances": instances}
			return e
		}
		volumes, err := volumeLabels(q, tx, id)
		if err != nil {
			return err
		}
		if len(volumes) > 0 && !abandon {
			e := httpapi.Conflict("host_not_empty", "This host still holds retained data")
			e.Details = obj{"volumes": volumes}
			return e
		}
		var backups int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM backups WHERE host_id = $1 AND state <> 'deleting' AND on_host AND copy_state IS DISTINCT FROM 'ready'`, id).Scan(&backups); err != nil {
			return err
		}
		if backups > 0 && !abandon {
			e := httpapi.Conflict("host_not_empty", "This host still holds backups")
			e.Details = obj{"backups": backups}
			return e
		}
		for _, f := range s.remove {
			done, err := f(ctx, tx, id, abandon)
			if err != nil {
				return err
			}
			if done != nil {
				after = append(after, done)
			}
		}
		// Volumes belong to M3, whose hook has to give them up.
		if left, err := volumeLabels(q, tx, id); err != nil {
			return err
		} else if len(left) > 0 {
			return httpapi.Conflict("host_not_empty", "The data on this host could not be given up")
		}
		for _, sql := range []string{
			`UPDATE hosts SET removed_at = now(), updated_at = now(), status = 'offline' WHERE id = $1`,
			`UPDATE agent_certificates SET revoked_at = now() WHERE host_id = $1 AND revoked_at IS NULL`,
			`DELETE FROM host_enrollment_tokens WHERE host_id = $1`,
		} {
			if _, err := tx.Exec(ctx, sql, id); err != nil {
				return err
			}
		}
		e := audit.By(q, audit.Succeeded).On("host", id, name)
		if len(volumes) > 0 {
			e = e.With("abandoned_volumes", volumes)
		}
		if backups > 0 {
			e = e.With("abandoned_backups", backups)
		}
		return e.Write(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	for _, f := range after {
		f()
	}
	s.conns.forget(id)
	s.networkChanged()
	return nil, nil
}

func volumeLabels(q *httpapi.Request, tx pgx.Tx, hostID string) ([]string, error) {
	rows, err := tx.Query(q.Context(), `SELECT label FROM volumes WHERE host_id = $1 AND state <> 'deleted' ORDER BY label`, hostID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
