package observe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"craftmatrix/internal/observe/logstore"
)

const (
	hostID = "00000000-0000-4000-8000-0000000000aa"
	server = "00000000-0000-4000-8000-000000000001"
)

// agent is an Observer that can be stopped and started again on its folder.
type agent struct {
	*Observer
	dir    string
	socket string
	free   atomic.Int64
	stop   func()
}

func start(t *testing.T, dir, socket string) *agent {
	t.Helper()
	a := &agent{dir: dir, socket: socket}
	a.free.Store(100 << 30)
	a.start(t)
	t.Cleanup(func() { a.stop() })
	return a
}

func (a *agent) start(t *testing.T) {
	t.Helper()
	o, err := New(Options{Socket: a.socket, StateDir: a.dir, poll: 50 * time.Millisecond,
		logs: logstore.Options{Block: 20_000, Free: func() (int64, error) { return a.free.Load(), nil }}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { o.Run(ctx, hostID, logstore.NewTee(slog.DiscardHandler)) })
	a.Observer = o
	a.stop = sync.OnceFunc(func() { cancel(); wg.Wait() })
}

func (a *agent) call(t *testing.T, method, path, body string, want int) map[string]any {
	t.Helper()
	mux := http.NewServeMux()
	a.Routes(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	if w.Code != want {
		t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
	}
	var out map[string]any
	json.Unmarshal(w.Body.Bytes(), &out)
	return out
}

func (a *agent) page(t *testing.T) (p logstore.Page) {
	t.Helper()
	l, ok := a.store.Find(server)
	if !ok {
		return p
	}
	p, err := l.Read(context.Background(), logstore.Query{Limit: 100_000})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (a *agent) texts(t *testing.T) (out []string) {
	for _, x := range a.page(t).Items {
		out = append(out, x.Text)
	}
	return out
}

// has waits until the log has exactly these lines.
func (a *agent) has(t *testing.T, want []string) {
	t.Helper()
	var got []string
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if got = a.texts(t); slices.Equal(got, want) {
			return
		}
	}
	for i := range max(len(got), len(want)) {
		if i >= len(got) || i >= len(want) || got[i] != want[i] {
			t.Fatalf("got %d lines, want %d. The first difference is at %d: got %.200q, want %.200q", len(got), len(want), i, got[min(i, len(got)):], want[min(i, len(want)):])
		}
	}
}

func each(t *testing.T, f func(t *testing.T, e *fakeEngine)) {
	for name, seconds := range map[string]bool{"docker": false, "podman": true} {
		t.Run(name, func(t *testing.T) { t.Parallel(); f(t, newFake(t, seconds)) })
	}
}

// begin is a time some minutes ago, so that all test lines are in the past.
func begin() time.Time { return time.Now().Add(-10 * time.Minute) }

func TestCapture(t *testing.T) {
	each(t, func(t *testing.T, e *fakeEngine) {
		at, n := begin(), 0
		var want []string
		c := &fakeContainer{id: "c1", instance: server, state: "running", created: at.Add(-time.Hour)}
		write := func(count int, step time.Duration) {
			e.change(func() {
				for range count {
					text := fmt.Sprintf("line %d", n)
					// Both streams, with times that are now and then out of order.
					when := at
					if n%7 == 3 {
						when = at.Add(-3 * time.Microsecond)
					}
					c.log = append(c.log, fakeLine{when, byte(1 + n%2), text + "\n"})
					want = append(want, text)
					at, n = at.Add(step), n+1
				}
			})
		}
		write(2500, 10*time.Millisecond)
		e.change(func() { e.containers["c1"] = c })
		a := start(t, t.TempDir(), e.socket)
		a.has(t, want)
		for range 5 { // restart the agent while the server goes on
			write(3, 0)
			write(40, time.Microsecond)
			a.has(t, want)
			a.stop()
			write(20, 300*time.Millisecond)
			a.start(t)
			a.has(t, want)
		}
		// A long line comes in parts, mixed with the other stream.
		e.change(func() {
			c.log = append(c.log, fakeLine{at, 1, "long "}, fakeLine{at, 2, "other\n"}, fakeLine{at, 1, "line"}, fakeLine{at, 1, "\n"}, fakeLine{at, 1, "no end"})
			c.state = "exited"
		})
		want = append(want, "other", "long line", "no end")
		a.has(t, want)
		// The new container starts while the old one still exists.
		at = at.Add(time.Second)
		c2 := &fakeContainer{id: "c2", instance: server, state: "running", created: at, started: "2"}
		c2.log = []fakeLine{{at, 1, "new container\n"}}
		e.change(func() { e.containers["c2"] = c2 })
		want = append(want, "new container")
		a.has(t, want)
		a.BeforeRemove(context.Background(), server, "c1")
		e.change(func() { delete(e.containers, "c1") })
		// The last line comes right before the removal.
		e.change(func() { c2.log = append(c2.log, fakeLine{at, 2, "bye\n"}); c2.state = "exited" })
		a.BeforeRemove(context.Background(), server, "c2")
		e.change(func() { delete(e.containers, "c2") })
		want = append(want, "bye")
		if got := a.texts(t); !slices.Equal(got, want) {
			t.Fatal("the last line must be stored before BeforeRemove returns")
		}
		if g := a.page(t).Gaps; len(g) != 0 {
			t.Errorf("nothing was lost, but got %v", g)
		}
		for end := time.Now().Add(5 * time.Second); len(a.store.Set(server).Marks("")) > 0; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("removed containers must be forgotten")
			}
		}
		a.stop()
		a.start(t)
		a.has(t, want) // logs outlive the server
	})
}

