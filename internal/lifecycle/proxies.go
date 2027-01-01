package lifecycle

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// backend is the ProxyBackend schema.
type backend struct {
	ID            string  `json:"id"`
	Alias         string  `json:"alias"`
	DefaultOrder  *int    `json:"default_order"`
	ServerID      *string `json:"server_id"`
	Address       *string `json:"address"`
	Port          *int    `json:"port"`
	HostID        *string `json:"host_id"`
	State         string  `json:"state"`
	Online        *bool   `json:"online"`
	Version       *string `json:"version"`
	KnownServerID *string `json:"known_server_id"`
}

type proxyConfig struct {
	ProxyID         string         `json:"proxy_id"`
	Revision        int            `json:"revision"`
	AppliedRevision int            `json:"applied_revision"`
	Backends        []backend      `json:"backends"`
	ForcedHosts     []forcedHost   `json:"forced_hosts"`
	Bedrock         *bedrockAccess `json:"bedrock"`
}

func (s *Service) proxyView(ctx context.Context, q db.Querier, id string) (proxyConfig, error) {
	v := proxyConfig{ProxyID: id}
	err := q.QueryRow(ctx, `SELECT revision, applied_revision, forced_hosts FROM proxy_configs WHERE proxy_id = $1`, id).Scan(&v.Revision, &v.AppliedRevision, &v.ForcedHosts)
	if db.NotFound(err) {
		return v, httpapi.NotFound("proxy")
	}
	if err != nil {
		return v, err
	}
	if v.Bedrock, err = bedrockOf(ctx, q, id); err != nil {
		return v, err
	}
	if v.Bedrock != nil && s.Plugins != nil {
		var volume string
		if err := q.QueryRow(ctx, `SELECT volume_id FROM instances WHERE id = $1`, id).Scan(&volume); err != nil {
			return v, err
		}
		if v.Bedrock.ConsolePlayers, err = s.Plugins.ForConsoles(ctx, q, volume); err != nil {
			return v, err
		}
	}
	// An address is matched again each time, because its host may have been
	// added after the import.
	v.Backends, err = collect[backend](ctx, q, `SELECT b.id, b.alias, b.default_order, b.server_id, b.outside_address, b.outside_port, h.id,
			CASE WHEN b.server_id IS NOT NULL THEN 'managed' WHEN h.id IS NULL THEN 'host_needed' ELSE 'ready_to_import' END, b.online, b.seen_version,
			(SELECT i.id FROM instance_ports p JOIN instances i ON i.id = p.instance_id
				WHERE p.host_id = h.id AND p.host_port = b.outside_port AND i.kind = 'server')
		FROM proxy_backends b LEFT JOIN LATERAL (SELECT id FROM hosts WHERE b.server_id IS NULL AND removed_at IS NULL AND status <> 'pending'
			AND CASE WHEN b.host_id IS NOT NULL THEN id = b.host_id ELSE lower(agent_address) = lower(b.outside_address) OR host(private_address) = b.outside_address END
			ORDER BY created_at LIMIT 1) h ON true
		WHERE b.proxy_id = $1 ORDER BY b.default_order NULLS LAST, lower(b.alias)`, id)
	for i := range v.Backends {
		if b := &v.Backends[i]; b.ServerID == nil && b.Version != nil && !canForward(*b.Version) {
			b.State = "not_supported"
		}
	}
	return v, err
}

var versionInText = regexp.MustCompile(`[0-9]+\.[0-9]+(\.[0-9]+)?`)

// canForward judges the version text of a server's status answer. Fabric and
// Forge answer like a vanilla server, so a plain number says too little to
// refuse it.
func canForward(text string) bool {
	lower := strings.ToLower(text)
	for _, name := range []string{"spigot", "craftbukkit", "bungeecord", "waterfall", "velocity"} {
		if strings.Contains(lower, name) {
			return false
		}
	}
	// Some plugins make a server name a range. The last number is its own.
	all := versionInText.FindAllString(text, -1)
	return len(all) == 0 || CompareVersions(all[len(all)-1], "1.13") >= 0
}

