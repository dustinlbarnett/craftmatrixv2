// Command api is the control plane's API service. It wires the modules in
// internal/ together. See README.md for its settings.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"craftmatrix/internal/alerts"
	"craftmatrix/internal/hosts"
	"craftmatrix/internal/hosts/tunnel"
	"craftmatrix/internal/identity"
	"craftmatrix/internal/imports"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/observe"
	"craftmatrix/internal/observe/logstore"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/events"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/platform/secrets"
	"craftmatrix/internal/plugins"
	"craftmatrix/internal/updates"
)

// version is set by the build with -ldflags "-X main.version=1.2.3".
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		slog.Error("the API stopped", "error", err)
		os.Exit(1)
	}
}

func setting(name, fallback string) string {
	if v := os.Getenv("CRAFTMATRIX_" + name); v != "" {
		return v
	}
	return fallback
}

func run(ctx context.Context) error {
	dataDir := setting("DATA_DIR", "/var/lib/craftmatrix")
	ownLogs, err := logstore.Open(logstore.Options{Dir: filepath.Join(dataDir, "logs")})
	if err != nil {
		return err
	}
	ownLog := logstore.NewTee(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(slog.New(ownLog))
	logCtx, endLog := context.WithCancel(context.Background())
	var logging sync.WaitGroup
	logging.Go(func() { ownLog.Run(logCtx, ownLogs.Set(observe.ControlPlane)) })
	defer func() { endLog(); logging.Wait() }() // after everything that could log
	var proxies []netip.Prefix
	for s := range strings.FieldsSeq(strings.ReplaceAll(setting("TRUSTED_PROXIES", ""), ",", " ")) {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return fmt.Errorf("CRAFTMATRIX_TRUSTED_PROXIES: %w", err)
		}
		proxies = append(proxies, p)
	}

	box, err := secrets.Open(filepath.Join(dataDir, "secret.key"))
	if err != nil {
		return err
	}
	ca, err := hosts.OpenCA(filepath.Join(dataDir, "ca.pem"))
	if err != nil {
		return err
	}
	url := setting("DATABASE_URL", "")
	if url == "" {
		return errors.New("set CRAFTMATRIX_DATABASE_URL")
	}
	pool, err := db.Open(ctx, url)
	if err != nil {
		return err
	}
	defer pool.Close()

	hub := events.NewHub()
	accounts, err := identity.New(ctx, identity.Config{Pool: pool, Box: box, InsecureCookie: setting("INSECURE_COOKIE", "") == "true"})
	if err != nil {
		return err
	}
	wireguard, err := strconv.ParseUint(setting("WIREGUARD_PORT", strconv.Itoa(tunnel.Port)), 10, 16)
	if err != nil {
		return fmt.Errorf("CRAFTMATRIX_WIREGUARD_PORT: %w", err)
	}
	inventory, err := hosts.New(hosts.Config{Pool: pool, Box: box, CA: ca, Hub: hub, Version: version, WireguardPort: int(wireguard),
		PublicURL: setting("INSTALL_URL", setting("PUBLIC_URL", "")), Install: os.DirFS(setting("INSTALL_DIR", "/usr/share/craftmatrix/install"))})
	if err != nil {
		return err
	}
	runner, err := jobs.New(jobs.Config{Pool: pool, Hub: hub, Agents: inventory, Auth: accounts})
	if err != nil {
		return err
	}
	uploads := imports.New(imports.Config{Pool: pool, Hub: hub, Agents: inventory,
		AgentOutdated: func(v *string) bool { return hosts.Outdated(v, version) }})
	inventory.OnRemove(runner.HostRemoved)
	inventory.OnRemove(uploads.HostRemoved)
	inventory.OnOnline(runner.HostOnline)
	addons, err := plugins.New(plugins.Config{Pool: pool, Box: box, Hub: hub, Runner: runner, Agents: inventory,
		Dir: filepath.Join(dataDir, "plugins"), UserAgent: "CraftMatrix/" + version, PlayerURL: setting("INSTALL_URL", setting("PUBLIC_URL", ""))})
	if err != nil {
		return err
	}
	news := updates.New(updates.Config{Pool: pool, Hub: hub, Agents: inventory, Plugins: addons, Version: version, UserAgent: "CraftMatrix/" + version})
	servers := lifecycle.New(lifecycle.Config{Pool: pool, Box: box, Hub: hub, Runner: runner, Agents: inventory,
		ImportDone: uploads.ImportDone, Mods: addons, Plugins: addons, Started: addons.Started, Versions: news, Modpacks: addons, Addons: addons,
		AgentOutdated: func(v *string) bool { return hosts.Outdated(v, version) }})
	addons.Servers = servers
	uploads.Deployer = importDeployer{servers}
	uploads.Worlds = addons
	addons.Settings = servers
	inventory.OnRemove(servers.HostRemoved)
	inventory.Observe(servers.Observe)
	inventory.Observe(addons.Observe)
	monitoring := observe.New(observe.Config{Pool: pool, Hub: hub, Agents: inventory, Auth: accounts, Own: ownLogs})
	inventory.OnRemove(monitoring.HostRemoved)
	inventory.OnOnline(monitoring.HostOnline)

	alerting, err := alerts.New(ctx, alerts.Config{Pool: pool, Box: box, Hub: hub, ConsoleURL: setting("PUBLIC_URL", ""), UserAgent: "CraftMatrix/" + version})
	if err != nil {
		return err
	}

	api, err := httpapi.New(httpapi.Config{Auth: accounts, TrustedProxies: proxies})
	if err != nil {
		return err
	}
	api.Handle(accounts.Handlers())
	api.Handle(inventory.Handlers())
	api.Handle(runner.Handlers())
	api.Handle(servers.Handlers())
	api.Handle(addons.Handlers())
	api.Handle(uploads.Handlers())
	api.Handle(monitoring.Handlers())
	api.Handle(news.Handlers())
	api.Handle(alerting.Handlers())
	for _, streams := range []map[string]httpapi.Stream{inventory.Streams(), runner.Streams(), servers.Streams(), addons.Streams(), uploads.Streams(), monitoring.Streams()} {
		for op, h := range streams {
			api.HandleStream(op, h)
		}
	}
	for _, scopes := range []map[string]httpapi.Scope{inventory.Scopes(), runner.Scopes(), servers.Scopes()} {
		api.Scopes(scopes)
	}
	handler, err := api.Build()
	if err != nil {
		return err
	}

	// If one part fails, all of them stop.
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var parts sync.WaitGroup
	parts.Go(func() { hub.Run(ctx) })
	parts.Go(func() { accounts.Run(ctx) })
	parts.Go(func() { inventory.Run(ctx) })
	parts.Go(func() { uploads.Run(ctx) })
	parts.Go(func() { servers.Run(ctx) })
	parts.Go(func() { addons.Run(ctx) })
	parts.Go(func() { monitoring.Run(ctx) })
	parts.Go(func() { news.Run(ctx) })
	parts.Go(func() { alerting.Run(ctx) })
	parts.Go(func() {
		if err := runner.Run(ctx); err != nil {
			stop(err)
		}
	})
	srv := &http.Server{
		Addr: setting("LISTEN", ":8080"), Handler: handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
		BaseContext: func(net.Listener) context.Context { return ctx }, // ends open event streams
	}
	parts.Go(func() {
		slog.Info("the API is ready", "address", srv.Addr, "version", version)
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			stop(err)
		}
	})
	<-ctx.Done()
	slog.Info("stopping")
	end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	srv.Shutdown(end)
	parts.Wait()
	if err := context.Cause(ctx); !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}