// Docker needs much CPU time for a list, so without changes there is none.
func TestListsOnlyAfterChanges(t *testing.T) {
	each(t, func(t *testing.T, e *fakeEngine) {
		at := begin()
		add := func(id, instance, text string) {
			e.change(func() {
				e.containers[id] = &fakeContainer{id: id, instance: instance, state: "running", created: at, log: []fakeLine{{at, 1, text + "\n"}}}
			})
		}
		add("c1", server, "first")
		a := start(t, t.TempDir(), e.socket)
		a.has(t, []string{"first"})
		lists := func() int { e.mu.Lock(); defer e.mu.Unlock(); return e.lists }
		time.Sleep(500 * time.Millisecond) // the looks after the last change
		before := lists()
		time.Sleep(time.Second)
		if n := lists() - before; e.seconds && n < 5 || !e.seconds && n > 1 {
			t.Errorf("%d lists in 20 looks", n)
		}
		e.change(func() { delete(e.containers, "c1") })
		add("c2", server, "second")
		a.has(t, []string{"first", "second"})
	})
}

func TestRotatedAway(t *testing.T) {
	each(t, func(t *testing.T, e *fakeEngine) {
		at := begin()
		c := &fakeContainer{id: "c1", instance: server, state: "running", created: at, log: []fakeLine{{at, 1, "a\n"}, {at.Add(time.Second), 1, "b\n"}}}
		e.change(func() { e.containers["c1"] = c })
		a := start(t, t.TempDir(), e.socket)
		a.has(t, []string{"a", "b"})
		a.stop()
		// Only the first part of what was stored is gone, so nothing is lost.
		e.change(func() { c.log = append(c.log[1:], fakeLine{at.Add(5 * time.Second), 1, "c\n"}) })
		a.start(t)
		a.has(t, []string{"a", "b", "c"})
		if g := a.page(t).Gaps; len(g) != 0 {
			t.Errorf("got %v", g)
		}
		a.stop()
		e.change(func() { c.log = []fakeLine{{at.Add(60 * time.Second), 1, "z\n"}} })
		a.start(t)
		a.has(t, []string{"a", "b", "c", "z"})
		g := a.page(t).Gaps
		if len(g) != 1 || g[0].Reason != logstore.AgentStopped || g[0].To == nil || g[0].To.Sub(g[0].From) < 54*time.Second {
			t.Errorf("got %v", g)
		}
	})
}

