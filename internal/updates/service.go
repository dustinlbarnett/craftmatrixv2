// Package updates is module M11: it finds out which server software, plugins
// and versions of CraftMatrix are out of date. See README.md.
package updates

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/url"
	"slices"
	"sync"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/events"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Plugins finds updates of plugins and of modpacks. M9 implements it.
type Plugins interface {
	Updates(ctx context.Context, instanceID string) (count int, silent []string, err error)
	// ModpackUpdate returns nil if there is nothing newer, or no modpack.
	// silent is the site if it did not answer.
	ModpackUpdate(ctx context.Context, instanceID string) (newest *lifecycle.PluginUpdate, silent string, err error)
}

type Config struct {
	Pool    *pgxpool.Pool
	Hub     *events.Hub
	Agents  jobs.Agents
	Plugins Plugins
	// Version is that of the control plane.
	Version   string
	UserAgent string
	// These have good defaults and are only set by tests.
	Sites      Sites
	FirstAfter time.Duration
	Every      time.Duration
	Tick       time.Duration
}

type Service struct {
	Config
	sites *sites
	now   chan struct{} // asks Run for a full check

	mu       sync.Mutex
	checking bool
	checked  *time.Time
	own      string              // newest version of the control plane
	silent   map[string]bool     // sites that did not answer at the last check
	stable   map[string]string   // software: its newest stable version
	newest   map[target]build    // what a restart would install
	found    map[string]findings // by instance
}

// target is a version of the game for a kind of server.
type target struct{ Software, Version string }

type findings struct {
	installed *build
	plugins   int
	pack      *lifecycle.PluginUpdate
	packOf    string // the version that the server had then
	// again is true if the host did not answer.
	again bool
}

var _ lifecycle.Versions = (*Service)(nil)

func New(cfg Config) *Service {
	if cfg.Sites == (Sites{}) {
		cfg.Sites = RealSites
	}
	if cfg.FirstAfter == 0 {
		cfg.FirstAfter = 20 * time.Second // the hosts connect first
	}
	if cfg.Every == 0 {
		cfg.Every = 6 * time.Hour
	}
	if cfg.Tick == 0 {
		cfg.Tick = 15 * time.Second
	}
	s := &Service{Config: cfg, sites: newSites(cfg.Sites, cfg.UserAgent), now: make(chan struct{}, 1),
		silent: map[string]bool{}, stable: map[string]string{}, newest: map[target]build{}, found: map[string]findings{}}
	cfg.Hub.Register("updates", "viewer", func(ctx context.Context, _ string) (any, error) { return s.view(ctx) })
	return s
}

func (s *Service) Handlers() map[string]httpapi.Handler {
	return map[string]httpapi.Handler{
		"listInstanceVersions": s.listInstanceVersions,
		"listUpdates":          s.listUpdates,
		"checkUpdates":         s.checkUpdates,
	}
}

// ---------------------------------------------------------------- versions

func (s *Service) Has(ctx context.Context, software, version string) (bool, error) {
	all, err := s.sites.releases(ctx, software, "")
	return slices.ContainsFunc(all, func(r release) bool { return r.Version == version }), err
}

func (s *Service) Newest(ctx context.Context) (string, error) { return s.sites.bedrock(ctx) }

func (s *Service) Java(ctx context.Context, version string) (int, error) {
	return s.sites.java(ctx, version)
}

func (s *Service) listInstanceVersions(q *httpapi.Request) (any, error) {
	var software string
	var version *string
	var pack bool // it only works with its own version
	err := s.Pool.QueryRow(q.Context(), `SELECT software, minecraft_version, EXISTS (SELECT FROM volume_modpacks p WHERE p.volume_id = i.volume_id)
		FROM instances i WHERE id = $1`, q.ID()).Scan(&software, &version, &pack)
	if db.NotFound(err) {
		return nil, httpapi.NotFound("server or proxy")
	}
	list := httpapi.List[release]{Items: []release{}}
	if err != nil || version == nil || pack {
		return list, err
	}
	all, err := s.sites.releases(q.Context(), software, *version)
	list.Items = append(list.Items, all...)
	return list, err
}

// ---------------------------------------------------------------- the list

type view struct {
	CheckedAt    *time.Time     `json:"checked_at"`
	Checking     bool           `json:"checking"`
	Unavailable  []string       `json:"unavailable"`
	ControlPlane ownView        `json:"control_plane"`
	Instances    []instanceView `json:"instances"`
}

// ForServers leaves out the servers that somebody may not see.
func (v view) ForServers(may func(string) bool) any {
	v.Instances = slices.DeleteFunc(slices.Clone(v.Instances), func(i instanceView) bool { return !may(i.ID) })
	return v
}

func (s *Service) listUpdates(q *httpapi.Request) (any, error) {
	v, err := s.view(q.Context())
	if servers := q.Servers(); err == nil && servers != nil {
		return v.ForServers(func(id string) bool { return slices.Contains(servers, id) }), nil
	}
	return v, err
}

