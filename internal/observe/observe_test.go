package observe

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"craftmatrix/internal/hosts"
	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/hosts/hoststest"
	"craftmatrix/internal/observe/logstore"
	"craftmatrix/internal/platform/apitest"
	"craftmatrix/internal/platform/db/dbtest"
	"craftmatrix/internal/platform/events"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/platform/secrets"
	"craftmatrix/pkg/enroll"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	host     = "00000000-0000-4000-8000-0000000000aa"
	template = "00000000-0000-4000-8000-0000000000bb"
	volume   = "00000000-0000-4000-8000-0000000000cc"
	server   = "00000000-0000-4000-8000-000000000001"
	stranger = "00000000-0000-4000-8000-000000000099"
)

// stub is an agent whose samples and logs a test controls.
type stub struct {
	*httptest.Server
	mu       sync.Mutex
	samples  []sample
	settings []string
	logs     *logstore.Store
	listed   []logstore.Summary
}

func newStub(t *testing.T) *stub {
	a := &stub{}
	var err error
	if a.logs, err = logstore.Open(logstore.Options{Dir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	answer := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/metrics", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		after, _ := time.Parse(time.RFC3339, r.URL.Query().Get("after"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		out, more := []sample{}, false
		for _, x := range a.samples {
			if x.Time.After(after) {
				if len(out) == limit {
					more = true
					break
				}
				out = append(out, x)
			}
		}
		answer(w, 200, map[string]any{"items": out, "more": more})
	})
	mux.HandleFunc("PUT /v1/settings", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.settings = append(a.settings, string(b))
		w.WriteHeader(204)
	})
	mux.HandleFunc("GET /v1/log-sets", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		answer(w, 200, map[string]any{"items": append(a.logs.List(), a.listed...)})
	})
	set := func(f func(*logstore.Set, http.ResponseWriter, *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if l, ok := a.logs.Find(r.PathValue("id")); ok {
				f(l, w, r)
				return
			}
			answer(w, 404, map[string]string{"code": "not_found", "message": "no log"})
		}
	}
	mux.HandleFunc("GET /v1/log-sets/{id}/lines", set(func(l *logstore.Set, w http.ResponseWriter, r *http.Request) {
		p, err := l.Read(r.Context(), logstore.ParseQuery(r.URL.Query()))
		if err != nil {
			answer(w, 400, map[string]string{"code": "invalid_request", "message": "The cursor is not valid"})
			return
		}
		answer(w, 200, p)
	}))
	mux.HandleFunc("GET /v1/log-sets/{id}/download", set(func(l *logstore.Set, w http.ResponseWriter, r *http.Request) { l.Download(w, r) }))
	mux.HandleFunc("GET /v1/log-sets/{id}/stream", set(func(l *logstore.Set, w http.ResponseWriter, r *http.Request) { l.Follow(w, r, nil) }))
	a.Server = httptest.NewTLSServer(mux)
	t.Cleanup(func() { a.CloseClientConnections(); a.Close() })
	return a
}

func (a *stub) Client(context.Context, string) (*agentapi.Client, error) {
	return agentapi.New(a.Listener.Addr().String(), &tls.Config{InsecureSkipVerify: true}), nil // the test's own server
}

func (a *stub) write(t *testing.T, id string, texts ...string) {
	t.Helper()
	for _, x := range texts {
		if err := a.logs.Set(id).Append([]logstore.Line{{Time: time.Now(), Stream: logstore.Stdout, Text: x}}, nil); err != nil {
			t.Fatal(err)
		}
	}
}

type fixture struct {
	*Service
	*apitest.Client
	agent *stub
}

func exec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func serve(t *testing.T, pool *pgxpool.Pool, s *Service, role string) *apitest.Client {
	t.Helper()
	var id string
	if err := pool.QueryRow(context.Background(), `INSERT INTO users (username, password_hash, role) VALUES ($1, 'x', $1) RETURNING id`, role).Scan(&id); err != nil {
		t.Fatal(err)
	}
	auth := apitest.Auth{User: httpapi.User{ID: id, Name: role, Role: role}}
	s.Auth = auth
	srv, err := httpapi.New(httpapi.Config{Auth: auth})
	if err != nil {
		t.Fatal(err)
	}
	srv.Handle(s.Handlers())
	for op, h := range s.Streams() {
		srv.HandleStream(op, h)
	}
	h, err := srv.Build()
	if err != nil {
		t.Fatal(err)
	}
	return apitest.Serve(t, h).Client()
}