func TestLowDisk(t *testing.T) {
	each(t, func(t *testing.T, e *fakeEngine) {
		at := begin()
		c := &fakeContainer{id: "c1", instance: server, state: "running", created: at, log: []fakeLine{{at, 1, "a\n"}}}
		e.change(func() { e.containers["c1"] = c })
		a := start(t, t.TempDir(), e.socket)
		a.has(t, []string{"a"})
		pause := func(free int64) {
			a.stop()
			a.free.Store(free)
			a.start(t) // measures the disk at once
		}
		line := func(c *fakeContainer, s string) {
			e.change(func() { at = at.Add(time.Second); c.log = append(c.log, fakeLine{at, 1, s + "\n"}) })
		}
		pause(1 << 30)
		line(c, "b")
		time.Sleep(200 * time.Millisecond)
		a.has(t, []string{"a"})
		// The engine kept the line, so there is no gap in the end.
		pause(100 << 30)
		a.has(t, []string{"a", "b"})
		if g := a.page(t).Gaps; len(g) != 0 {
			t.Errorf("got %v", g)
		}
		// Now the container is replaced during the pause.
		pause(1 << 30)
		line(c, "lost")
		e.change(func() { c.state = "exited" })
		a.BeforeRemove(context.Background(), server, "c1")
		c2 := &fakeContainer{id: "c2", instance: server, state: "running", created: at}
		e.change(func() { delete(e.containers, "c1"); e.containers["c2"] = c2 })
		if g := a.page(t).Gaps; len(g) != 1 || g[0].To != nil || g[0].Reason != logstore.LowDisk {
			t.Errorf("got %v", g)
		}
		line(c2, "d")
		pause(100 << 30)
		a.has(t, []string{"a", "b", "d"})
		if g := a.page(t).Gaps; len(g) != 1 || g[0].To == nil || g[0].Reason != logstore.LowDisk {
			t.Errorf("got %v", g)
		}
	})
}

func TestCrashReports(t *testing.T) {
	e := newFake(t, false)
	at := begin()
	c := &fakeContainer{id: "c1", instance: server, state: "running", created: at, log: []fakeLine{{at, 1, "a\n"}},
		crashes: map[string]fakeFile{"crash-imported.txt": {at.Add(-24 * time.Hour), "old\n"}}}
	e.change(func() { e.containers["c1"] = c })
	a := start(t, t.TempDir(), e.socket)
	a.has(t, []string{"a"})
	e.change(func() {
		c.crashes["crash-1.txt"] = fakeFile{at.Add(time.Minute), "why\r\n\n  at x\n"}
		c.state = "exited"
	})
	want := []string{"a", "Crash report crash-1.txt", "why", "", "  at x"}
	a.has(t, want)
	if x := a.page(t).Items[2]; x.Stream != logstore.CrashReport {
		t.Errorf("got %v", x)
	}
	a.stop()
	a.start(t)
	e.change(func() { c.crashes["crash-2.txt"] = fakeFile{at.Add(2 * time.Minute), "again"}; c.started = "2" })
	a.has(t, append(want, "Crash report crash-2.txt", "again"))
}

