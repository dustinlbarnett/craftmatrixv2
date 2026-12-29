package ops

import (
	"context"
	"log/slog"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/ops/engine"
	"craftmatrix/internal/agent/ops/volume"
)

// live is what the last status pings of a running container showed.
type live struct {
	container string
	startedAt string
	since     time.Time
	answered  bool // at least once since it started
	missed    int  // pings in a row without an answer
	players   core.Players
}

// monitor holds what is measured between two status requests.
type monitor struct {
	mu      sync.Mutex
	busy    map[string]string // creating or stopping, while an operation says so
	live    map[string]live
	outside map[string][]core.OutsideServer
	sizes   map[string]int64 // MB
}

func (m *monitor) setBusy(id, state string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if state == "" {
		delete(m.busy, id)
	} else {
		m.busy[id] = state
	}
}

func (m *monitor) forget(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.busy, id)
	delete(m.live, id)
	delete(m.outside, id)
	delete(m.sizes, id)
}

func (m *monitor) saw(id string, c engine.Container, p core.Players, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.live[id]
	if l.container != c.ID || l.startedAt != c.State.StartedAt {
		l = live{container: c.ID, startedAt: c.State.StartedAt, since: time.Now()}
	}
	if err == nil {
		l.answered, l.missed, l.players = true, 0, p
	} else {
		l.missed++
	}
	m.live[id] = l
}

// answered reports whether a run of a server has answered a status ping.
func (m *monitor) answered(id, run string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.live[id]
	return run != "" && l.answered && runName(l.container, l.startedAt) == run
}

// setOutside shows a changed list at once, as offline until the next check.
func (m *monitor) setOutside(r Record) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := []core.OutsideServer{}
	if r.Proxy != nil {
		for _, b := range r.Proxy.Backends {
			if !b.Outside {
				continue
			}
			s := core.OutsideServer{Alias: b.Alias}
			for _, old := range m.outside[r.ID] {
				if old.Alias == b.Alias {
					s = old
				}
			}
			list = append(list, s)
		}
	}
	m.outside[r.ID] = list
}

// Watch measures all instances until ctx ends.
func (o *Ops) Watch(ctx context.Context) {
	var wg sync.WaitGroup
	every := func(d time.Duration, f func(context.Context)) {
		wg.Go(func() {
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
		})
	}
	every(10*time.Second, o.pingAll)
	every(time.Minute, o.pingOutside)
	every(15*time.Minute, o.measure)
	every(time.Hour, func(context.Context) {
		if err := o.dropPlugins(); err != nil {
			slog.Error("unused plugin files could not be removed", "error", err)
		}
	})
	wg.Go(func() { o.watchEngine(ctx) })
	wg.Wait()
}

// watchEngine starts servers again after Docker itself was restarted, for
// example by a package update. Docker stops them then, and does not start
// containers with the policy on-failure. Podman has no daemon to restart.
func (o *Ops) watchEngine(ctx context.Context) {
	for ctx.Err() == nil {
		i, err := o.engineInfo(ctx)
		if err == nil && i.Name != "docker" {
			return
		}
		if err == nil {
			err = o.engine.Events(ctx) // blocks until Docker goes away
			if ctx.Err() != nil {
				return
			}
			slog.Warn("the connection to Docker ended", "error", err)
			for ctx.Err() == nil {
				time.Sleep(2 * time.Second)
				if _, err := o.engine.Info(ctx); err == nil {
					break
				}
			}
			o.startAfterEngine(ctx)
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}

func (o *Ops) startAfterEngine(ctx context.Context) {
	for _, r := range o.store.all() {
		// An operation in progress reports the failure itself.
		if r.Desired != "running" || r.Deploying || r.Trial != nil {
			continue
		}
		if c, err := o.engine.Inspect(ctx, containerName(r.ID)); err == nil && !c.Up() {
			slog.Info("starting a server after a restart of Docker", "name", r.Spec.Name)
			if err := o.startWithRetry(ctx, r.ID); err != nil {
				slog.Error("the server could not be started", "name", r.Spec.Name, "error", err)
			}
		}
	}
}

func (o *Ops) pingAll(ctx context.Context) {
	slots := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, r := range o.store.all() {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if _, busy := o.volumes.Load(r.Spec.VolumeName); r.SavesPaused && !busy {
				// The agent or the server went away during a backup.
				c, cancel := context.WithTimeout(ctx, 5*time.Second)
				if o.resumeSaving(c, r.ID) == nil {
					slog.Info("the server saves its world again after an interrupted backup", "name", r.Spec.Name)
				}
				cancel()
			}
			name := containerName(r.ID)
			c, err := o.engine.Inspect(ctx, name)
			if err != nil || !c.State.Running {
				return
			}
			p, err := o.status(ctx, r, c)
			o.seen.saw(r.ID, c, p, err)
		})
	}
	wg.Wait()
}