func ownStore(t *testing.T) *logstore.Store {
	t.Helper()
	own, err := logstore.Open(logstore.Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return own
}

func addServer(t *testing.T, pool *pgxpool.Pool, hostID string) {
	t.Helper()
	exec(t, pool, `WITH image AS (INSERT INTO approved_images (kind, reference) VALUES ('server', 'observe.test/image') RETURNING id)
		INSERT INTO templates (id, name, kind, software, image_id, minecraft_version, memory_mb)
		SELECT $1, 'observe test', 'server', 'paper', id, '1.21.4', 2048 FROM image`, template)
	exec(t, pool, `INSERT INTO volumes (id, host_id, engine_name, label, state) VALUES ($1, $2, 'v', 'v', 'attached')`, volume, hostID)
	exec(t, pool, `INSERT INTO instances (id, host_id, template_id, volume_id, name, kind, software, image_reference, source, eula_accepted_at)
		VALUES ($1, $2, $3, $4, 'survival', 'server', 'paper', 'x', 'new', now())`, server, hostID, template, volume)
	exec(t, pool, `INSERT INTO settings_revisions (instance_id, number, state, memory_mb) VALUES ($1, 1, 'active', 4096)`, server)
}

func setup(t *testing.T) *fixture {
	t.Helper()
	t.Parallel()
	pool, agent := dbtest.New(t), newStub(t)
	exec(t, pool, `INSERT INTO hosts (id, name, agent_address, status, network_mode, cpu_count, memory_total_mb, disk_total_mb) VALUES ($1, 'alpha', '127.0.0.1', 'online', 'shared', 8, 16000, 500000)`, host)
	addServer(t, pool, host)
	s := New(Config{Pool: pool, Hub: events.NewHub(), Agents: agent, Own: ownStore(t)})
	return &fixture{Service: s, Client: serve(t, pool, s, "admin"), agent: agent}
}

func (f *fixture) points(t *testing.T, path string) []any {
	t.Helper()
	return f.Must(t, "GET", path, nil)["points"].([]any)
}

func num(v any, key string) float64 { n, _ := v.(map[string]any)[key].(float64); return n }

func TestHistoryHasNoGapAfterAnOutage(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	id, other := server, stranger
	disk := int64(850)
	half := 10.5
	add := func(at time.Time, cpu float64, tps *float64) {
		f.agent.samples = append(f.agent.samples, sample{at, nil, cpu * 2, 8000, &disk, nil}, sample{at, &id, cpu, 2000, nil, tps}, sample{at, &other, 1, 1, nil, nil})
	}
	now := time.Now().UTC().Truncate(time.Minute)
	begin := now.Add(-23 * time.Hour)
	// The first read ends in the middle of a minute.
	add(begin, 1, new(20.0))
	f.sync(ctx, host)
	if p := f.points(t, "/instances/"+server+"/metrics"); len(p) != 1 || num(p[0], "cpu_avg") != 1 || num(p[0], "cpu_peak") != 1 {
		t.Fatalf("got %v", p)
	}
	add(begin.Add(30*time.Second), 3, &half)
	for at := begin.Add(time.Minute); at.Before(now); at = at.Add(30 * time.Second) { // 23 hours without the control plane
		add(at, 1, nil)
	}
	f.sync(ctx, host)
	f.sync(ctx, host) // reading again changes nothing
	for _, path := range []string{"/hosts/" + host, "/instances/" + server} {
		out := f.Must(t, "GET", path+"/metrics?max_points=2000", nil)
		p := out["points"].([]any)
		if len(p) != 23*60 || out["step_seconds"] != 60.0 {
			t.Fatalf("%s: got %d points, step %v", path, len(p), out["step_seconds"])
		}
	}
	p := f.points(t, "/instances/"+server+"/metrics?max_points=2000")
	if num(p[0], "cpu_avg") != 2 || num(p[0], "cpu_peak") != 3 || p[0].(map[string]any)["disk_used_mb"] != nil {
		t.Errorf("the first minute must be complete now: %v", p[0])
	}
	if num(p[0], "tps_avg") != 15.3 || num(p[0], "tps_low") != 10.5 || p[1].(map[string]any)["tps_avg"] != nil {
		t.Errorf("got the speeds %v and %v", p[0], p[1])
	}
	out := f.Must(t, "GET", "/hosts/"+host+"/metrics?max_points=100", nil)
	p = out["points"].([]any)
	if len(p) > 100 || len(p) < 40 || num(p[0], "disk_used_mb") != 850 || num(p[0], "cpu_peak") != 6 || num(p[0], "cpu_avg") >= 6 {
		t.Errorf("got %d points, the first is %v", len(p), p[0])
	}
	if l := out["limits"]; num(l, "cpu_cores") != 8 || num(l, "memory_mb") != 16000 || num(l, "disk_mb") != 500000 {
		t.Errorf("got %v", l)
	}
	l := f.Must(t, "GET", "/instances/"+server+"/metrics", nil)["limits"].(map[string]any)
	if l["cpu_cores"] != nil || l["disk_mb"] != nil || num(l, "memory_mb") != 4096 {
		t.Errorf("got %v", l)
	}
	from := url.QueryEscape(begin.Add(time.Hour).Format(time.RFC3339))
	to := url.QueryEscape(begin.Add(2 * time.Hour).Format(time.RFC3339))
	if p := f.points(t, "/hosts/"+host+"/metrics?from="+from+"&to="+to); len(p) != 61 {
		t.Errorf("got %d points", len(p))
	}
	if p := f.points(t, "/hosts/"+host+"/metrics?from="+to+"&to="+from); len(p) != 0 {
		t.Errorf("got %d points", len(p))
	}
	f.Fails(t, "not_found", "GET", "/instances/"+stranger+"/metrics", nil)
	f.Fails(t, "not_found", "GET", "/hosts/"+stranger+"/metrics", nil)

	// History outlives the server.
	exec(t, f.Pool, `UPDATE instances SET removed_at = now(), observed_state = 'removed', volume_id = NULL WHERE id = $1`, server)
	if p := f.points(t, "/instances/"+server+"/metrics?max_points=2000"); len(p) < 23*60-1 {
		t.Errorf("got %d points", len(p))
	}
}

func TestWrongClock(t *testing.T) {
	f := setup(t)
	now := time.Now().UTC().Truncate(time.Minute)
	f.agent.samples = []sample{{now.AddDate(-20, 0, 0), nil, 1, 1, nil, nil}, {now.Add(-time.Minute), nil, 1, 1, nil, nil}, {now.Add(3 * time.Hour), nil, 1, 1, nil, nil}, {now.AddDate(5, 0, 0), nil, 1, 1, nil, nil}}
	f.sync(context.Background(), host)
	f.agent.samples = []sample{{now, nil, 1, 1, nil, nil}}
	f.sync(context.Background(), host)
	if p := f.points(t, "/hosts/"+host+"/metrics?max_points=2000"); len(p) != 2 {
		t.Errorf("samples from the future must not stop new ones: %v", p)
	}
}

func TestRetention(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if err := f.clean(ctx); err != nil {
		t.Fatal(err)
	}
	day := func(ago int) time.Time { return time.Now().UTC().AddDate(0, 0, -ago) }
	if err := f.prepare(ctx, day(29), day(31), day(50)); err != nil {
		t.Fatal(err)
	}
	for _, ago := range []int{29, 31, 50} {
		exec(t, f.Pool, `INSERT INTO metric_samples VALUES (date_trunc('minute', $1::timestamptz, 'UTC'), $2, NULL, 1, 1, 1, 1, NULL)`, day(ago), host)
	}
	count := func() (n int) {
		if err := f.Pool.QueryRow(ctx, `SELECT count(*) FROM metric_samples`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	f.sync(ctx, host)
	f.sync(ctx, host)
	f.Fails(t, "invalid_request", "PUT", "/retention", map[string]int{"log_days": 29, "metric_days": 30})
	if r := f.Must(t, "PUT", "/retention", map[string]int{"log_days": 60, "metric_days": 45}); r["log_days"] != 60.0 {
		t.Errorf("got %v", r)
	}
	if n := count(); n != 2 {
		t.Errorf("45 days: %d rows", n)
	}
	f.sync(ctx, host)
	f.Must(t, "PUT", "/retention", map[string]int{"log_days": 60, "metric_days": 30})
	if n := count(); n != 1 {
		t.Errorf("30 days: %d rows", n)
	}
	f.HostOnline(ctx, host) // a host that comes back gets the setting again
	if got := fmt.Sprint(f.agent.settings); got != `[{"log_days":30} {"log_days":60} {"log_days":60}]` {
		t.Errorf("got %s", got)
	}
	var audited int
	if err := f.Pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action = 'updateRetention' AND details->'before'->>'metric_days' = '45'`).Scan(&audited); err != nil || audited != 1 {
		t.Errorf("got %d audit events, %v", audited, err)
	}
	if err := f.prepare(ctx, day(50)); err != nil { // a dropped day can come back
		t.Error(err)
	}
	exec(t, f.Pool, `INSERT INTO metric_samples VALUES (date_trunc('minute', $1::timestamptz, 'UTC'), $2, NULL, 1, 1, 1, 1, NULL)`, day(50), host)
}

func TestLogs(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	set := "/log-sets/" + server
	list := func() map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, x := range f.Must(t, "GET", "/log-sets", nil)["items"].([]any) {
			out[x.(map[string]any)["id"].(string)] = x.(map[string]any)
		}
		return out
	}
	// A new server is listed and readable before its first line.
	if l := list(); len(l) != 3 || l[server]["name"] != "survival" || l[server]["first_day"] != nil || l[host]["source"] != "agent" || l[ControlPlane]["host_id"] != nil {
		t.Errorf("got %v", l)
	}
	if p := f.Must(t, "GET", set+"/lines", nil); len(p["items"].([]any)) != 0 {
		t.Errorf("got %v", p)
	}
	f.Fails(t, "not_found", "GET", set+"/download", nil)

	f.agent.write(t, server, "one", "Two", "three")
	f.agent.write(t, host, "agent line")
	f.agent.listed = []logstore.Summary{{ID: stranger}}
	f.Own.Set(ControlPlane).Append([]logstore.Line{{Time: time.Now(), Stream: logstore.Stdout, Text: "own line"}}, nil)
	f.sync(ctx, host)
	l := list()
	if len(l) != 3 || l[server]["first_day"] == nil || num(l[host], "size_bytes") == 0 || num(l[ControlPlane], "size_bytes") == 0 {
		t.Errorf("got %v", l)
	}
	p := f.Must(t, "GET", set+"/lines?limit=2", nil)
	if items := p["items"].([]any); len(items) != 2 || items[1].(map[string]any)["text"] != "three" {
		t.Errorf("got %v", p)
	}
	p = f.Must(t, "GET", set+"/lines?limit=2&cursor="+p["next_cursor"].(string), nil)
	if items := p["items"].([]any); len(items) != 1 || p["next_cursor"] != nil {
		t.Errorf("got %v", p)
	}
	if p := f.Must(t, "GET", set+"/lines?q=two", nil); len(p["items"].([]any)) != 1 {
		t.Errorf("got %v", p)
	}
	f.Fails(t, "invalid_request", "GET", set+"/lines?cursor=x", nil)
	f.Fails(t, "invalid_request", "GET", "/log-sets/"+ControlPlane+"/lines?cursor=x", nil)
	f.Fails(t, "not_found", "GET", "/log-sets/"+stranger+"/lines", nil)
	for id, want := range map[string]string{server: "log-survival.txt.gz", ControlPlane: "log-control-plane.txt.gz"} {
		res, err := f.HTTP.Get(f.API.URL + "/log-sets/" + id + "/download")
		if err != nil {
			t.Fatal(err)
		}
		z, err := gzip.NewReader(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(z)
		if err != nil || !strings.Contains(string(b), "o") || !strings.Contains(res.Header.Get("Content-Disposition"), want) {
			t.Errorf("got %q, %v, %v", b, res.Header, err)
		}
	}

	exec(t, f.Pool, `UPDATE instances SET removed_at = now(), observed_state = 'removed', volume_id = NULL WHERE id = $1`, server)
	if l := list(); l[server]["removed"] != true {
		t.Errorf("logs outlive the server: %v", l)
	}
	f.Must(t, "GET", set+"/lines", nil)
	exec(t, f.Pool, `UPDATE hosts SET status = 'offline'`)
	f.Fails(t, "host_offline", "GET", set+"/lines", nil)
	f.Fails(t, "host_offline", "GET", set+"/stream", nil)
	exec(t, f.Pool, `UPDATE hosts SET status = 'online'`)

	// Everything has expired on the host.
	f.agent.logs, _ = logstore.Open(logstore.Options{Dir: t.TempDir()})
	f.sync(ctx, host)
	if l := list(); len(l) != 2 {
		t.Errorf("got %v", l)
	}
	f.agent.Close()
	f.Fails(t, "host_offline", "GET", set+"/lines", nil)
}

// Live lines go on by themselves after the agent was away.
func TestLiveLogs(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", f.API.URL+"/log-sets/"+server+"/stream", nil)
	res, err := f.HTTP.Do(req) // before the first line exists
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	in := bufio.NewReader(res.Body)
	next := func(want string) {
		t.Helper()
		for {
			line, err := in.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if data, ok := strings.CutPrefix(line, "data: "); ok {
				if !strings.Contains(data, `"`+want+`"`) {
					t.Fatalf("got %s, want %s", data, want)
				}
				return
			}
		}
	}
	f.agent.write(t, server, "a", "b")
	next("a")
	next("b")
	f.agent.CloseClientConnections()
	f.agent.write(t, server, "c")
	next("c")
	f.agent.write(t, server, "d")
	next("d")
}

func TestRoles(t *testing.T) {
	f := setup(t)
	viewer := serve(t, f.Pool, f.Service, "viewer")
	viewer.Must(t, "GET", "/instances/"+server+"/metrics", nil)
	viewer.Must(t, "GET", "/retention", nil)
	viewer.Fails(t, "forbidden", "GET", "/log-sets", nil)
	viewer.Fails(t, "forbidden", "GET", "/log-sets/"+server+"/lines", nil)
	operator := serve(t, f.Pool, f.Service, "operator")
	operator.Must(t, "GET", "/log-sets", nil)
	operator.Fails(t, "forbidden", "PUT", "/retention", map[string]int{"log_days": 30, "metric_days": 30})
}

func TestStepFor(t *testing.T) {
	for _, most := range []int{10, 300, 500, 2000} {
		for _, span := range []time.Duration{0, time.Minute, 24 * time.Hour, 30 * 24 * time.Hour, 365 * 24 * time.Hour} {
			if s := stepFor(span, most); s < time.Minute || int(span/s)+1 > most {
				t.Errorf("%v in %d points: %v", span, most, s)
			}
		}
	}
}

// With the mock agent, which checks every request against the contract.
func TestWithMockAgent(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	box, _ := secrets.NewBox(make([]byte, 32))
	ca, err := enroll.NewCA()
	if err != nil {
		t.Fatal(err)
	}
	hub := events.NewHub()
	inventory, err := hosts.New(hosts.Config{Pool: pool, Box: box, CA: ca, Hub: hub, PublicURL: "https://panel.example", Version: "0.1.0", Install: hoststest.Files(),
		// PostgreSQL needs a second to end a deadlock. A host must not count as offline by then.
		PollEvery: 100 * time.Millisecond, EnrollEvery: 100 * time.Millisecond, OfflineAfter: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{Pool: pool, Hub: hub, Agents: inventory, Own: ownStore(t), Every: 200 * time.Millisecond})
	inventory.OnOnline(s.HostOnline)
	inventory.OnRemove(s.HostRemoved)
	c := serve(t, pool, s, "admin")
	srv, _ := httpapi.New(httpapi.Config{Auth: s.Auth})
	srv.Handle(inventory.Handlers())
	h, err := srv.Build()
	if err != nil {
		t.Fatal(err)
	}
	hostsAPI := apitest.Serve(t, h).Client()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { inventory.Run(ctx) })
	wg.Go(func() { s.Run(ctx) })
	t.Cleanup(func() { cancel(); wg.Wait() })
	port := hoststest.FreePort(t)
	var out map[string]any
	hoststest.Eventually(t, "a new host", func() bool {
		r := hostsAPI.Do(t, "POST", "/hosts", map[string]any{"name": "alpha", "agent_address": "127.0.0.1", "agent_port": port, "network_mode": "shared"})
		out = r.Body
		return r.Status == 201
	})
	id := out["host"].(map[string]any)["id"].(string)
	hoststest.Start(t, port, out["token"].(string))
	hoststest.Eventually(t, "a day of history", func() bool {
		r := c.Do(t, "GET", "/hosts/"+id+"/metrics?max_points=2000", nil)
		p, _ := r.Body["points"].([]any)
		return len(p) > 1435
	})
	c.Must(t, "GET", "/log-sets/"+id+"/lines", nil)
	hostsAPI.Must(t, "DELETE", "/hosts/"+id+"?confirm_name=alpha", nil)
	c.Fails(t, "not_found", "GET", "/log-sets/"+id+"/lines", nil)
	c.Fails(t, "not_found", "GET", "/hosts/"+id+"/metrics", nil)
}