func TestSamples(t *testing.T) {
	e := newFake(t, false)
	old := &fakeContainer{id: "c1", instance: server, state: "running", cpu: 5e12, memory: 101 << 20}
	e.change(func() { e.containers["c1"] = old })
	o := Options{Socket: e.socket, StateDir: t.TempDir(), VolumeSizeMB: func(string) (int64, bool) { return 77, true },
		TPS: func(id string) (float64, bool) { return 19.5, id == server }}
	s, err := newSampler(o, newEngine(e.socket))
	if err != nil {
		t.Fatal(err)
	}
	ctx, now := context.Background(), time.Now().UTC().Truncate(sampleEvery)
	if got := s.measure(ctx, now, true); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	other := "00000000-0000-4000-8000-000000000002"
	e.change(func() {
		old.cpu += 5e8
		e.containers["c2"] = &fakeContainer{id: "c2", instance: other, state: "running", cpu: 1e8, memory: 2 << 20}
		e.containers["c3"] = &fakeContainer{id: "c3", instance: other, state: "exited", cpu: 1e8}
	})
	time.Sleep(time.Second)
	got := s.measure(ctx, now, false)
	by := map[string]Sample{}
	for _, x := range got {
		if x.Instance == nil {
			by[""] = x
		} else {
			by[*x.Instance] = x
		}
	}
	h := by[""]
	if len(got) != 3 || h.Memory <= 0 || h.Disk == nil || *h.Disk <= 0 || h.CPU < 0 {
		t.Fatalf("got %v", got)
	}
	if x := by[server]; x.CPU < 0.3 || x.CPU > 0.51 || x.Memory != 100 || *x.Disk != 77 || x.TPS == nil || *x.TPS != 19.5 {
		t.Errorf("got %+v", x)
	}
	if x := by[other]; x.CPU < 0.05 || x.CPU > 0.11 || x.TPS != nil {
		t.Errorf("a new container counts from its start: %+v", x)
	}
	e.change(func() { old.cpu = 0 }) // rootless Podman without cgroups v2
	// The host may be missing here: its counters only advance every 10 ms.
	servers := []string{}
	for _, x := range s.measure(ctx, now, false) {
		if x.Instance != nil {
			servers = append(servers, *x.Instance)
		}
	}
	if !slices.Equal(servers, []string{other}) {
		t.Errorf("only the server with known use must be measured: %v", servers)
	}

	// Paging never splits a moment, and a restart keeps the samples.
	for i := range 5 {
		s.keep([]Sample{{Time: now.Add(time.Duration(i) * sampleEvery)}, {Time: now.Add(time.Duration(i) * sampleEvery), Instance: &other}})
	}
	old2 := now.Add(-26 * time.Hour)
	os.WriteFile(filepath.Join(s.dir, old2.Format(hourFormat)+".jsonl"), []byte(`{"time":"`+old2.Format(time.RFC3339)+"\"}\n{\"ti"), 0o600)
	if s, err = newSampler(o, s.engine); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		after time.Time
		limit int
		want  int
		more  bool
	}{{now.Add(-time.Hour), 3, 2, true}, {now.Add(-time.Hour), 1, 2, true}, {now, 4, 4, true}, {now, 8, 8, false}, {now.Add(4 * sampleEvery), 8, 0, false}} {
		if got, more := s.after(c.after, c.limit); len(got) != c.want || more != c.more {
			t.Errorf("%+v: got %d %v", c, len(got), more)
		}
	}
	s.keep([]Sample{{Time: now.Add(5 * sampleEvery)}})
	if files, _ := filepath.Glob(filepath.Join(s.dir, "*.jsonl")); len(files) > 2 || strings.Contains(files[0], old2.Format(hourFormat)) {
		t.Errorf("old files must go: %v", files)
	}
}

func TestParseCPU(t *testing.T) {
	a, err1 := parseCPU("cpu  100 0 100 800 0 0 0 0 0 0\ncpu0 1")
	b, err2 := parseCPU("cpu  150 0 100 850 0 0 0 0 0 0\n")
	_, err3 := parseCPU("intr 5")
	if cores, ok := b.since(a); errors.Join(err1, err2) != nil || err3 == nil || !ok || cores <= 0 {
		t.Error(cores, ok, err1, err2, err3)
	}
	if _, ok := b.since(cpuTimes{}); ok {
		t.Error("the first reading has nothing to compare with")
	}
}

func TestRoutes(t *testing.T) {
	e := newFake(t, false)
	at := begin()
	e.change(func() {
		e.containers["c1"] = &fakeContainer{id: "c1", instance: server, state: "exited", created: at, log: []fakeLine{{at, 1, "a\n"}, {at, 1, "B\n"}}}
	})
	a := start(t, t.TempDir(), e.socket)
	a.has(t, []string{"a", "B"})
	set := "/v1/log-sets/" + server
	if l := a.call(t, "GET", "/v1/log-sets", "", 200)["items"].([]any); len(l) != 1 {
		t.Errorf("got %v", l)
	}
	if l := a.call(t, "GET", set+"/lines?q=b&from="+url.QueryEscape(at.Add(-time.Minute).Format(time.RFC3339)), "", 200)["items"].([]any); len(l) != 1 {
		t.Errorf("got %v", l)
	}
	a.call(t, "GET", set+"/lines?cursor=x", "", 400)
	a.call(t, "GET", "/v1/log-sets/"+hostID+"/lines", "", 404)
	a.call(t, "GET", set+"/download", "", 200)
	a.call(t, "PUT", "/v1/settings", `{"log_days":29}`, 400)
	a.call(t, "PUT", "/v1/settings", `{"log_days":60}`, 204)
	if m := a.call(t, "GET", "/v1/metrics?after="+at.UTC().Format(time.RFC3339), "", 200); m["more"] != false {
		t.Errorf("got %v", m)
	}
}