// pingOutside asks the servers that a proxy lists but the platform does not run.
func (o *Ops) pingOutside(ctx context.Context) {
	for _, r := range o.store.all() {
		if r.Proxy == nil {
			continue
		}
		var list []Backend
		for _, b := range r.Proxy.Backends {
			if b.Outside {
				list = append(list, b)
			}
		}
		seen := make([]core.OutsideServer, len(list))
		var wg sync.WaitGroup
		for i, b := range list {
			wg.Go(func() {
				seen[i].Alias = b.Alias
				if a, err := pingAddress(ctx, net.JoinHostPort(b.Address, strconv.Itoa(b.Port)), 5*time.Second); err == nil {
					seen[i].Online, seen[i].Version = true, &a.version
				}
			})
		}
		wg.Wait()
		o.seen.mu.Lock()
		o.seen.outside[r.ID] = seen
		o.seen.mu.Unlock()
	}
}

func (o *Ops) measure(ctx context.Context) {
	for _, r := range o.store.all() {
		if r.Deploying || ctx.Err() != nil {
			continue
		}
		res, err := o.files.Do(ctx, r.volume(), volume.Request{Op: "size"}, nil)
		if err != nil {
			slog.Warn("a volume could not be measured", "name", r.Spec.Name, "error", err)
			continue
		}
		o.seen.mu.Lock()
		o.seen.sizes[r.ID] = res.Bytes >> 20
		o.seen.mu.Unlock()
	}
}

// Instances reports the state of every instance whose container exists.
func (o *Ops) Instances(ctx context.Context) ([]core.InstanceStatus, error) {
	records := o.store.all()
	if len(records) == 0 {
		return nil, nil
	}
	list, err := o.engine.List(ctx, map[string][]string{"label": {instanceLabel}})
	if err != nil {
		return nil, engineError(err)
	}
	byName := map[string]engine.Summary{}
	for _, c := range list {
		for _, n := range c.Names {
			byName[n] = c
			byName["/"+n] = c // Podman and Docker differ here
		}
	}
	slices.SortFunc(records, func(a, b Record) int { return strings.Compare(a.ID, b.ID) })
	out := []core.InstanceStatus{}
	for _, r := range records {
		c, ok := byName["/"+containerName(r.ID)]
		o.seen.mu.Lock()
		busy, l, size, outside := o.seen.busy[r.ID], o.seen.live[r.ID], o.seen.sizes[r.ID], slices.Clone(o.seen.outside[r.ID])
		_, sized := o.seen.sizes[r.ID]
		o.seen.mu.Unlock()
		if !ok && !r.Deploying && r.Trial == nil {
			continue // removed outside the platform, so it is missing
		}
		s := core.InstanceStatus{InstanceID: r.ID, DesiredState: r.Desired, OutsideServers: append([]core.OutsideServer{}, outside...)}
		if sized {
			s.VolumeSizeMB = &size
		}
		if p, err := o.store.plugins(r.Spec.VolumeName); err == nil {
			s.PluginsRevision = p.Revision
		}
		switch {
		case busy != "":
			s.State = busy
		case r.Deploying:
			s.State = "creating"
		case c.State == "running" && l.container == c.ID && l.answered && l.missed < 3:
			s.State = "running"
			s.Players = &l.players
		case c.State == "running" && (l.container != c.ID || !l.answered && time.Since(l.since) < o.HealthTimeout):
			s.State = "starting"
		case c.State == "running":
			s.State = "unhealthy"
		case c.State == "restarting":
			s.State = "crashed"
		case c.State == "stopping":
			s.State = "stopping"
		case r.Desired == "running" && r.Trial == nil:
			s.State = "stopped" // someone typed `stop` in the game
			if i, err := o.engine.Inspect(ctx, containerName(r.ID)); err == nil && i.State.ExitCode != 0 {
				s.State = "crashed"
			}
		default:
			s.State = "stopped"
		}
		out = append(out, s)
	}
	return out, nil
}