// assignment is the ProxyAssignment schema.
type assignment struct {
	BasedOn  int `json:"based_on"`
	Backends []struct {
		Alias     string `json:"alias"`
		ServerID  string `json:"server_id"`
		BackendID string `json:"backend_id"`
	} `json:"backends"`
	Landing     []string     `json:"landing"`
	ForcedHosts []forcedHost `json:"forced_hosts"`
	Removed     []struct {
		ServerID string `json:"server_id"`
		Exposure string `json:"exposure"`
		HostPort *int   `json:"host_port"`
	} `json:"removed"`
	ConfirmMoves    bool `json:"confirm_moves"`
	ConfirmRestarts bool `json:"confirm_restarts"`
}

type problem struct {
	Alias    *string `json:"alias"`
	ServerID *string `json:"server_id"`
	Code     string  `json:"code"`
	Message  string  `json:"message"`
}

// plan is a checked assignment.
type plan struct {
	proxy      instance
	oldProxies []instance // each loses a server that moves here
	joins      []instance
	leaves     []instance
	entries    []entry // the new list
	forced     []forcedHost
	after      []access // how to reach the servers that leave
	problems   []problem
}

// entry is a row of proxy_backends.
type entry struct {
	ID          string  `json:"id"`
	Alias       string  `json:"alias"`
	Order       *int    `json:"default_order"`
	ServerID    *string `json:"server_id"`
	Address     *string `json:"outside_address"`
	Port        *int    `json:"outside_port"`
	HostID      *string `json:"host_id"`
	Online      *bool   `json:"online"`
	SeenVersion *string `json:"seen_version"`
}

func entries(ctx context.Context, q db.Querier, proxyID string) ([]entry, error) {
	return collect[entry](ctx, q, `SELECT id, alias, default_order, server_id, outside_address, outside_port, host_id, online, seen_version
		FROM proxy_backends WHERE proxy_id = $1`, proxyID)
}