type ownView struct {
	Version string  `json:"version"`
	Latest  *string `json:"latest"`
}

type instanceView struct {
	ID       string        `json:"instance_id"`
	Version  *string       `json:"minecraft_version"`
	Software *softwareView `json:"software"`
	Plugins  int           `json:"plugins"`
	// Modpack is its newest version.
	Modpack *lifecycle.PluginUpdate `json:"modpack"`
}

type softwareView struct {
	Current string `json:"current"`
	Latest  string `json:"latest"`
}

type instance struct {
	ID, HostID, Software string
	Version              *string
	Online               bool
	Pack                 string // the version of its modpack, which fixes its others. Empty without one
}

func (s *Service) instances(ctx context.Context) ([]instance, error) {
	rows, err := s.Pool.Query(ctx, `SELECT i.id, i.host_id, i.software, i.minecraft_version, h.status = 'online',
		coalesce((SELECT version_id FROM volume_modpacks p WHERE p.volume_id = i.volume_id), '') FROM instances i
		JOIN hosts h ON h.id = i.host_id WHERE i.volume_id IS NOT NULL ORDER BY lower(i.name), i.id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[instance])
}

func (i instance) version() string {
	if i.Version == nil {
		return ""
	}
	return *i.Version
}

// view compares what the last check found with what runs now. So a server that
// has just been updated is no longer listed.
func (s *Service) view(ctx context.Context) (view, error) {
	list, err := s.instances(ctx)
	if err != nil {
		return view{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := view{CheckedAt: s.checked, Checking: s.checking, Unavailable: slices.Sorted(maps.Keys(s.silent)),
		ControlPlane: ownView{Version: s.Version}, Instances: []instanceView{}}
	if out.Unavailable == nil {
		out.Unavailable = []string{}
	}
	if newerThan(s.own, s.Version) {
		own := s.own // the answer is read after the lock is gone
		out.ControlPlane.Latest = &own
	}
	for _, i := range list {
		f, version := s.found[i.ID], i.version()
		v := instanceView{ID: i.ID, Plugins: f.plugins}
		if newest := s.stable[i.Software]; version != "" && newest != "" && i.Pack == "" && lifecycle.CompareVersions(newest, version) > 0 {
			v.Version = &newest
		}
		newest, known := s.newest[target{i.Software, version}]
		// A server whose version was changed since is checked again soon.
		if has := f.installed; known && i.Pack == "" && has != nil && has.before(newest) && (version == "" || has.Version == version) {
			v.Software = &softwareView{has.label(i.Software), newest.label(i.Software)}
		}
		if i.Pack != "" && f.packOf == i.Pack {
			v.Modpack = f.pack
		}
		if v.Version != nil || v.Software != nil || v.Plugins > 0 || v.Modpack != nil {
			out.Instances = append(out.Instances, v)
		}
	}
	return out, nil
}

func (s *Service) checkUpdates(q *httpapi.Request) (any, error) {
	s.mu.Lock()
	s.checking = true
	s.mu.Unlock()
	select {
	case s.now <- struct{}{}:
	default: // one is waiting already
	}
	s.changed()
	return s.view(q.Context())
}

func (s *Service) changed() { s.Hub.Changed("updates", "") }

// ---------------------------------------------------------------- checking

// Run checks everything now and then, and single servers after they started.
func (s *Service) Run(ctx context.Context) {
	full, tick := time.NewTimer(s.FirstAfter), time.NewTicker(s.Tick)
	defer full.Stop()
	defer tick.Stop()
	since := time.Now()
	for {
		var err error
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			at := time.Now()
			if err = s.checkStarted(ctx, since); err == nil {
				since = at.Add(-5 * time.Second) // the end of a job shows a moment later
			}
		case <-full.C:
			err = s.checkAll(ctx)
			full.Reset(s.Every)
		case <-s.now:
			err = s.checkAll(ctx)
			full.Reset(s.Every)
		}
		if err != nil && ctx.Err() == nil {
			slog.Error("checking for updates", "error", err)
		}
	}
}

func (s *Service) checkAll(ctx context.Context) error {
	s.mu.Lock()
	s.checking = true
	s.mu.Unlock()
	s.changed()
	defer func() {
		s.mu.Lock()
		s.checking = false
		s.mu.Unlock()
		s.changed()
	}()
	s.sites.forget()
	list, err := s.instances(ctx)
	if err != nil {
		return err
	}
	silent := map[string]bool{}
	own := ""
	if newerThan(s.Version, "0.0.0") { // not a build from somebody's own source
		if own, err = s.sites.ownLatest(ctx, s.Version); err != nil && !errors.Is(err, errMissing) {
			slog.Warn("reading the newest version of CraftMatrix", "error", err)
			silent["CraftMatrix"] = true
		}
	}
	stable := map[string]string{}
	for _, i := range list {
		if _, done := stable[i.Software]; done || i.Version == nil {
			continue
		}
		stable[i.Software] = ""
		// Only versions that are newer than the oldest one in use matter.
		after := i.version()
		for _, other := range list {
			if other.Software == i.Software && lifecycle.CompareVersions(other.version(), after) < 0 {
				after = other.version()
			}
		}
		all, err := s.sites.releases(ctx, i.Software, after)
		if err != nil {
			silent[siteOf(i.Software)] = true
			continue
		}
		if at := slices.IndexFunc(all, func(r release) bool { return r.Stable }); at >= 0 {
			stable[i.Software] = all[at].Version
		}
	}
	found := s.check(ctx, list, silent)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	at := time.Now().UTC()
	s.checked, s.silent, s.found = &at, silent, found
	for software, version := range stable {
		// An answer that is missing now does not make the old one wrong.
		if !silent[siteOf(software)] {
			s.stable[software] = version
		}
	}
	if !silent["CraftMatrix"] {
		s.own = own
	}
	return nil
}

// check looks at some servers. It adds to silent which sites did not answer.
func (s *Service) check(ctx context.Context, list []instance, silent map[string]bool) map[string]findings {
	out := map[string]findings{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, i := range list {
		s.mu.Lock()
		f := s.found[i.ID]
		s.mu.Unlock()
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			missing := []string{}
			f.again = true
			if i.Online {
				if has, err := s.installed(ctx, i); err == nil {
					f.installed, f.again = has, false
				} else {
					slog.Info("reading what is installed on a server", "instance", i.ID, "error", err)
				}
			}
			newest, ok, err := s.sites.newest(ctx, i.Software, i.version())
			if err != nil {
				missing = append(missing, siteOf(i.Software))
			}
			if s.Plugins != nil && i.Software != "bedrock" {
				count, quiet, err := s.Plugins.Updates(ctx, i.ID)
				if err != nil {
					slog.Warn("looking for plugin updates", "instance", i.ID, "error", err)
				} else if len(quiet) == 0 {
					f.plugins = count
				} else {
					f.plugins = max(count, f.plugins) // from before, as far as nobody knows better
					missing = append(missing, quiet...)
				}
			}
			if s.Plugins != nil && i.Pack != "" {
				newest, quiet, err := s.Plugins.ModpackUpdate(ctx, i.ID)
				if err != nil {
					slog.Warn("looking for a modpack update", "instance", i.ID, "error", err)
				} else if quiet != "" {
					missing = append(missing, quiet)
				} else {
					f.pack, f.packOf = newest, i.Pack
				}
			}
			if ok {
				s.mu.Lock()
				s.newest[target{i.Software, i.version()}] = newest
				s.mu.Unlock()
			}
			mu.Lock()
			defer mu.Unlock()
			out[i.ID] = f
			for _, m := range missing {
				silent[m] = true
			}
		})
	}
	wg.Wait()
	return out
}

// checkStarted looks again at servers that may have changed: those with a job
// that ended, and those whose host is back.
func (s *Service) checkStarted(ctx context.Context, since time.Time) error {
	s.mu.Lock()
	checked, again := s.checked != nil, []string{}
	for id, f := range s.found {
		if f.again {
			again = append(again, id)
		}
	}
	s.mu.Unlock()
	if !checked {
		return nil // the first check covers it
	}
	rows, err := s.Pool.Query(ctx, `SELECT DISTINCT instance_id::text FROM jobs WHERE finished_at > $1 AND instance_id IS NOT NULL
			AND type IN ('deploy', 'import', 'start', 'restart', 'configure_instance', 'configure_proxy', 'sync_plugins', 'restore_backup', 'restore_files', 'replace_world')
		UNION SELECT i.id::text FROM instances i JOIN hosts h ON h.id = i.host_id WHERE i.id = ANY($2::uuid[]) AND h.status = 'online'`, since, again)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(ids) == 0 {
		return err
	}
	list, err := s.instances(ctx)
	if err != nil {
		return err
	}
	list = slices.DeleteFunc(list, func(i instance) bool { return !slices.Contains(ids, i.ID) })
	found := s.check(ctx, list, map[string]bool{})
	s.mu.Lock()
	maps.Copy(s.found, found)
	s.mu.Unlock()
	s.changed()
	return ctx.Err()
}

// installed reads the build of a server from its files. It is nil if they do
// not say, such as before the first start.
func (s *Service) installed(ctx context.Context, i instance) (*build, error) {
	if manifests[i.Software] == "" {
		return nil, nil // it has no builds
	}
	c, err := s.Agents.Client(ctx, i.HostID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := c.Send(ctx, "GET", "/instances/"+i.ID+"/files/content?"+url.Values{"path": {manifests[i.Software]}}.Encode(), nil, nil)
	var refused *agentapi.Error
	if errors.As(err, &refused) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if b, ok := readManifest(i.Software, body); ok {
		return &b, nil
	}
	return nil, nil
}
