package lifecycle

import (
	"context"
	"net/netip"
	"regexp"

	"craftmatrix/internal/bedrock"
	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"
)

// What the first template for Bedrock has. Migration 0013 has the same.
const (
	bedrockImage    = "docker.io/itzg/minecraft-bedrock-server:latest"
	bedrockMemoryMB = 2048
)

// checkBedrock refuses settings that only Java servers have.
func checkBedrock(s Settings) error {
	switch {
	case s.PVP != nil || s.Hardcore != nil:
		return httpapi.Invalid("A Bedrock server has no setting for PvP or hardcore")
	case s.Gamemode != nil && *s.Gamemode == "spectator":
		return httpapi.Invalid("A Bedrock server cannot start players in spectator mode")
	case s.ViewDistance != nil && *s.ViewDistance < bedrock.MinViewDistance:
		return httpapi.Invalid("The view distance of a Bedrock server is at least 5")
	}
	if s.PlayerAddress != nil {
		if a, err := netip.ParseAddr(*s.PlayerAddress); err != nil || a.Zone() != "" || a.IsUnspecified() || a.IsMulticast() {
			return httpapi.Invalid("The address for players has to be an IP address, such as 203.0.113.7. The game does not accept a name here")
		}
	}
	for name, value := range s.Properties {
		if why := bedrock.CheckProperty(name, value); why != "" {
			return locked(name, "cannot be set: "+why)
		}
	}
	return nil
}

// checkBedrock refuses what a new Bedrock server cannot have, and fills in the
// version.
func (t *template) checkBedrock(in creation) error {
	if t.Version == nil {
		t.Version = in.newest
	}
	switch {
	case t.Version == nil:
		return httpapi.Conflict("source_unavailable", "Nobody knows the newest Bedrock version right now. Try again later, or write a version into the template")
	case in.source == "imported":
		return httpapi.Conflict("unsupported_software", "Worlds and servers cannot be imported into a Bedrock server yet")
	case in.Proxy != nil || in.Exposure != "direct":
		return httpapi.Conflict("unsupported_software", "A Bedrock server cannot be behind a proxy, so players have to reach it directly")
	case len(in.params.Operators) > 0:
		return httpapi.Invalid("A Bedrock player has to join once before they can become an operator")
	}
	return nil
}

// newestFor looks up the version for a template that leaves it open. Creating
// the server reports a missing template.
func (s *Service) newestFor(ctx context.Context, templateID string) (*string, error) {
	var open bool
	err := s.Pool.QueryRow(ctx, `SELECT software = 'bedrock' AND minecraft_version IS NULL FROM templates WHERE id = $1`, templateID).Scan(&open)
	if db.NotFound(err) || err == nil && (!open || s.Versions == nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	version, err := s.Versions.Newest(ctx)
	return &version, err
}

// requireAgent refuses a host whose agent is too old for something about
// Bedrock servers. It cannot tell exactly, so it asks for the current one.
func (s *Service) requireAgent(ctx context.Context, q db.Querier, hostID, what string) error {
	var version *string
	if err := q.QueryRow(ctx, `SELECT agent_version FROM hosts WHERE id = $1`, hostID).Scan(&version); err != nil {
		return err
	}
	if s.AgentOutdated != nil && s.AgentOutdated(version) {
		return httpapi.Conflict("agent_outdated", "The agent on this host has to be updated before it can "+what+". Do that on the host's page")
	}
	return nil
}

// shownAddress is the address of a host h, or nothing if it is behind a
// firewall and only has the one in the WireGuard network, which no player has.
const shownAddress = `CASE WHEN h.behind_firewall AND h.agent_address = host(h.private_address) THEN '' ELSE h.agent_address END`

// playerAddress is the address of a host as its admin wrote it, if it is one
// that players could use too. Otherwise the host itself knows best.
func playerAddress(ctx context.Context, q db.Querier, hostID string) (*string, error) {
	var address string
	if err := q.QueryRow(ctx, `SELECT `+shownAddress+` FROM hosts h WHERE h.id = $1`, hostID).Scan(&address); err != nil {
		return nil, err
	}
	if a, err := netip.ParseAddr(address); err != nil || a.IsLoopback() || a.Zone() != "" {
		return nil, nil
	}
	return &address, nil
}

// javaName is stricter than the contract, which also covers Bedrock.
var javaName = regexp.MustCompile(`^[A-Za-z0-9_]{3,16}$`)

func checkPlayer(software string, c playerChange) error {
	if software != "bedrock" {
		if !javaName.MatchString(c.Name) {
			return httpapi.Invalid("A player name has 3 to 16 letters, digits and underscores")
		}
		return nil
	}
	if !bedrock.IsGamertag(c.Name) {
		return httpapi.Invalid("This is not a gamertag")
	}
	if c.Action == "ban" || c.Action == "unban" {
		return httpapi.Conflict("unsupported_software", "Bedrock servers have no bans. Turn on the allowlist to choose who can join")
	}
	return nil
}

// getFriendAccount asks the host for the account that shows a server to
// consoles. Nothing about it is stored here.
func (s *Service) getFriendAccount(q *httpapi.Request) (any, error) {
	return s.friendAccount(q, "GET", nil)
}

func (s *Service) renewFriendAccount(q *httpapi.Request) (any, error) {
	var in struct {
		Forget bool `json:"forget"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	out, err := s.friendAccount(q, "POST", in)
	if err != nil {
		return nil, err
	}
	i, err := getInstance(q.Context(), s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	return out, audit.By(q, audit.Succeeded).On("instance", i.ID, i.Name).With("forget", in.Forget).Write(context.WithoutCancel(q.Context()), s.Pool)
}

func (s *Service) friendAccount(q *httpapi.Request, method string, body any) (any, error) {
	i, err := getInstance(q.Context(), s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	if i.Software != "bedrock" {
		return nil, httpapi.Conflict("wrong_state", "Only Bedrock servers can be shown to friends")
	}
	_, out, err := s.ask(q, method, "/friend-account", body)
	return out, err
}