func storeEntries(ctx context.Context, tx pgx.Tx, proxyID string, list []entry) error {
	if _, err := tx.Exec(ctx, `DELETE FROM proxy_backends WHERE proxy_id = $1`, proxyID); err != nil {
		return err
	}
	for _, e := range list {
		if _, err := tx.Exec(ctx, `INSERT INTO proxy_backends (id, proxy_id, alias, default_order, server_id, outside_address, outside_port, host_id, online, seen_version)
			VALUES (coalesce($1::uuid, gen_random_uuid()), $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
			nullID(e.ID), proxyID, e.Alias, e.Order, e.ServerID, e.Address, e.Port, e.HostID, e.Online, e.SeenVersion); err != nil {
			return err
		}
	}
	return nil
}

// reserved reports whether Velocity needs a name itself. In the table of
// servers, "try" is the landing list.
func reserved(alias string) bool { return strings.EqualFold(alias, "try") }

const reservedAlias = "Velocity uses the name try itself. Choose another name for the server on the proxy"

func (p *plan) bad(alias string, i *instance, code, message string) {
	x := problem{Alias: nullID(alias), Code: code, Message: message}
	if i != nil {
		x.ServerID = &i.ID
	}
	p.problems = append(p.problems, x)
}

// reachable notes why an instance cannot take part now.
func (p *plan) reachable(alias string, i *instance) {
	if !i.HostOnline {
		p.bad(alias, i, "host_offline", "The host of "+i.Name+" is not reachable")
	} else if i.Busy {
		p.bad(alias, i, "instance_busy", "Another job is not finished on "+i.Name)
	}
}

// plan compares the wanted list with the current one. It changes nothing.
func (s *Service) plan(ctx context.Context, q db.Querier, id string, in assignment) (*plan, error) {
	proxy, err := getInstance(ctx, q, id)
	if err != nil {
		return nil, err
	}
	var revision int
	err = q.QueryRow(ctx, `SELECT revision FROM proxy_configs WHERE proxy_id = $1`, id).Scan(&revision)
	if db.NotFound(err) {
		return nil, httpapi.NotFound("proxy")
	}
	if err != nil {
		return nil, err
	}
	if in.BasedOn != revision {
		return nil, httpapi.Conflict("stale_revision", "Somebody else has changed the server list. Look at theirs first")
	}
	current, err := entries(ctx, q, id)
	if err != nil {
		return nil, err
	}
	p := &plan{proxy: proxy, entries: []entry{}, forced: []forcedHost{}, problems: []problem{}}
	p.reachable("", &proxy)

	stays := map[string]bool{}
	byName := map[string]int{} // place in p.entries, or -1 for one with a problem
	for _, b := range in.Backends {
		name := strings.ToLower(b.Alias)
		if _, twice := byName[name]; twice {
			p.bad(b.Alias, nil, "name_taken", "Two servers have the name "+b.Alias)
			continue
		}
		byName[name] = -1
		if reserved(b.Alias) {
			p.bad(b.Alias, nil, "name_taken", reservedAlias)
		}
		e := entry{Alias: b.Alias}
		if b.BackendID != "" {
			at := slices.IndexFunc(current, func(c entry) bool { return strings.EqualFold(c.ID, b.BackendID) && c.ServerID == nil })
			if at < 0 || slices.ContainsFunc(p.entries, func(c entry) bool { return c.ID == current[at].ID }) {
				p.bad(b.Alias, nil, "unknown_entry", b.Alias+" is not an outside server of this proxy, or is listed twice")
				continue
			}
			e = current[at]
			e.Alias, e.Order = b.Alias, nil
		} else if b.ServerID == "" {
			p.bad(b.Alias, nil, "unknown_entry", "Choose a server for "+b.Alias)
			continue
		}
		if b.ServerID != "" {
			x, err := s.planServer(ctx, q, p, b.Alias, strings.ToLower(b.ServerID), stays, in.ConfirmMoves)
			if err != nil {
				return nil, err
			}
			if x == nil {
				continue
			}
			if at := slices.IndexFunc(current, func(c entry) bool { return same(c.ServerID, &x.ID) }); at >= 0 && b.BackendID == "" {
				e.ID = current[at].ID
			}
			e = entry{ID: e.ID, Alias: b.Alias, ServerID: &x.ID}
		}
		byName[name] = len(p.entries)
		p.entries = append(p.entries, e)
	}

	place := 0
	for _, l := range in.Landing {
		at, known := byName[strings.ToLower(l)]
		switch {
		case !known:
			p.bad(l, nil, "unknown_name", l+" is in the landing order, but not in the list")
		case at >= 0 && p.entries[at].Order != nil:
			p.bad(l, nil, "name_taken", l+" is in the landing order twice")
		case at >= 0:
			place++
			p.entries[at].Order = new(place)
		}
	}
	domains := map[string]bool{}
	for _, f := range in.ForcedHosts {
		if d := strings.ToLower(f.Domain); domains[d] {
			p.bad("", nil, "name_taken", f.Domain+" is listed twice")
		} else {
			domains[d] = true
		}
		out := forcedHost{Domain: f.Domain, Aliases: []string{}}
		for _, a := range f.Aliases {
			at, known := byName[strings.ToLower(a)]
			if !known {
				p.bad(a, nil, "unknown_name", f.Domain+" leads to "+a+", which is not in the list")
			} else if at >= 0 {
				out.Aliases = append(out.Aliases, p.entries[at].Alias)
			}
		}
		p.forced = append(p.forced, out)
	}
	return p, s.planLeaves(ctx, q, p, current, stays, in)
}

// planServer checks a managed server of the wanted list. It returns nil if
// there is a problem that leaves no entry.
func (s *Service) planServer(ctx context.Context, q db.Querier, p *plan, alias, id string, stays map[string]bool, confirmed bool) (*instance, error) {
	list, err := collect[instance](ctx, q, selectInstance+` WHERE i.id = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || list[0].Kind != "server" || list[0].Removed {
		p.bad(alias, nil, "not_a_server", "Only servers that the platform runs can be assigned")
		return nil, nil
	}
	x := list[0]
	if stays[x.ID] {
		p.bad(alias, &x, "name_taken", x.Name+" is in the list twice")
		return nil, nil
	}
	stays[x.ID] = true
	if same(x.ProxyID, &p.proxy.ID) {
		return &x, nil
	}
	p.joins = append(p.joins, x)
	p.reachable(alias, &x)
	if x.Software == "bedrock" {
		p.bad(alias, &x, "not_a_server", x.Name+" is a Bedrock server, which cannot run behind a proxy")
	} else if !supportsForwarding(x.Software, x.Version) {
		p.bad(alias, &x, "version_too_old", x.Name+" is too old to run behind a proxy")
	} else if needsMod(x.Software) && x.ProxyID == nil {
		ok, err := s.modAvailable(ctx, q, x.Software, x.Version)
		if err != nil {
			return nil, err
		}
		if !ok {
			p.bad(alias, &x, "no_forwarding_mod", x.Name+" needs a forwarding mod, and none is available for its version")
		}
	}
	if x.HostID != p.proxy.HostID {
		var private bool
		if err := q.QueryRow(ctx, `SELECT private_address IS NOT NULL FROM hosts WHERE id = $1`, x.HostID).Scan(&private); err != nil {
			return nil, err
		}
		if !private {
			p.bad(alias, &x, "no_private_address", "The proxy is on another host, and the host of "+x.Name+" has no private address")
		} else if x.Bind != "private" {
			port, err := backendPort(ctx, q, x.HostID, x.ID)
			if err != nil {
				return nil, err
			}
			if port == nil {
				p.bad(alias, &x, "port_unavailable", "All ports for servers behind a proxy are used on the host of "+x.Name)
			}
		}
	}
	if x.ProxyID != nil {
		if !confirmed {
			p.bad(alias, &x, "move_not_confirmed", x.Name+" leaves its current proxy")
		}
		if !slices.ContainsFunc(p.oldProxies, func(o instance) bool { return o.ID == *x.ProxyID }) {
			old, err := getInstance(ctx, q, *x.ProxyID)
			if err != nil {
				return nil, err
			}
			p.oldProxies = append(p.oldProxies, old)
			p.reachable("", &old)
		}
	}
	return &x, nil
}

func (s *Service) planLeaves(ctx context.Context, q db.Querier, p *plan, current []entry, stays map[string]bool, in assignment) error {
	ports := map[string]bool{} // given out by this change
	for _, e := range current {
		if e.ServerID == nil || stays[*e.ServerID] {
			continue
		}
		x, err := getInstance(ctx, q, *e.ServerID)
		if err != nil {
			return err
		}
		p.leaves = append(p.leaves, x)
		p.reachable(e.Alias, &x)
		to := access{ID: x.ID, Exposure: "proxy_only", Bind: "none"}
		at := slices.IndexFunc(in.Removed, func(r struct {
			ServerID string `json:"server_id"`
			Exposure string `json:"exposure"`
			HostPort *int   `json:"host_port"`
		}) bool {
			return strings.EqualFold(r.ServerID, x.ID)
		})
		switch {
		case at < 0 || in.Removed[at].Exposure == "direct" && in.Removed[at].HostPort == nil:
			p.bad(e.Alias, &x, "exposure_missing", "Choose how players reach "+x.Name+" afterwards")
		case in.Removed[at].Exposure == "direct":
			port := *in.Removed[at].HostPort
			free, err := publicPortFree(ctx, q, x.HostID, port, x.ID)
			if err != nil {
				return err
			}
			if key := fmt.Sprint(x.HostID, port); !free || ports[key] {
				p.bad(e.Alias, &x, "port_unavailable", fmt.Sprintf("Port %d is already used on the host of %s", port, x.Name))
			} else {
				ports[key] = true
			}
			to = access{ID: x.ID, Exposure: "direct", Bind: "public", HostPort: &port}
		}
		p.after = append(p.after, to)
	}
	return nil
}

// view is the ProxyPreview schema. Stopped instances are changed too, but
// they do not restart.
func (p *plan) view() obj {
	restarts, moves := []obj{}, []obj{}
	for _, i := range slices.Concat(p.oldProxies, p.joins, []instance{p.proxy}, p.leaves) {
		if !i.stopped() {
			restarts = append(restarts, obj{"instance_id": i.ID, "name": i.Name, "kind": i.Kind, "players_online": i.PlayersOnline})
		}
	}
	for _, i := range p.joins {
		if i.ProxyID != nil {
			moves = append(moves, obj{"server_id": i.ID, "from_proxy_id": i.ProxyID})
		}
	}
	return obj{"restarts": restarts, "moves": moves, "problems": p.problems}
}

func (s *Service) previewProxyServers(q *httpapi.Request) (any, error) {
	var in assignment
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	// One snapshot for all reads.
	tx, err := s.Pool.BeginTx(q.Context(), pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(context.WithoutCancel(q.Context()))
	p, err := s.plan(q.Context(), tx, q.ID(), in)
	if err != nil {
		return nil, err
	}
	return p.view(), nil
}

// snapshot is what a failed assignment goes back to. It is stored with the
// batch, so it holds no secrets.
type snapshot struct {
	Proxies []proxySnapshot `json:"proxies"`
	Servers []access        `json:"servers"`
	Joined  []string        `json:"joined"` // servers that were behind no proxy
	Left    []string        `json:"left"`
}

type proxySnapshot struct {
	ID      string       `json:"id"`
	Entries []entry      `json:"entries"`
	Forced  []forcedHost `json:"forced_hosts"`
	Applied bool         `json:"applied"` // nothing was waiting for a restart
}

func takeSnapshot(ctx context.Context, q db.Querier, id string) (p proxySnapshot, err error) {
	p.ID = id
	if err = q.QueryRow(ctx, `SELECT forced_hosts, applied_revision = revision FROM proxy_configs WHERE proxy_id = $1`, id).Scan(&p.Forced, &p.Applied); err != nil {
		return p, err
	}
	p.Entries, err = entries(ctx, q, id)
	return p, err
}

func (s *Service) assignProxyServers(q *httpapi.Request) (any, error) {
	var in assignment
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	var out jobs.BatchView
	err := s.write(ctx, func(tx pgx.Tx) error {
		if err := s.lockAssignment(ctx, tx, q.ID(), in); err != nil {
			return err
		}
		p, err := s.plan(ctx, tx, q.ID(), in)
		if err != nil {
			return err
		}
		if len(p.problems) > 0 {
			e := httpapi.Conflict("conflict", p.problems[0].Message)
			e.Details = obj{"problems": p.problems}
			return e
		}
		if !in.ConfirmRestarts {
			return httpapi.Conflict("confirmation_mismatch", "Servers restart, so this needs a confirmation")
		}
		b, err := s.apply(ctx, tx, p, jobs.ByUser(q))
		if err != nil {
			return err
		}
		if err := audit.By(q, audit.Accepted).On("instance", p.proxy.ID, p.proxy.Name).With("batch_id", b.ID).
			With("joined", names(p.joins)).With("left", names(p.leaves)).Write(ctx, tx); err != nil {
			return err
		}
		out, err = s.Runner.BatchView(ctx, tx, b.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, j := range out.Jobs {
		s.changed(*j.InstanceID)
	}
	return out, nil
}

func names(list []instance) []string {
	out := []string{}
	for _, i := range list {
		out = append(out, i.Name)
	}
	return out
}

// lockAssignment locks everything that the change can touch: this proxy, its
// servers, the wanted servers and their proxies. Then it locks their hosts.
func (s *Service) lockAssignment(ctx context.Context, tx pgx.Tx, id string, in assignment) error {
	wanted := []string{}
	for _, b := range in.Backends {
		if b.ServerID != "" {
			wanted = append(wanted, b.ServerID)
		}
	}
	const touched = `SELECT $1::uuid AS id UNION SELECT server_id FROM proxy_backends WHERE proxy_id = $1 AND server_id IS NOT NULL
		UNION SELECT unnest($2::uuid[]) UNION SELECT proxy_id FROM proxy_backends WHERE server_id = ANY($2::uuid[])`
	if _, err := tx.Exec(ctx, `SELECT FROM instances WHERE id IN (`+touched+`) ORDER BY id FOR NO KEY UPDATE`, id, wanted); err != nil {
		return err
	}
	hosts, err := column[string](ctx, tx, `SELECT DISTINCT host_id::text FROM instances WHERE removed_at IS NULL AND id IN (`+touched+`) ORDER BY 1`, id, wanted)
	if err != nil {
		return err
	}
	for _, h := range hosts {
		if err := s.lockHost(ctx, tx, h); err != nil {
			return err
		}
	}
	return nil
}

// apply stores the new setup at once and starts the jobs that bring it to the
// hosts. Each job reads the database, so all of them see the final state.
func (s *Service) apply(ctx context.Context, tx pgx.Tx, p *plan, by jobs.Requester) (jobs.Batch, error) {
	var none jobs.Batch
	before := snapshot{Servers: []access{}, Joined: []string{}, Left: []string{}}
	for _, x := range append(slices.Clone(p.oldProxies), p.proxy) {
		one, err := takeSnapshot(ctx, tx, x.ID)
		if err != nil {
			return none, err
		}
		before.Proxies = append(before.Proxies, one)
	}
	for _, i := range slices.Concat(p.joins, p.leaves) {
		before.Servers = append(before.Servers, i.access())
	}

	var list []jobs.NewJob
	add := func(kind string, i instance) {
		list = append(list, jobs.NewJob{Type: kind, HostID: i.HostID, InstanceID: i.ID, Params: params{WarningSeconds: defaultWarning}})
	}
	for _, old := range p.oldProxies {
		for _, i := range p.joins {
			if same(i.ProxyID, &old.ID) {
				if err := dropBackend(ctx, tx, old.ID, i.ID); err != nil {
					return none, err
				}
			}
		}
		add("configure_proxy", old)
	}
	for _, i := range p.joins {
		to := access{ID: i.ID, Exposure: "proxy_only", Bind: "none"}
		if i.HostID != p.proxy.HostID {
			to.Bind = "private"
			if to.HostPort = i.HostPort; i.Bind != "private" {
				port, err := s.backendAccess(ctx, tx, i.HostID, i.ID)
				if err != nil {
					return none, err
				}
				to.HostPort = port
			}
		}
		if err := to.store(ctx, tx); err != nil {
			return none, err
		}
		if i.ProxyID == nil {
			before.Joined = append(before.Joined, i.ID)
			if needsMod(i.Software) {
				sync, err := s.Mods.Join(ctx, tx, i.ID)
				if err != nil {
					return none, err
				}
				if sync != nil {
					list = append(list, *sync)
				}
			}
		}
		add("configure_instance", i)
	}
	if err := storeEntries(ctx, tx, p.proxy.ID, p.entries); err != nil {
		return none, err
	}
	add("configure_proxy", p.proxy)
	for n, i := range p.leaves {
		before.Left = append(before.Left, i.ID)
		if err := p.after[n].store(ctx, tx); err != nil {
			return none, err
		}
		if needsMod(i.Software) && s.Mods != nil {
			sync, err := s.Mods.Leave(ctx, tx, i.ID)
			if err != nil {
				return none, err
			}
			if sync != nil {
				list = append(list, *sync)
			}
		}
		add("configure_instance", i)
	}
	if _, err := tx.Exec(ctx, `UPDATE proxy_configs SET forced_hosts = $2 WHERE proxy_id = $1`, p.proxy.ID, p.forced); err != nil {
		return none, err
	}
	for _, x := range before.Proxies {
		if _, err := tx.Exec(ctx, `UPDATE proxy_configs SET revision = revision + 1, updated_at = now() WHERE proxy_id = $1`, x.ID); err != nil {
			return none, err
		}
	}
	return s.Runner.StartBatch(ctx, tx, jobs.NewBatch{Kind: jobs.ProxyAssignment, Label: p.proxy.Name, Previous: before, Jobs: list}, by)
}

// rollback undoes a batch that failed.
func (s *Service) rollback(ctx context.Context, tx pgx.Tx, b jobs.Batch, done []jobs.Job) ([]jobs.NewJob, error) {
	if b.Kind == jobs.ChangeVersion {
		return rollbackVersion(b, done)
	}
	if b.Kind == jobs.MoveServer {
		return rollbackMove(b, done)
	}
	if b.Kind == jobs.BedrockPlayers {
		return s.rollbackBedrock(ctx, tx, b, done)
	}
	return s.rollbackProxies(ctx, tx, b, done)
}

// rollbackProxies puts the stored setup back after a failed assignment, and returns
// the jobs that bring it to the hosts, in reverse order. Those on an offline
// host come last, so that they do not hold up the others.
func (s *Service) rollbackProxies(ctx context.Context, tx pgx.Tx, b jobs.Batch, done []jobs.Job) ([]jobs.NewJob, error) {
	var before snapshot
	if err := json.Unmarshal(b.Previous, &before); err != nil {
		return nil, err
	}
	// The servers first lose their entries everywhere, because a server can
	// only be behind one proxy.
	for _, p := range before.Proxies {
		if err := storeEntries(ctx, tx, p.ID, nil); err != nil {
			return nil, err
		}
	}
	for _, a := range before.Servers {
		// A freed port may be needed by another server of the same change.
		if err := (access{ID: a.ID, Exposure: a.Exposure, Bind: "none"}).store(ctx, tx); err != nil {
			return nil, err
		}
	}
	for _, a := range before.Servers {
		if err := a.store(ctx, tx); err != nil {
			return nil, err
		}
	}
	var resend []jobs.NewJob
	resent := map[string]bool{}
	for _, j := range slices.Backward(done) {
		if j.Type == "sync_plugins" {
			continue
		}
		var code string
		if err := tx.QueryRow(ctx, `SELECT coalesce(error_code, '') FROM jobs WHERE id = $1`, j.ID).Scan(&code); err != nil {
			return nil, err
		}
		if !touched(j, code) {
			continue
		}
		resent[*j.InstanceID] = true
		resend = append(resend, jobs.NewJob{Type: j.Type, HostID: j.HostID, InstanceID: *j.InstanceID, Params: params{}})
	}
	for _, p := range before.Proxies {
		if err := storeEntries(ctx, tx, p.ID, p.Entries); err != nil {
			return nil, err
		}
		// The number still goes up, because the content changed twice. A proxy
		// that never got the new list already runs with the old one.
		if _, err := tx.Exec(ctx, `UPDATE proxy_configs SET forced_hosts = $2, revision = revision + 1, updated_at = now(),
			applied_revision = CASE WHEN $3 THEN revision + 1 ELSE applied_revision END WHERE proxy_id = $1`, p.ID, p.Forced, p.Applied && !resent[p.ID]); err != nil {
			return nil, err
		}
	}
	mods, err := s.undoMods(ctx, tx, before)
	if err != nil {
		return nil, err
	}
	var all []jobs.NewJob
	for _, n := range resend {
		// The mod changes with the restart that follows.
		if at := slices.IndexFunc(mods, func(m jobs.NewJob) bool { return m.InstanceID == n.InstanceID }); at >= 0 {
			all = append(all, mods[at])
			mods = slices.Delete(mods, at, at+1)
		}
		all = append(all, n)
	}
	// The other servers did not restart, but a mod may already wait for the
	// next time they do.
	all = append(all, mods...)

	offline, err := column[string](ctx, tx, `SELECT id::text FROM hosts WHERE status <> 'online'`)
	if err != nil {
		return nil, err
	}
	var undo, later []jobs.NewJob
	for _, n := range all {
		if slices.Contains(offline, n.HostID) {
			later = append(later, n)
		} else {
			undo = append(undo, n)
		}
	}
	return append(undo, later...), nil
}

// undoMods takes the mod away from servers that had joined, and gives it back
// to those that had left.
func (s *Service) undoMods(ctx context.Context, tx pgx.Tx, before snapshot) ([]jobs.NewJob, error) {
	if s.Mods == nil {
		return nil, nil
	}
	var out []jobs.NewJob
	for n, id := range slices.Concat(before.Joined, before.Left) {
		mod, err := usesMod(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		if !mod {
			continue
		}
		change := s.Mods.Join
		if n < len(before.Joined) {
			change = s.Mods.Leave
		}
		sync, err := change(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		if sync != nil {
			out = append(out, *sync)
		}
	}
	return out, nil
}

func usesMod(ctx context.Context, q db.Querier, id string) (bool, error) {
	var software string
	err := q.QueryRow(ctx, `SELECT software FROM instances WHERE id = $1`, id).Scan(&software)
	return needsMod(software), err
}

// touched reports whether a finished job can have changed something on its
// host. If that is not known, putting it back once more does no harm.
func touched(j jobs.Job, code string) bool {
	switch j.State {
	case jobs.Succeeded:
		return true
	case jobs.Failed:
		switch code {
		case jobs.CodeHostOffline, jobs.CodeInstanceBusy, "config_rolled_back", "not_found", "invalid_request", "wrong_state":
			return false
		case "stop_timeout": // comes before anything is written, except on a proxy
			return j.Type == "configure_proxy"
		}
		return true
	}
	return false
}

func (s *Service) setProxyAddressHost(q *httpapi.Request) (any, error) {
	var in struct {
		Address string  `json:"address"`
		HostID  *string `json:"host_id"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	var out proxyConfig
	err := s.write(ctx, func(tx pgx.Tx) error {
		i, err := lockInstance(ctx, tx, q.ID())
		if err != nil {
			return err
		}
		if i.Busy {
			return httpapi.Conflict("instance_busy", "Another job is not finished on "+i.Name)
		}
		if in.HostID != nil {
			var x int
			err := tx.QueryRow(ctx, `SELECT 1 FROM hosts WHERE id = $1 AND removed_at IS NULL FOR KEY SHARE`, in.HostID).Scan(&x)
			if db.NotFound(err) {
				return httpapi.NotFound("host")
			}
			if err != nil {
				return err
			}
		}
		tag, err := tx.Exec(ctx, `UPDATE proxy_backends SET host_id = $3 WHERE proxy_id = $1 AND server_id IS NULL AND lower(outside_address) = lower($2)`, i.ID, in.Address, in.HostID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return httpapi.NotFound("outside server with that address")
		}
		if _, err := tx.Exec(ctx, `UPDATE proxy_configs SET revision = revision + 1, updated_at = now() WHERE proxy_id = $1`, i.ID); err != nil {
			return err
		}
		if out, err = s.proxyView(ctx, tx, i.ID); err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).On("instance", i.ID, i.Name).With("address", in.Address).With("host_id", in.HostID).Write(ctx, tx)
	})
	return out, err
}
