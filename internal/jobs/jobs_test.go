package jobs

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"craftmatrix/internal/hosts"
	"craftmatrix/internal/hosts/hoststest"
	"craftmatrix/internal/platform/apitest"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/db/dbtest"
	"craftmatrix/internal/platform/events"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/platform/secrets"
	"craftmatrix/pkg/enroll"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type obj = map[string]any

// fixture is a control plane with a small stand-in for M3.
type fixture struct {
	*apitest.Client
	pool      *pgxpool.Pool
	hub       *events.Hub
	inventory *hosts.Service
	auth      apitest.Auth
	runner    *Runner
	stop      func() // of the runner

	mu   sync.Mutex
	done map[string][]string // job id to the outcomes that Done saw
	undo []NewJob

	prepare func(note func(string)) error // of deploy jobs
}

func (f *fixture) newRunner(t *testing.T) {
	t.Helper()
	r, err := New(Config{Pool: f.pool, Hub: f.hub, Agents: f.inventory, Auth: f.auth, RetryEvery: 50 * time.Millisecond, OfflineAfter: 500 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	record := func(_ context.Context, _ pgx.Tx, j Job, o Outcome) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.done[j.ID] = append(f.done[j.ID], strings.TrimSpace(o.State+" "+o.Code))
		return nil
	}
	prepare := func(_ context.Context, _ Job, note func(string)) error {
		f.mu.Lock()
		do := f.prepare
		f.mu.Unlock()
		if do == nil {
			return nil
		}
		return do(note)
	}
	r.Register("deploy", Action{Done: record, Prepare: prepare, Request: func(ctx context.Context, q db.Querier, j Job) (any, error) {
		var name string
		err := q.QueryRow(ctx, `SELECT name FROM instances WHERE id = $1`, *j.InstanceID).Scan(&name)
		return obj{"action": "deploy", "instance_id": j.InstanceID, "volume": obj{"create": true}, "eula_accepted": true,
			"spec": obj{"name": name, "kind": "server", "software": "paper", "minecraft_version": "1.21.4", "image": "x", "memory_mb": 1024, "cpu_limit": nil,
				"stop_timeout_seconds": 60, "settings": obj{}, "volume_name": name, "network": obj{"bind": "none", "host_port": nil, "proxy_network": nil}, "forwarding_secret": nil}}, err
	}})
	for _, action := range []string{"stop", "restart"} {
		r.Register(action, Action{Done: record, Request: func(_ context.Context, _ db.Querier, j Job) (any, error) {
			var p struct{ Refuse bool }
			json.Unmarshal(j.Params, &p)
			if p.Refuse {
				return nil, httpapi.Conflict("wrong_state", "Not now")
			}
			return obj{"action": action, "instance_id": j.InstanceID, "warning_seconds": 0}, nil
		}})
	}
	r.RegisterRollback(func(context.Context, pgx.Tx, Batch, []Job) ([]NewJob, error) { return f.undo, nil })
	f.runner = r
}

func (f *fixture) start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- f.runner.Run(ctx) }()
	f.stop = sync.OnceFunc(func() {
		cancel()
		if err := <-ended; err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(f.stop)
}

func setup(t *testing.T) *fixture {
	t.Parallel()
	f := &fixture{pool: dbtest.New(t), hub: events.NewHub(), done: map[string][]string{}}
	ctx, cancel := context.WithCancel(context.Background())
	box, _ := secrets.NewBox(make([]byte, 32))
	ca, err := enroll.NewCA()
	if err != nil {
		t.Fatal(err)
	}
	f.inventory, err = hosts.New(hosts.Config{Pool: f.pool, Box: box, CA: ca, Hub: f.hub, PublicURL: "https://panel.example", Install: hoststest.Files(),
		PollEvery: 100 * time.Millisecond, EnrollEvery: 100 * time.Millisecond, OfflineAfter: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	var admin string
	if err := f.pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, role) VALUES ('root', 'x', 'admin') RETURNING id`).Scan(&admin); err != nil {
		t.Fatal(err)
	}
	f.auth = apitest.Auth{User: httpapi.User{ID: admin, Name: "root", Role: "admin"}}
	f.newRunner(t)
	f.inventory.OnRemove(func(ctx context.Context, tx pgx.Tx, id string, abandon bool) (func(), error) {
		return f.runner.HostRemoved(ctx, tx, id, abandon)
	})
	f.inventory.OnOnline(func(ctx context.Context, id string) { f.runner.HostOnline(ctx, id) })
	srv, err := httpapi.New(httpapi.Config{Auth: f.auth})
	if err != nil {
		t.Fatal(err)
	}
	srv.Handle(f.inventory.Handlers())
	srv.Handle(f.runner.Handlers())
	for op, h := range f.runner.Streams() {
		srv.HandleStream(op, h)
	}
	h, err := srv.Build()
	if err != nil {
		t.Fatal(err)
	}
	f.Client = apitest.Serve(t, h).Client()
	var wg sync.WaitGroup
	wg.Go(func() { f.inventory.Run(ctx) })
	wg.Go(func() { f.hub.Run(ctx) })
	t.Cleanup(func() { cancel(); wg.Wait() })
	f.start(t)
	return f
}

func (f *fixture) host(t *testing.T, name string) (string, *hoststest.Agent) {
	t.Helper()
	return f.hostWith(t, name, 20*time.Millisecond)
}

func (f *fixture) hostWith(t *testing.T, name string, step time.Duration) (string, *hoststest.Agent) {
	t.Helper()
	port := hoststest.FreePort(t)
	out := f.Must(t, "POST", "/hosts", obj{"name": name, "agent_address": "127.0.0.1", "agent_port": port, "network_mode": "shared"})
	a := hoststest.StartWith(t, port, out["token"].(string), step)
	id := out["host"].(obj)["id"].(string)
	f.waitHost(t, id, "online")
	return id, a
}

func (f *fixture) waitHost(t *testing.T, id, status string) {
	t.Helper()
	hoststest.Eventually(t, "host "+status, func() bool { return f.Must(t, "GET", "/hosts/"+id, nil)["status"] == status })
}

func (f *fixture) one(t *testing.T, sql string, args ...any) (s string) {
	t.Helper()
	if err := f.pool.QueryRow(context.Background(), sql, args...).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func (f *fixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := f.pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) instance(t *testing.T, hostID, name string) string {
	t.Helper()
	f.exec(t, `INSERT INTO approved_images (reference, kind) VALUES ('img', 'server') ON CONFLICT DO NOTHING`)
	f.exec(t, `INSERT INTO templates (name, kind, software, minecraft_version, image_id, memory_mb)
		SELECT 'paper', 'server', 'paper', '1.21.4', id, 2048 FROM approved_images ON CONFLICT DO NOTHING`)
	vol := f.one(t, `INSERT INTO volumes (host_id, engine_name, label) VALUES ($1, $2, $2) RETURNING id::text`, hostID, name)
	return f.one(t, `INSERT INTO instances (host_id, template_id, volume_id, name, kind, software, image_reference, source, eula_accepted_at)
		SELECT $1, id, $2, $3, 'server', 'paper', 'img', 'new', now() FROM templates RETURNING id::text`, hostID, vol, name)
}

func (f *fixture) try(n NewJob) (string, error) {
	var j Job
	err := pgx.BeginFunc(context.Background(), f.pool, func(tx pgx.Tx) (err error) {
		j, err = f.runner.Start(context.Background(), tx, n, Requester{UserID: f.auth.User.ID, Name: "root"})
		return err
	})
	return j.ID, err
}

func (f *fixture) job(t *testing.T, kind, host, inst string) string {
	t.Helper()
	id, err := f.try(NewJob{Type: kind, HostID: host, InstanceID: inst})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *fixture) wait(t *testing.T, id, state string) obj {
	t.Helper()
	var j obj
	hoststest.Eventually(t, "job "+state, func() bool { j = f.Must(t, "GET", "/jobs/"+id, nil); return j["state"] == state })
	return j
}

// deployed returns an instance that runs on the agent.
func (f *fixture) deployed(t *testing.T, host, name string) string {
	t.Helper()
	inst := f.instance(t, host, name)
	f.wait(t, f.job(t, "deploy", host, inst), Succeeded)
	return inst
}

func (f *fixture) outcomes(id string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.done[id])
}

func (f *fixture) batch(t *testing.T, n NewBatch) string {
	t.Helper()
	var b Batch
	if err := pgx.BeginFunc(context.Background(), f.pool, func(tx pgx.Tx) (err error) {
		b, err = f.runner.StartBatch(context.Background(), tx, n, Requester{Name: "nightly"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return b.ID
}

func (f *fixture) waitBatch(t *testing.T, id string) (b obj, states string) {
	t.Helper()
	hoststest.Eventually(t, "the end of the batch", func() bool { b = f.Must(t, "GET", "/batches/"+id, nil); return b["state"] != Running })
	var list []string
	for _, j := range b["jobs"].([]any) {
		list = append(list, j.(obj)["state"].(string))
	}
	return b, strings.Join(list, " ")
}

func TestJob(t *testing.T) {
	f := setup(t)
	res, err := http.Get(f.API.URL + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	live := make(chan string, 1000)
	go func() {
		for s := bufio.NewScanner(res.Body); s.Scan(); {
			live <- s.Text()
		}
	}()
	host, a := f.host(t, "alpha")
	inst := f.instance(t, host, "lobby")
	id := f.job(t, "deploy", host, inst)
	if _, err := f.try(NewJob{Type: "stop", HostID: host, InstanceID: inst}); !hasCode(err, CodeInstanceBusy) {
		t.Errorf("a second job: %v", err)
	}
	j := f.wait(t, id, Succeeded)
	steps := j["steps"].([]any)
	if len(steps) != 6 || steps[0].(obj)["name"] != "pull_image" || steps[5].(obj)["state"] != "succeeded" || j["progress"] != 100.0 ||
		j["requested_by"] != "root" || j["error"] != nil || j["started_at"] == nil || j["finished_at"] == nil {
		t.Errorf("got %v", j)
	}
	hoststest.Eventually(t, "the instance to run", func() bool { return f.one(t, `SELECT observed_state FROM instances`) == "running" })
	if s := f.one(t, `SELECT players_online || '/' || players_max FROM instances`); s != "2/20" {
		t.Errorf("players %s", s)
	}

	a.Control(t, "fail-next", obj{"action": "stop", "code": "stop_timeout"})
	id = f.job(t, "stop", host, inst)
	j = f.wait(t, id, Failed)
	if e := j["error"].(obj); e["code"] != "stop_timeout" || len(e["log_tail"].([]any)) == 0 {
		t.Errorf("got %v", e)
	}
	if got := f.outcomes(id); !slices.Equal(got, []string{"failed stop_timeout"}) {
		t.Errorf("Done saw %v", got)
	}
	if s := f.one(t, `SELECT string_agg(action || ' ' || outcome || ' ' || target_name, ', ' ORDER BY id) FROM audit_events WHERE job_id IS NOT NULL`); s != "job.deploy succeeded lobby, job.stop failed lobby" {
		t.Errorf("audit log: %s", s)
	}
	hoststest.Eventually(t, "the agent to forget its jobs", func() bool { return f.agentJobs(t, host) == 0 })

	seen := map[string]bool{}
	for end := time.After(5 * time.Second); !seen["host"] || !seen["deploy running"] || !seen["deploy succeeded"]; {
		select {
		case line := <-live:
			data, ok := strings.CutPrefix(line, "data: ")
			if !ok {
				if name, ok := strings.CutPrefix(line, "event: "); ok {
					seen[name] = true
				}
				continue
			}
			var o obj
			if err := json.Unmarshal([]byte(data), &o); err != nil {
				t.Fatal(err)
			}
			seen[fmt.Sprint(o["type"], " ", o["state"])] = true
		case <-end:
			t.Fatalf("missing events, got %v", seen)
		}
	}
}

func hasCode(err error, code string) bool {
	var e *httpapi.Error
	return errors.As(err, &e) && e.Code == code
}

func (f *fixture) agentJobs(t *testing.T, host string) int {
	t.Helper()
	c, err := f.inventory.Client(context.Background(), host)
	if err != nil {
		t.Fatal(err)
	}
	var out struct{ Items []any }
	if err := c.Call(context.Background(), "GET", "/operations", nil, &out); err != nil {
		t.Fatal(err)
	}
	return len(out.Items)
}

func TestLostConnection(t *testing.T) {
	f := setup(t)
	host, a := f.hostWith(t, "alpha", 200*time.Millisecond)
	inst := f.instance(t, host, "lobby")
	id := f.job(t, "deploy", host, inst)
	f.wait(t, id, Running)
	a.Control(t, "offline", obj{"seconds": 1})
	f.wait(t, id, Disconnected)
	f.wait(t, id, Succeeded)
	if got := f.outcomes(id); !slices.Equal(got, []string{Succeeded}) {
		t.Errorf("Done saw %v", got)
	}
}

func TestHostGoesAway(t *testing.T) {
	f := setup(t)
	host, a := f.host(t, "alpha")
	inst := f.deployed(t, host, "lobby")
	a.Stop()
	// The host still counts as online for a moment.
	id := f.job(t, "restart", host, inst)
	if e := f.wait(t, id, Failed)["error"].(obj); e["code"] != CodeHostOffline {
		t.Errorf("got %v", e)
	}
	f.waitHost(t, host, "offline")
	if _, err := f.try(NewJob{Type: "restart", HostID: host, InstanceID: inst}); !hasCode(err, CodeHostOffline) {
		t.Errorf("a job for an offline host: %v", err)
	}
}

func TestRefusedRequests(t *testing.T) {
	f := setup(t)
	host, _ := f.host(t, "alpha")
	inst := f.instance(t, host, "lobby")
	id, err := f.try(NewJob{Type: "restart", HostID: host, InstanceID: inst, Params: obj{"refuse": true}})
	if err != nil {
		t.Fatal(err)
	}
	if e := f.wait(t, id, Failed)["error"].(obj); e["code"] != "wrong_state" {
		t.Errorf("got %v", e)
	}
	// The agent does not know this instance.
	if e := f.wait(t, f.job(t, "restart", host, inst), Failed)["error"].(obj); e["code"] != "not_found" {
		t.Errorf("got %v", e)
	}
}

func TestPrepare(t *testing.T) {
	f := setup(t)
	host, _ := f.host(t, "alpha")
	var tries atomic.Int32
	set := func(do func(note func(string)) error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.prepare = do
	}
	steps := func(j obj) (out []string) {
		for _, x := range j["steps"].([]any) {
			out = append(out, x.(obj)["name"].(string)+" "+x.(obj)["state"].(string))
		}
		return out
	}

	// A passing problem is tried again.
	set(func(note func(string)) error {
		note("1 of 2")
		if tries.Add(1) == 1 {
			return errors.New("the line broke")
		}
		note("2 of 2")
		return nil
	})
	j := f.wait(t, f.job(t, "deploy", host, f.instance(t, host, "one")), Succeeded)
	got := steps(j)
	if tries.Load() != 2 || len(got) < 3 || got[0] != "get_files succeeded" || got[1] == got[0] || j["steps"].([]any)[0].(obj)["message"] != "2 of 2" {
		t.Errorf("%d tries, %v", tries.Load(), j["steps"])
	}

	set(func(note func(string)) error {
		note("1 of 2")
		return httpapi.Conflict("download_mismatch", "Not the right file")
	})
	id := f.job(t, "deploy", host, f.instance(t, host, "two"))
	j = f.wait(t, id, Failed)
	if got := steps(j); j["error"].(obj)["code"] != "download_mismatch" || !slices.Equal(got, []string{"get_files failed"}) {
		t.Errorf("got %v %v", j["error"], got)
	}
	if got := f.outcomes(id); !slices.Equal(got, []string{"failed download_mismatch"}) {
		t.Errorf("Done saw %v", got)
	}

	// Without anything to tell, there is no such step.
	set(nil)
	if got := steps(f.wait(t, f.job(t, "deploy", host, f.instance(t, host, "three")), Succeeded)); got[0] == "get_files succeeded" {
		t.Errorf("got %v", got)
	}
}

// The control plane stops during a job, and another process continues it.
func TestControlPlaneRestart(t *testing.T) {
	f := setup(t)
	host, _ := f.hostWith(t, "alpha", 200*time.Millisecond)
	inst := f.instance(t, host, "lobby")
	id := f.job(t, "deploy", host, inst)
	f.wait(t, id, Running)
	f.stop()
	if s := f.one(t, `SELECT state FROM jobs WHERE id = $1`, id); s != Running {
		t.Fatalf("the job is %s", s)
	}
	// As after a crash, River still takes the old entry for running.
	f.exec(t, `UPDATE river_job SET state = 'running', attempted_at = now(), finalized_at = NULL`)
	f.newRunner(t)
	f.start(t)
	f.wait(t, id, Succeeded)
	if got := f.outcomes(id); !slices.Equal(got, []string{Succeeded}) {
		t.Errorf("Done saw %v", got)
	}
	// The old entry comes back later and must change nothing.
	f.exec(t, `UPDATE river_job SET state = 'available' WHERE state = 'running'`)
	time.Sleep(300 * time.Millisecond)
	if got := f.outcomes(id); len(got) != 1 {
		t.Errorf("Done saw %v", got)
	}
}

func TestForgottenJobAndLostAcknowledgment(t *testing.T) {
	f := setup(t)
	host, a := f.host(t, "alpha")
	inst := f.deployed(t, host, "lobby")

	// The result is stored, but the agent never heard that.
	c, _ := f.inventory.Client(context.Background(), host)
	id := f.one(t, `INSERT INTO jobs (type, host_id, instance_id, requester_name, state, finished_at) VALUES ('stop', $1, $2, 'x', 'succeeded', now()) RETURNING id::text`, host, inst)
	if err := c.Call(context.Background(), "PUT", "/operations/"+id, obj{"action": "stop", "instance_id": inst, "warning_seconds": 0}, nil); err != nil {
		t.Fatal(err)
	}
	a.Control(t, "offline", obj{"seconds": 5}) // longer than OfflineAfter
	f.waitHost(t, host, "offline")
	f.waitHost(t, host, "online")
	hoststest.Eventually(t, "the acknowledgment", func() bool { return f.agentJobs(t, host) == 0 })

	// A job that the agent had started and then forgot must not run twice.
	f.stop()
	id = f.one(t, `INSERT INTO jobs (type, host_id, instance_id, requester_name, state, started_at) VALUES ('restart', $1, $2, 'x', 'running', now()) RETURNING id::text`, host, inst)
	f.newRunner(t)
	f.start(t)
	if e := f.wait(t, id, Failed)["error"].(obj); e["code"] != "agent_restarted" {
		t.Errorf("got %v", e)
	}
}

func TestBatches(t *testing.T) {
	f := setup(t)
	host, a := f.host(t, "alpha")
	var list []NewJob
	for i := range 3 {
		list = append(list, NewJob{Type: "restart", HostID: host, InstanceID: f.deployed(t, host, fmt.Sprint("s-", i))})
	}
	group := f.one(t, `INSERT INTO groups (name) VALUES ('all') RETURNING id::text`)
	n := NewBatch{Kind: GroupRestart, GroupID: group, Label: "all", Jobs: list}

	id := f.batch(t, n)
	if err := pgx.BeginFunc(context.Background(), f.pool, func(tx pgx.Tx) error {
		_, err := f.runner.StartBatch(context.Background(), tx, n, BySystem())
		return err
	}); !hasCode(err, CodeInstanceBusy) {
		t.Errorf("a second restart of the group: %v", err)
	}
	b, states := f.waitBatch(t, id)
	if b["state"] != Succeeded || states != "succeeded succeeded succeeded" || b["requested_by"] != "nightly" || b["rollback"] != nil {
		t.Errorf("got %v: %s", b, states)
	}
	jobs := b["jobs"].([]any)
	for i := 1; i < len(jobs); i++ {
		if jobs[i].(obj)["started_at"].(string) < jobs[i-1].(obj)["finished_at"].(string) {
			t.Error("two jobs ran at the same time")
		}
	}

	a.Control(t, "fail-next", obj{"action": "restart", "code": "start_failed"})
	b, states = f.waitBatch(t, f.batch(t, n))
	if b["state"] != Failed || states != "failed skipped skipped" {
		t.Errorf("got %v: %s", b["state"], states)
	}
	if got := f.outcomes(b["jobs"].([]any)[2].(obj)["id"].(string)); !slices.Equal(got, []string{Skipped}) {
		t.Errorf("Done saw %v", got)
	}

	id = f.batch(t, n)
	f.Must(t, "POST", "/batches/"+id+"/cancel", nil)
	b, states = f.waitBatch(t, id)
	if b["state"] != Canceled || states != "succeeded canceled canceled" {
		t.Errorf("got %v: %s", b["state"], states)
	}
	f.Must(t, "POST", "/batches/"+id+"/cancel", nil) // nothing left to do
	f.Fails(t, "not_found", "GET", "/batches/"+group, nil)

	// The second server is busy when its turn comes.
	n.Jobs = []NewJob{list[0], list[1]}
	f.exec(t, `INSERT INTO jobs (type, host_id, instance_id, requester_name, state) VALUES ('backup', $1, $2, 'x', 'queued')`, host, list[1].InstanceID)
	b, states = f.waitBatch(t, f.batch(t, n))
	if states != "succeeded failed" || b["jobs"].([]any)[1].(obj)["error"].(obj)["code"] != CodeInstanceBusy {
		t.Errorf("got %v: %s", b, states)
	}

	// Page by page, newest first, in the order of each batch.
	var paged []string
	for cursor := ""; ; {
		p := f.Must(t, "GET", "/jobs?limit=4&cursor="+cursor, nil)
		for _, j := range p["items"].([]any) {
			paged = append(paged, j.(obj)["id"].(string))
		}
		if p["next_cursor"] == nil {
			break
		}
		cursor = p["next_cursor"].(string)
	}
	want := f.one(t, `SELECT string_agg(id::text, ' ' ORDER BY created_at DESC, batch_position DESC NULLS LAST) FROM jobs`)
	if strings.Join(paged, " ") != want {
		t.Errorf("got  %v\nwant %s", paged, want)
	}
	if got := f.Must(t, "GET", "/jobs?batch_id="+id+"&state=canceled", nil)["items"].([]any); len(got) != 2 {
		t.Errorf("%d canceled jobs", len(got))
	}
}

func TestRollback(t *testing.T) {
	f := setup(t)
	near, a := f.host(t, "alpha")
	far, b := f.host(t, "beta")
	one, two := f.deployed(t, near, "one"), f.deployed(t, far, "two")
	jobOne, jobTwo := NewJob{Type: "restart", HostID: near, InstanceID: one}, NewJob{Type: "restart", HostID: far, InstanceID: two}
	f.undo = []NewJob{jobTwo, jobOne}
	n := NewBatch{Kind: ProxyAssignment, Label: "hub", Previous: obj{"was": 1}, Jobs: []NewJob{jobTwo, jobOne, jobTwo}}

	// The far host goes offline while the change fails. Its part waits.
	a.Control(t, "fail-next", obj{"action": "restart", "code": "start_failed"})
	id := f.batch(t, n)
	f.Fails(t, "wrong_state", "POST", "/batches/"+id+"/cancel", nil)
	f.wait(t, f.Must(t, "GET", "/batches/"+id, nil)["jobs"].([]any)[0].(obj)["id"].(string), Succeeded)
	b.Control(t, "offline", obj{"seconds": 5}) // longer than OfflineAfter
	got, states := f.waitBatch(t, id)
	if got["state"] != Failed || got["rollback"] != Succeeded || states != "succeeded failed skipped succeeded succeeded" {
		t.Errorf("got %v, rollback %v: %s", got["state"], got["rollback"], states)
	}
	if by := got["jobs"].([]any)[4].(obj)["requested_by"]; by != "system" {
		t.Errorf("requested by %v", by)
	}

	// A rollback goes on after a failure.
	a.Control(t, "fail-next", obj{"action": "restart", "code": "start_failed"})
	f.undo = []NewJob{{Type: "restart", HostID: far, InstanceID: two, Params: obj{"refuse": true}}, jobOne}
	got, states = f.waitBatch(t, f.batch(t, n))
	if got["state"] != Failed || got["rollback"] != Failed || states != "succeeded failed skipped failed succeeded" {
		t.Errorf("got %v, rollback %v: %s", got["state"], got["rollback"], states)
	}
}

func TestStreamHidesImportsFromViewers(t *testing.T) {
	hub := events.NewHub()
	r := &Runner{cfg: Config{Hub: hub}}
	hub.Register("import", "admin", func(context.Context, string) (any, error) { return obj{"kind": "import"}, nil })
	hub.Register("host", "viewer", func(context.Context, string) (any, error) { return obj{"kind": "host"}, nil })
	srv, err := httpapi.New(httpapi.Config{Auth: apitest.Auth{User: httpapi.User{Name: "vera", Role: "viewer"}}})
	if err != nil {
		t.Fatal(err)
	}
	srv.HandleStream("streamEvents", r.streamEvents)
	h, err := srv.Build()
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.Get(apitest.Serve(t, h).URL + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go hub.Run(ctx)
	lines := bufio.NewScanner(res.Body)
	lines.Scan() // connected, so subscribed
	hub.Changed("import", "1")
	hub.Changed("host", "1")
	for lines.Scan() {
		if strings.Contains(lines.Text(), "import") {
			t.Error("a viewer saw an import")
		}
		if strings.HasPrefix(lines.Text(), "data:") {
			return
		}
	}
	t.Error("no event")
}
