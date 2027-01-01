package lifecycle

import (
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// newProxy is a proxy that is made together with the first server behind it,
// and lets players of both editions join.
type newProxy struct {
	Name       string        `json:"name"`
	TemplateID string        `json:"template_id"`
	HostPort   int           `json:"host_port"`
	Bedrock    bedrockAccess `json:"bedrock"`
	LANVisible bool          `json:"lan_visible"`
}

// prepareProxy sends the plugins for Bedrock players to the host. That takes a
// while, so it looks first for what the transaction would refuse.
func (s *Service) prepareProxy(q *httpapi.Request, server creation, n newProxy) (AddPlugins, error) {
	ctx := q.Context()
	if err := n.Bedrock.check(); err != nil {
		return nil, err
	}
	switch {
	case s.Plugins == nil || s.Mods == nil:
		return nil, httpapi.Conflict("source_unavailable", "The plugins for Bedrock players cannot be installed here")
	case server.Exposure != "proxy_only":
		return nil, httpapi.Conflict("wrong_state", "A server behind a proxy cannot have direct access too")
	case !server.EULAAccepted:
		return nil, httpapi.Conflict("eula_not_accepted", "Accept the Minecraft EULA first")
	case reserved(server.Name):
		return nil, httpapi.Conflict("name_taken", "Velocity uses the name try itself. Choose another name for the server")
	case n.Name == server.Name:
		return nil, httpapi.Conflict("name_taken", "The proxy needs another name than the server")
	}
	t, err := getTemplate(ctx, s.Pool, n.TemplateID)
	if err != nil {
		return nil, err
	}
	first, err := getTemplate(ctx, s.Pool, server.TemplateID)
	if err != nil {
		return nil, err
	}
	if t.Kind != "proxy" || first.Kind != "server" {
		return nil, httpapi.Conflict("wrong_state", "This needs the template of a server, and that of a proxy")
	}
	memory := first.MemoryMB
	if server.MemoryMB != nil {
		memory = *server.MemoryMB
	}
	if err := s.write(ctx, func(tx pgx.Tx) error {
		if err := s.lockHost(ctx, tx, server.hostID); err != nil {
			return err
		}
		if err := s.requireAgent(ctx, tx, server.hostID, "start a proxy for Bedrock players"); err != nil {
			return err
		}
		if err := n.Bedrock.portFree(ctx, tx, instance{HostID: server.hostID, HostPort: &n.HostPort}); err != nil {
			return err
		}
		return s.requireRoom(ctx, tx, server.hostID, need{MemoryMB: memory + n.memory(t), HostPort: &n.HostPort})
	}); err != nil {
		return nil, err
	}
	return s.Plugins.PrepareNewProxy(ctx, server.hostID, n.Bedrock.ConsolePlayers, q.User.ID)
}

func (n newProxy) memory(t template) int { return max(t.MemoryMB, geyserMemoryMB) }

// createWithProxy makes a proxy, and the server as the first one behind it.
// The proxy starts first, because the server joins its network. If the server
// then fails, the proxy stays for another try.
func (s *Service) createWithProxy(q *httpapi.Request, tx pgx.Tx, server creation, n newProxy, plugins AddPlugins) (out Accepted, err error) {
	ctx := q.Context()
	t, err := getTemplate(ctx, tx, n.TemplateID)
	if err != nil {
		return out, err
	}
	// In their list, players see what the proxy says and not the server.
	settings := t.Settings
	if own := server.Settings; own != nil {
		if own.MOTD != nil {
			settings.MOTD = own.MOTD
		}
		if own.MaxPlayers != nil {
			settings.MaxPlayers = own.MaxPlayers
		}
	}
	settings.LANVisible = nil
	if n.LANVisible {
		settings.LANVisible = new(true)
	}
	proxy, err := s.insert(q, tx, creation{hostID: server.hostID, source: "new", CreateBody: CreateBody{Name: n.Name, TemplateID: t.ID,
		Exposure: "direct", HostPort: &n.HostPort, MemoryMB: new(n.memory(t)), Settings: &settings}})
	if err != nil {
		return out, err
	}
	x, err := getInstance(ctx, tx, proxy.id)
	if err != nil {
		return out, err
	}
	if err := n.Bedrock.portFree(ctx, tx, x); err != nil {
		return out, err
	}
	if err := n.Bedrock.store(ctx, tx, x.ID); err != nil {
		return out, err
	}
	if err := plugins(ctx, tx, *x.VolumeID); err != nil {
		return out, err
	}

	server.proxy = &x
	server.params.Join = &join{ProxyID: x.ID, Alias: server.Name, Landing: true}
	first, err := s.insert(q, tx, server)
	if err != nil {
		return out, err
	}
	b, err := s.Runner.StartBatch(ctx, tx, jobs.NewBatch{Kind: jobs.DeployWithProxy, Label: server.Name, Jobs: []jobs.NewJob{
		proxy.job, first.job, {Type: "configure_proxy", HostID: x.HostID, InstanceID: x.ID, Params: params{}},
	}}, jobs.ByUser(q))
	if err != nil {
		return out, err
	}
	// The job is that of the server, which comes last.
	if err := s.fillBatch(ctx, tx, &out, b.ID, first.job.Type); err != nil {
		return out, err
	}
	if err := proxy.event.With("bedrock", n.Bedrock).With("batch_id", b.ID).Write(ctx, tx); err != nil {
		return out, err
	}
	if err := first.event.With("batch_id", b.ID).Write(ctx, tx); err != nil {
		return out, err
	}
	out.Instance, err = s.instanceView(ctx, tx, first.id)
	return out, err
}
