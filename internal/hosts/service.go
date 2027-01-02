// Package hosts is the first half of module M2: hosts, their enrollment and
// certificates, and what they report. See README.md.
package hosts

import (
	"context"
	"errors"
	"io/fs"
	"net/url"
	"strings"
	"sync"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/hosts/tunnel"
	"craftmatrix/internal/platform/events"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/platform/secrets"
	"craftmatrix/pkg/enroll"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Config struct {
	Pool *pgxpool.Pool
	Box  *secrets.Box
	CA   *enroll.CA
	Hub  *events.Hub

	// PublicURL is where hosts download the installer, such as https://panel.example.
	// Plain HTTP is fine, because the install command has the checksum.
	PublicURL string
	// WireguardListen is the UDP port for hosts behind a firewall, and
	// WireguardPort the one that they see from outside. Zero uses tunnel.Port.
	WireguardListen, WireguardPort int
	// Version of the control plane, compared with the agents.
	Version string
	// Install holds the files of downloadInstallFile.
	Install fs.FS

	// Timing. Zero uses the values of the agent protocol.
	PollEvery    time.Duration // 10 seconds
	EnrollEvery  time.Duration // 5 seconds
	OfflineAfter time.Duration // 30 seconds
	RenewBefore  time.Duration // 30 days
}

// Report is what a host just told us. It is passed to the observers.
type Report struct {
	HostID string
	Status *agentapi.Status
}

// RemoveHook runs inside the transaction that removes a host. abandon is true
// if an Admin confirmed that its volumes may be left behind. after, if not nil,
// runs once the transaction is committed.
type RemoveHook func(ctx context.Context, tx pgx.Tx, hostID string, abandon bool) (after func(), err error)

type Service struct {
	Config
	conns   connections
	tunnel  *tunnel.Tunnel
	syncing sync.Mutex
	install map[string]string // file name to SHA-256
	started time.Time

	observers []func(ctx context.Context, tx pgx.Tx, r Report) error
	online    []func(ctx context.Context, hostID string)
	remove    []RemoveHook

	mu       sync.Mutex
	running  bool
	ctx      context.Context // of Run
	wg       sync.WaitGroup
	polls    map[string]*poll
	enrolls  map[string]*sync.Mutex
	renewed  map[string]time.Time // last try
	lastTick time.Time            // of the enrollment loop
}

func New(cfg Config) (*Service, error) {
	set := func(d *time.Duration, v time.Duration) {
		if *d == 0 {
			*d = v
		}
	}
	set(&cfg.PollEvery, 10*time.Second)
	set(&cfg.EnrollEvery, 5*time.Second)
	set(&cfg.OfflineAfter, 30*time.Second)
	set(&cfg.RenewBefore, 30*24*time.Hour)
	if cfg.WireguardListen == 0 {
		cfg.WireguardListen = tunnel.Port
	}
	if cfg.WireguardPort == 0 {
		cfg.WireguardPort = tunnel.Port
	}
	cfg.PublicURL = strings.TrimSuffix(cfg.PublicURL, "/")
	// The URL ends up in a command that an Admin runs as root.
	u, err := url.Parse(cfg.PublicURL)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || !hostPattern.MatchString(u.Host) || u.Path != "" || u.RawQuery != "" || u.User != nil {
		return nil, errors.New("the public URL must look like https://panel.example")
	}
	s := &Service{Config: cfg, started: time.Now(), polls: map[string]*poll{}, enrolls: map[string]*sync.Mutex{}, renewed: map[string]time.Time{}}
	key, err := cfg.CA.WireGuardKey()
	if err != nil {
		return nil, err
	}
	s.tunnel = tunnel.New(key, uint16(cfg.WireguardListen))
	s.conns = connections{pool: cfg.Pool, ca: cfg.CA, tunnel: s.tunnel, clients: map[string]*connection{}}
	if s.install, err = hashInstallFiles(cfg.Install); err != nil {
		return nil, err
	}
	cfg.Hub.Register("host", "viewer", func(ctx context.Context, id string) (any, error) {
		h, err := s.view(ctx, cfg.Pool, id)
		var gone *httpapi.Error
		if errors.As(err, &gone) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rows, err := cfg.Pool.Query(ctx, `SELECT id::text FROM instances WHERE host_id = $1 AND removed_at IS NULL`, id)
		if err != nil {
			return nil, err
		}
		servers, err := pgx.CollectRows(rows, pgx.RowTo[string])
		return hostEvent{h, servers}, err
	})
	return s, nil
}

// Observe adds a function that stores more of a host's report, in the same
// transaction. Call it before Run.
func (s *Service) Observe(f func(ctx context.Context, tx pgx.Tx, r Report) error) {
	s.observers = append(s.observers, f)
}

// OnOnline adds a function that runs each time a host becomes reachable,
// including after its enrollment. Call it before Run.
func (s *Service) OnOnline(f func(ctx context.Context, hostID string)) {
	s.online = append(s.online, f)
}

// OnRemove adds a function that may refuse or clean up when a host is removed.
func (s *Service) OnRemove(f RemoveHook) { s.remove = append(s.remove, f) }

// Client returns the connection to a host's agent.
func (s *Service) Client(ctx context.Context, hostID string) (*agentapi.Client, error) {
	c, err := s.conns.get(ctx, hostID)
	if err != nil {
		return nil, err
	}
	return c.Client, nil
}

// Handlers returns the operations of this package.
func (s *Service) Handlers() map[string]httpapi.Handler {
	return map[string]httpapi.Handler{
		"listHosts":               s.listHosts,
		"createHost":              s.createHost,
		"getHost":                 s.getHost,
		"updateHost":              s.updateHost,
		"deleteHost":              s.deleteHost,
		"renewEnrollmentToken":    s.renewEnrollmentToken,
		"enrollHost":              s.enrollHost,
		"getInstallCommand":       s.getInstallCommand,
		"updateAgent":             s.updateAgent,
		"getWireguardSettings":    s.getWireguardSettings,
		"updateWireguardSettings": s.updateWireguardSettings,
		"registerWireguardKey":    s.registerWireguardKey,
	}
}

// Streams returns the operations that do not answer with JSON.
func (s *Service) Streams() map[string]httpapi.Stream {
	return map[string]httpapi.Stream{"downloadInstallFile": s.downloadInstallFile}
}

// Run enrolls and watches hosts until ctx ends, and returns once all of its
// work has stopped.
func (s *Service) Run(ctx context.Context) {
	s.mu.Lock()
	s.running, s.ctx = true, ctx
	s.mu.Unlock()
	s.syncTunnel(ctx)
	defer s.tunnel.Close()
	var loops sync.WaitGroup
	loops.Go(func() { every(ctx, s.PollEvery, s.pollAll) })
	loops.Go(func() { every(ctx, s.EnrollEvery, s.enrollAll) })
	<-ctx.Done()
	loops.Wait()
	s.mu.Lock()
	s.running = false
	s.mu.Unlock()
	s.wg.Wait()
}

// background runs f until it ends or the service stops.
func (s *Service) background(f func(ctx context.Context)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		s.wg.Go(func() { f(s.ctx) })
	}
}

func every(ctx context.Context, d time.Duration, f func(context.Context)) {
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		f(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
