package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"craftmatrix/internal/hosts"
	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/hosts/hoststest"
	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/apitest"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/db/dbtest"
	"craftmatrix/internal/platform/events"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/platform/secrets"
	"craftmatrix/pkg/enroll"

	"github.com/jackc/pgx/v5"
)

// fixture is a control plane without M1, with real mock agents.
type fixture struct {
	*apitest.Client
	*Service
	inventory *hosts.Service
	user      httpapi.User
	mods      *fakeMods
	imports   chan string // outcomes given to ImportDone
	paper     string      // template ids
	fabric    string
	velocity  string
	bedrock   string
}

// fakeMods stands in for M9.
type fakeMods struct {
	mu     sync.Mutex
	none   bool
	locked map[string]bool // by instance
	added  []bool          // behindProxy of each new server
	ended  []string        // jobs given to Started
}

func (m *fakeMods) Available(context.Context, db.Querier, string, string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.none, nil
}
func (m *fakeMods) AddNew(_ context.Context, _ pgx.Tx, _, _, _ string, behindProxy bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.added = append(m.added, behindProxy)
	return nil
}
func (m *fakeMods) NewFiles(context.Context, db.Querier, string, string) ([]PluginFile, error) {
	return []PluginFile{}, nil
}
func (m *fakeMods) Join(ctx context.Context, tx pgx.Tx, id string) (*jobs.NewJob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.locked[id] = true
	var host string
	err := tx.QueryRow(ctx, `SELECT host_id FROM instances WHERE id = $1`, id).Scan(&host)
	return &jobs.NewJob{Type: "sync_plugins", HostID: host, InstanceID: id}, err
}
func (m *fakeMods) Leave(ctx context.Context, tx pgx.Tx, id string) (*jobs.NewJob, error) {
	job, err := m.Join(ctx, tx, id)
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.locked, id)
	return job, err
}
func (m *fakeMods) started(_ context.Context, _ pgx.Tx, j jobs.Job, o jobs.Outcome) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ended = append(m.ended, fmt.Sprint(j.Type, " ", o.State, " ", j.VolumeID != nil))
	return nil
}

func setup(t *testing.T) *fixture {
	t.Helper()
	t.Parallel()
	pool, hub := dbtest.New(t), events.NewHub()
	ctx, cancel := context.WithCancel(context.Background())
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	box, _ := secrets.NewBox(make([]byte, 32))
	ca, err := enroll.NewCA()
	must(err)
	f := &fixture{mods: &fakeMods{locked: map[string]bool{}}, imports: make(chan string, 10)}
	f.inventory, err = hosts.New(hosts.Config{Pool: pool, Box: box, CA: ca, Hub: hub, PublicURL: "https://panel.example", Install: hoststest.Files(),
		// PostgreSQL needs a second to end a deadlock. A host must not count as offline by then.
		PollEvery: 100 * time.Millisecond, EnrollEvery: 100 * time.Millisecond, OfflineAfter: 3 * time.Second})
	must(err)
	f.user = httpapi.User{Name: "root", Role: "admin"}
	must(pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, role) VALUES ('root', 'x', 'admin') RETURNING id`).Scan(&f.user.ID))
	auth := apitest.Auth{User: f.user}
	runner, err := jobs.New(jobs.Config{Pool: pool, Hub: hub, Agents: f.inventory, Auth: auth, RetryEvery: 50 * time.Millisecond, OfflineAfter: 500 * time.Millisecond})
	must(err)
	runner.Register("sync_plugins", jobs.Action{Request: func(_ context.Context, _ db.Querier, j jobs.Job) (any, error) {
		return obj{"action": "sync_plugins", "instance_id": j.InstanceID, "revision": 1, "plugins": []any{}, "restart": false, "warning_seconds": 0}, nil
	}, Done: func(context.Context, pgx.Tx, jobs.Job, jobs.Outcome) error { return nil }})
	f.Service = New(Config{Pool: pool, Box: box, Hub: hub, Runner: runner, Agents: f.inventory, Mods: f.mods, Started: f.mods.started, CheckEvery: time.Hour, SendAgain: 20 * time.Millisecond,
		ImportDone: func(_ context.Context, _ pgx.Tx, id string, ok bool) error {
			f.imports <- fmt.Sprint(id, " ", ok)
			return nil
		}})
	f.inventory.OnRemove(runner.HostRemoved)
	f.inventory.OnRemove(f.HostRemoved)
	f.inventory.Observe(f.Observe)
	f.inventory.OnOnline(runner.HostOnline)
	srv, err := httpapi.New(httpapi.Config{Auth: auth})
	must(err)
	srv.Handle(f.inventory.Handlers())
	srv.Handle(runner.Handlers())
	srv.Handle(f.Handlers())
	srv.Handle(map[string]httpapi.Handler{"replaceWorld": f.replaceWorld})
	for op, h := range f.Streams() {
		srv.HandleStream(op, h)
	}
	h, err := srv.Build()
	must(err)
	f.Client = apitest.Serve(t, h).Client()
	must(f.addFirstTemplates(ctx))
	var wg sync.WaitGroup
	wg.Go(func() { f.inventory.Run(ctx) })
	wg.Go(func() { hub.Run(ctx) })
	wg.Go(func() {
		if err := runner.Run(ctx); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(func() { cancel(); wg.Wait() })
	for _, x := range f.list(t, "/templates") {
		if x["kind"] == "proxy" {
			f.velocity = x["id"].(string)
		} else if x["software"] == "bedrock" {
			f.bedrock = x["id"].(string)
		} else {
			f.paper = x["id"].(string)
			f.fabric = f.Must(t, "POST", "/templates", obj{"name": "Fabric", "kind": "server", "software": "fabric", "minecraft_version": "1.21.4", "image_id": x["image_id"], "memory_mb": 1024})["id"].(string)
		}
	}
	return f
}

func (f *fixture) list(t *testing.T, path string) (out []obj) {
	t.Helper()
	for _, x := range f.Must(t, "GET", path, nil)["items"].([]any) {
		out = append(out, x.(obj))
	}
	return out
}

func (f *fixture) sql(t *testing.T, sql string, args ...any) (s string) {
	t.Helper()
	if err := f.Pool.QueryRow(context.Background(), sql, args...).Scan(&s); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return s
}

func (f *fixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := f.Pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// host enrolls a mock agent. private is its address for proxies elsewhere.
func (f *fixture) host(t *testing.T, name, private string) (string, *hoststest.Agent) {
	t.Helper()
	port := hoststest.FreePort(t)
	out := f.Must(t, "POST", "/hosts", obj{"name": name, "agent_address": "127.0.0.1", "agent_port": port, "network_mode": "shared", "private_address": private})
	id := out["host"].(obj)["id"].(string)
	a := hoststest.Start(t, port, out["token"].(string))
	f.waitHost(t, id, "online")
	return id, a
}

func (f *fixture) waitHost(t *testing.T, id, status string) {
	t.Helper()
	hoststest.Eventually(t, "host to be "+status, func() bool { return f.sql(t, `SELECT status FROM hosts WHERE id = $1`, id) == status })
}

func (f *fixture) get(t *testing.T, id string) obj {
	t.Helper()
	return f.Must(t, "GET", "/instances/"+id, nil)
}

func (f *fixture) waitState(t *testing.T, id, state string) {
	t.Helper()
	hoststest.Eventually(t, "instance to be "+state, func() bool { return f.get(t, id)["state"] == state })
}

// job waits for the end of a job and returns its state with the error code.
func (f *fixture) job(t *testing.T, j any) string {
	t.Helper()
	id := j.(obj)["id"].(string)
	var out string
	hoststest.Eventually(t, "job to end", func() bool {
		out = f.sql(t, `SELECT concat_ws(' ', CASE WHEN finished_at IS NULL THEN '...' END, state, error_code) FROM jobs WHERE id = $1`, id)
		return !strings.HasPrefix(out, "...")
	})
	return out
}

func (f *fixture) do(t *testing.T, want, method, path string, body any) {
	t.Helper()
	if got := f.job(t, f.Must(t, method, path, body)); got != want {
		t.Fatalf("%s %s: %s, want %s", method, path, got, want)
	}
}

// batch waits for the end of a batch. It returns its state, its rollback and
// what each job did, such as "restart lobby succeeded".
func (f *fixture) batch(t *testing.T, b any) (state string, done []string) {
	t.Helper()
	id := b.(obj)["id"].(string)
	var out obj
	hoststest.Eventually(t, "batch to end", func() bool {
		out = f.Must(t, "GET", "/batches/"+id, nil)
		return out["state"] != "running"
	})
	for _, x := range out["jobs"].([]any) {
		j := x.(obj)
		done = append(done, fmt.Sprintf("%s %s %s", j["type"], f.sql(t, `SELECT name FROM instances WHERE id = $1`, j["instance_id"]), j["state"]))
	}
	state = out["state"].(string)
	if out["rollback"] != nil {
		state += " " + out["rollback"].(string)
	}
	return state, done
}

func (f *fixture) body(name, template, host string, more obj) obj {
	b := obj{"name": name, "template_id": template, "host_id": host, "exposure": "proxy_only", "eula_accepted": true, "memory_mb": 1024}
	for k, v := range more {
		b[k] = v
	}
	return b
}

func direct(port int) obj { return obj{"exposure": "direct", "host_port": port} }

// deploy returns the id of a running instance.
func (f *fixture) deploy(t *testing.T, name, template, host string, more obj) string {
	t.Helper()
	out := f.Must(t, "POST", "/instances", f.body(name, template, host, more))
	id := out["instance"].(obj)["id"].(string)
	if out["batch"] != nil {
		if s, done := f.batch(t, out["batch"]); s != "succeeded" {
			t.Fatal(s, done)
		}
	} else if s := f.job(t, out["job"]); s != "succeeded" {
		t.Fatal(name, s)
	}
	f.waitState(t, id, "running")
	return id
}

func equal[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if a, b := fmt.Sprint(got), fmt.Sprint(want); a != b {
		t.Errorf("%s: got %s, want %s", what, a, b)
	}
}

func TestDeployAndControl(t *testing.T) {
	f := setup(t)
	host, agent := f.host(t, "one", "10.0.0.1")
	f.Fails(t, "eula_not_accepted", "POST", "/instances", f.body("a1", f.paper, host, obj{"eula_accepted": false}))
	f.Fails(t, "invalid_request", "POST", "/instances", f.body("a1", f.paper, host, obj{"exposure": "direct"}))
	f.Fails(t, "wrong_state", "POST", "/instances", f.body("a1", f.velocity, host, nil))
	f.Fails(t, "insufficient_capacity", "POST", "/instances", f.body("a1", f.paper, host, obj{"memory_mb": 900000}))
	for mb, fits := range map[int]bool{32768 - 400: true, 32768 - 399: false} { // some is kept for the host itself
		for _, r := range f.Must(t, "POST", "/placement-checks", obj{"memory_mb": mb})["items"].([]any) {
			equal(t, fmt.Sprint(mb, " MB fit"), r.(obj)["fits"], any(fits))
		}
	}
	f.Fails(t, "locked_setting", "POST", "/instances", f.body("a1", f.paper, host, obj{"settings": obj{"properties": obj{"online-mode": "false"}}}))
	f.Fails(t, "locked_setting", "POST", "/instances", f.body("a1", f.paper, host, obj{"settings": obj{"properties": obj{"enforce-whitelist": "true"}}})) // the agent refuses it
	f.Fails(t, "invalid_request", "POST", "/instances", f.body("a1", f.paper, host, obj{"settings": obj{"properties": obj{"_foo": "true"}}}))
	f.Fails(t, "port_unavailable", "POST", "/instances", f.body("a1", f.paper, host, direct(25650))) // backend range

	more := direct(25565)
	more["initial_whitelist"], more["settings"] = []string{"Steve"}, obj{"motd": "Hi", "seed": "42"}
	id := f.deploy(t, "lobby", f.paper, host, more)
	v := f.get(t, id)
	equal(t, "view", fmt.Sprint(v["host_port"], v["source"], v["minecraft_version"], v["settings"]), "25565new26.3map[motd:Hi seed:42]")
	equal(t, "whitelist", f.Must(t, "GET", "/instances/"+id+"/players", nil)["whitelist"].([]any)[0], any("Steve"))
	f.Fails(t, "name_taken", "POST", "/instances", f.body("lobby", f.paper, host, nil))
	f.Fails(t, "port_unavailable", "POST", "/instances", f.body("b1", f.paper, host, direct(25565)))
	f.Fails(t, "port_unavailable", "POST", "/instances", f.body("b1", f.paper, host, direct(9443))) // the agent's own
	for _, r := range f.Must(t, "POST", "/placement-checks", obj{"memory_mb": 31800, "host_port": 25565})["items"].([]any) {
		equal(t, "placement", r.(obj)["problems"], any([]string{"not_enough_memory", "port_used"}))
	}

	path := "/instances/" + id
	f.Fails(t, "wrong_state", "POST", path+"/start", nil)
	first := f.Must(t, "POST", path+"/restart", obj{"message": "Back soon"})
	f.Fails(t, "instance_busy", "POST", path+"/stop", obj{})
	equal(t, "active job", f.get(t, id)["active_job_id"], first["id"])
	equal(t, "restart", f.job(t, first), "succeeded")
	f.waitState(t, id, "running")
	agent.Control(t, "fail-next", obj{"action": "stop", "code": "stop_timeout"})
	f.do(t, "failed stop_timeout", "POST", path+"/stop", obj{"warning_seconds": 0})
	f.waitState(t, id, "running")
	equal(t, "wanted state", f.sql(t, `SELECT desired_state FROM instances WHERE id = $1`, id), "running")
	f.Fails(t, "invalid_request", "POST", path+"/kill", obj{"confirm_data_loss": false})
	f.do(t, "succeeded", "POST", path+"/kill", obj{"confirm_data_loss": true})
	f.waitState(t, id, "stopped")
	f.do(t, "succeeded", "POST", path+"/start", nil)
	f.waitState(t, id, "running")
	f.do(t, "succeeded", "POST", path+"/stop", obj{})
	f.waitState(t, id, "stopped")
	equal(t, "wanted state", f.sql(t, `SELECT desired_state FROM instances WHERE id = $1`, id), "stopped")

	agent.Stop()
	f.waitHost(t, host, "offline")
	f.Fails(t, "host_offline", "POST", path+"/start", nil)
	f.Fails(t, "host_offline", "POST", "/instances", f.body("b1", f.paper, host, nil))
	f.Fails(t, "host_offline", "GET", path+"/players", nil)
}

func TestFailedDeploymentLeavesNothing(t *testing.T) {
	f := setup(t)
	host, agent := f.host(t, "one", "10.0.0.1")
	proxy := f.deploy(t, "proxy", f.velocity, host, direct(25565))
	try := func(code string, more obj) string {
		t.Helper()
		agent.Control(t, "fail-next", obj{"action": "deploy", "code": code})
		out := f.Must(t, "POST", "/instances", f.body("lobby", f.paper, host, more))
		equal(t, "deploy", f.job(t, out["job"]), "failed "+code)
		return out["instance"].(obj)["id"].(string)
	}
	id := try("image_pull_failed", direct(25570))
	equal(t, "instance", f.get(t, id)["state"], any("removed"))
	equal(t, "volumes", len(f.list(t, "/volumes")), 1)
	equal(t, "started", f.mods.ended, []string{"deploy succeeded true", "deploy failed true"})
	equal(t, "deleted volumes", len(f.list(t, "/volumes?state=deleted")), 1)

	// The name and port are free again. Behind a proxy, the list is untouched.
	try("health_check_failed", obj{"proxy": obj{"proxy_id": proxy, "alias": "lobby", "confirm_restarts": true}})
	c := f.Must(t, "GET", "/instances/"+proxy+"/proxy", nil)
	equal(t, "proxy", fmt.Sprint(c["revision"], c["applied_revision"], c["backends"]), "1 1 []")

	// Nobody knows how far an interrupted one came, so it stays in the list.
	id = try("agent_restarted", nil)
	hoststest.Eventually(t, "a known state", func() bool { return f.get(t, id)["state"] != "creating" })
	equal(t, "remove", f.job(t, f.Must(t, "DELETE", "/instances/"+id+"?confirm_name=lobby", nil)["job"]), "failed not_found")
	equal(t, "instance", f.get(t, id)["state"], any("removed"))
	f.deploy(t, "lobby", f.paper, host, direct(25570))
}

func (f *fixture) settings(t *testing.T, id string) (latest int, active, waiting obj) {
	t.Helper()
	v := f.Must(t, "GET", "/instances/"+id+"/settings", nil)
	waiting, _ = v["waiting"].(obj)
	return int(v["latest"].(float64)), v["active"].(obj), waiting
}

func TestSettings(t *testing.T) {
	f := setup(t)
	host, agent := f.host(t, "one", "10.0.0.1")
	id := f.deploy(t, "lobby", f.paper, host, obj{"settings": obj{"seed": "42"}})
	path := "/instances/" + id
	config := func(memory int, settings obj) obj {
		settings["seed"] = "42"
		return obj{"memory_mb": memory, "cpu_limit": nil, "stop_timeout_seconds": 60, "settings": settings}
	}
	save := func(basedOn int, c obj) obj { return obj{"based_on": basedOn, "config": c} }
	f.Fails(t, "locked_setting", "PUT", path+"/settings", save(1, obj{"memory_mb": 1024, "cpu_limit": nil, "stop_timeout_seconds": 60, "settings": obj{"seed": "43"}}))
	f.Fails(t, "locked_setting", "PUT", path+"/settings", save(1, config(1024, obj{"properties": obj{"level-type": "flat"}})))
	f.Fails(t, "insufficient_capacity", "PUT", path+"/settings", save(1, config(999999, obj{})))

	f.Must(t, "PUT", path+"/settings", save(1, config(2048, obj{"motd": "two"})))
	f.Fails(t, "stale_revision", "PUT", path+"/settings", save(1, config(2048, obj{})))
	f.Must(t, "PUT", path+"/settings", save(2, config(3072, obj{"motd": "three"})))
	latest, now, waiting := f.settings(t, id)
	equal(t, "settings", fmt.Sprint(latest, now["number"], waiting["number"], waiting["state"], waiting["changed_by"]), "3 1 3pendingroot")

	// A restart that is rolled back marks them as failed, and one that never
	// got that far keeps them waiting.
	agent.Control(t, "fail-next", obj{"action": "configure_instance", "code": "stop_timeout"})
	f.do(t, "failed stop_timeout", "POST", path+"/restart", obj{})
	_, _, waiting = f.settings(t, id)
	equal(t, "waiting", waiting["state"], any("pending"))
	f.waitState(t, id, "running")
	agent.Control(t, "fail-next", obj{"action": "configure_instance", "code": "config_rolled_back"})
	f.do(t, "failed config_rolled_back", "POST", path+"/restart", obj{})
	_, now, waiting = f.settings(t, id)
	equal(t, "after a rollback", fmt.Sprint(now["number"], waiting["state"], waiting["error"] != nil), "1failedtrue")
	f.Must(t, "DELETE", path+"/settings", nil)
	f.Fails(t, "wrong_state", "DELETE", path+"/settings", nil)

	// The same when a stopped server is started. It then runs with the old ones.
	f.waitState(t, id, "running")
	f.do(t, "succeeded", "POST", path+"/stop", obj{})
	f.waitState(t, id, "stopped")
	f.Must(t, "PUT", path+"/settings", save(3, config(3072, obj{"motd": "bad"})))
	agent.Control(t, "fail-next", obj{"action": "configure_instance", "code": "config_rolled_back"})
	f.do(t, "failed config_rolled_back", "POST", path+"/start", nil)
	f.waitState(t, id, "running")
	_, now, waiting = f.settings(t, id)
	equal(t, "after a rollback of a start", fmt.Sprint(now["number"], waiting["state"]), "1failed")
	equal(t, "wanted state", f.sql(t, `SELECT desired_state FROM instances WHERE id = $1`, id), "running")

	// Now it works, and also starts a stopped server.
	f.do(t, "succeeded", "POST", path+"/stop", obj{})
	f.waitState(t, id, "stopped")
	body := save(4, config(3072, obj{"motd": "four"}))
	body["restart"] = true
	equal(t, "apply", f.job(t, f.Must(t, "PUT", path+"/settings", body)["job"]), "succeeded")
	f.waitState(t, id, "running")
	v := f.get(t, id)
	equal(t, "in use", fmt.Sprint(v["memory_mb"], v["settings"].(obj)["motd"]), "3072four")
	states := ""
	for _, r := range f.list(t, path+"/settings/revisions") {
		states += r["state"].(string) + " "
	}
	equal(t, "history", states, "active failed replaced replaced replaced ")

	// A newer change saved during a restart does not get lost.
	f.Must(t, "PUT", path+"/settings", save(5, config(3072, obj{"motd": "five"})))
	job := f.Must(t, "POST", path+"/restart", obj{})
	hoststest.Eventually(t, "the request", func() bool {
		return f.sql(t, `SELECT coalesce(params ->> 'revision', '') FROM jobs WHERE id = $1`, job["id"]) == "6"
	})
	f.Fails(t, "instance_busy", "DELETE", path+"/settings", nil)
	f.Must(t, "PUT", path+"/settings", save(6, config(3072, obj{"motd": "six"})))
	equal(t, "restart", f.job(t, job), "succeeded")
	_, now, waiting = f.settings(t, id)
	equal(t, "settings", fmt.Sprint(now["number"], waiting["number"]), "6 7")
}

func TestPlayersAndFiles(t *testing.T) {
	f := setup(t)
	host, _ := f.host(t, "one", "10.0.0.1")
	id := f.deploy(t, "lobby", f.paper, host, nil)
	path := "/instances/" + id
	f.do(t, "succeeded", "POST", path+"/players", obj{"changes": []obj{{"action": "ban", "name": "Alex", "reason": "Griefing"}}})
	equal(t, "bans", f.Must(t, "GET", path+"/players", nil)["bans"], any([]any{obj{"name": "Alex", "reason": "Griefing"}}))

	online := f.Must(t, "GET", path+"/online-players", nil)
	equal(t, "online", fmt.Sprint(online["online"], online["names"]), "1 [Steve]") // the ban disconnected Alex
	f.Fails(t, "not_found", "POST", path+"/kick", obj{"name": "Alex"})
	f.Fails(t, "invalid_request", "POST", path+"/kick", obj{"name": "a\nstop"})
	f.Must(t, "POST", path+"/kick", obj{"name": "Steve", "reason": "Be nice"})
	equal(t, "audit", f.sql(t, `SELECT details ->> 'player' || ' ' || (details ->> 'reason') FROM audit_events WHERE action = 'kickPlayer'`), "Steve Be nice")
	equal(t, "online after a kick", f.Must(t, "GET", path+"/online-players", nil)["online"], any(0.0))

	name := f.list(t, path+"/config-files")[0]["path"].(string)
	file := path + "/config-files/content?path=" + strings.ReplaceAll(name, "/", "%2F")
	old := f.Must(t, "GET", file, nil)
	f.Fails(t, "stale_revision", "PUT", file, obj{"based_on": "x", "content": "a: 1"})
	f.Fails(t, "file_not_allowed", "GET", path+"/config-files/content?path=..%2Fsecret.yml", nil)
	f.Fails(t, "file_not_allowed", "GET", path+"/config-files/content?path=forwarding.secret", nil)
	f.Fails(t, "file_not_allowed", "PUT", path+"/config-files/content?path=server.properties", obj{"based_on": "x", "content": "a: 1"})
	f.Must(t, "PUT", file, obj{"based_on": old["sha256"], "content": "a: 1"})
	f.Must(t, "DELETE", file, nil)
	f.Fails(t, "not_found", "GET", file+"&version=waiting", nil)
	f.Must(t, "PUT", file, obj{"based_on": old["sha256"], "content": "a: 2"})
	f.waitState(t, id, "running")
	f.do(t, "succeeded", "POST", path+"/restart", obj{})
	equal(t, "file", f.Must(t, "GET", file, nil)["content"], any("a: 2"))
	equal(t, "audit", f.sql(t, `SELECT string_agg(action, ' ' ORDER BY id) FROM audit_events WHERE details ? 'path'`), "saveConfigFile discardConfigFile saveConfigFile")
}

func TestCommands(t *testing.T) {
	f := setup(t)
	host, _ := f.host(t, "one", "10.0.0.1")
	id := f.deploy(t, "lobby", f.paper, host, nil)
	f.waitState(t, id, "running")
	path := "/instances/" + id + "/commands"
	equal(t, "answer", f.Must(t, "POST", path, obj{"command": " /list "})["output"], any("There are 1 of a max of 20 players online: Alex"))
	for _, c := range []string{"stop", "/minecraft:stop", "Restart now", "-h", " / ", "say a\nstop", strings.Repeat("\u00e9", 900)} {
		f.Fails(t, "invalid_request", "POST", path, obj{"command": c})
	}
	f.do(t, "succeeded", "POST", "/instances/"+id+"/stop", obj{})
	f.waitState(t, id, "stopped")
	f.Fails(t, "wrong_state", "POST", path, obj{"command": "say hi"})
	equal(t, "audit", f.sql(t, `SELECT string_agg(outcome || ' ' || (details ->> 'command'), ', ' ORDER BY id) FROM audit_events WHERE action = 'sendCommand'`), "succeeded list, failed say hi")
}

// raw sends a request whose body or answer is not JSON.
func (f *fixture) raw(t *testing.T, method, path, body string, header ...string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, f.API.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-CSRF-Token", f.CSRF)
	for i := 0; i < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	res, err := f.HTTP.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, string(b)
}

func TestFileManager(t *testing.T) {
	f := setup(t)
	host, agent := f.host(t, "one", "10.0.0.1")
	id := f.deploy(t, "lobby", f.paper, host, nil)
	files := "/instances/" + id + "/files"
	names := func(dir string) string {
		t.Helper()
		var out []string
		for _, x := range f.list(t, files+"?path="+dir) {
			out = append(out, fmt.Sprint(x["name"], ":", x["type"], ":", x["access"]))
		}
		return strings.Join(out, " ")
	}
	equal(t, "folder", names("plugins"), "Demo:folder:full Demo.jar:file:full")
	if top := f.list(t, files); len(top) < 5 {
		t.Error("top folder:", top)
	}
	for _, p := range []string{"..", "a//b", "/etc", "a/../b"} {
		f.Fails(t, "file_not_allowed", "GET", files+"?path="+p, nil)
	}
	f.Fails(t, "not_found", "GET", files+"?path=none", nil)

	send := func(want int, p, body string) {
		t.Helper()
		if res, _ := f.raw(t, "PUT", files+"/content?"+p, body); res.StatusCode != want {
			t.Errorf("upload %s: %s", p, res.Status)
		}
	}
	send(204, "path=plugins/new/a%20b.txt", "one")
	send(409, "path=plugins/new/a%20b.txt", "two")
	send(204, "path=plugins/new/a%20b.txt&replace=true", "three")
	send(204, "path=plugins/new/empty.txt", "")
	send(403, "path=eula.txt&replace=true", "eula=false")
	// In pieces, because proxies often limit the size of a request.
	piece := func(want int, query, id string, from int, part string) {
		t.Helper()
		res, body := f.raw(t, "PUT", files+"/content?"+query, part, "Upload-Id", "00000000-0000-4000-8000-00000000000"+id, "Upload-Offset", fmt.Sprint(from), "Upload-Length", "9")
		if res.StatusCode != want {
			t.Errorf("piece at %d: %s %s", from, res.Status, body)
		}
	}
	const pieces = "path=pieces/a.txt"
	piece(202, pieces, "1", 0, "one ")
	piece(202, pieces, "1", 4, "two")
	f.Fails(t, "not_found", "GET", files+"?path=pieces", nil)
	piece(202, pieces, "1", 4, "two") // the answer was lost
	piece(204, pieces, "1", 7, " 3")
	piece(204, pieces, "1", 7, " 3")
	if _, body := f.raw(t, "GET", files+"/content?"+pieces, ""); body != "one two 3" {
		t.Errorf("from pieces: %q", body)
	}
	piece(409, pieces, "2", 4, "two")
	piece(400, pieces, "x", 0, "one")
	send(403, "path=../x", "x")
	send(400, "replace=true", "x")

	res, body := f.raw(t, "GET", files+"/content?path=plugins/new/a%20b.txt", "")
	equal(t, "download", body+" "+res.Header.Get("Content-Disposition"), `three attachment; filename="a b.txt"`)
	res, body = f.raw(t, "GET", files+"/content", "")
	equal(t, "everything", body[:2]+" "+res.Header.Get("Content-Disposition"), "PK attachment; filename=lobby.zip")
	f.Fails(t, "file_not_allowed", "GET", files+"/content?path=forwarding.secret", nil)

	change := func(c ...obj) obj { return obj{"changes": c} }
	f.Must(t, "POST", files, change(obj{"action": "create_folder", "path": "x"}, obj{"action": "move", "path": "plugins/new", "to": "x/old"}))
	equal(t, "moved", names("x/old"), "a b.txt:file:full empty.txt:file:full")
	f.Fails(t, "name_taken", "POST", files, change(obj{"action": "create_folder", "path": "x"}))
	f.Fails(t, "invalid_request", "POST", files, change(obj{"action": "move", "path": "x"}))
	f.Fails(t, "invalid_request", "POST", files, change(obj{"action": "delete", "path": "x", "to": "y"}))
	f.Fails(t, "file_not_allowed", "POST", files, change(obj{"action": "move", "path": "x", "to": "../y"}))
	f.Fails(t, "invalid_request", "POST", files, change())
	f.Must(t, "POST", files, change(obj{"action": "delete", "path": "x"}))
	f.Fails(t, "not_found", "GET", files+"?path=x", nil)

	// The download of everything is a .zip file, which can be unpacked again.
	send(204, "path=All.mcworld", body)
	unzip := func(from, to string) obj { return obj{"path": from, "to": to} }
	f.Must(t, "POST", files+"/unzip", unzip("All.mcworld", "worlds/All"))
	equal(t, "unzipped", strings.Contains(names("worlds/All"), "bukkit.yml:file:full"), true)
	f.Fails(t, "name_taken", "POST", files+"/unzip", unzip("All.mcworld", "worlds/All"))
	f.Fails(t, "archive_invalid", "POST", files+"/unzip", unzip("bukkit.yml", "y"))
	f.Fails(t, "not_found", "POST", files+"/unzip", unzip("none.zip", "y"))
	f.Fails(t, "file_not_allowed", "POST", files+"/unzip", unzip("All.mcworld", "../y"))
	equal(t, "unzip audit", f.sql(t, `SELECT string_agg(outcome || ' ' || (details ->> 'to'), ', ' ORDER BY id) FROM audit_events WHERE action = 'unzipFile'`),
		"succeeded worlds/All, failed worlds/All, failed y, failed y")

	text := "/instances/" + id + "/config-files/content?path=plugins/Demo/scripts/hello.sk"
	old := f.Must(t, "GET", text, nil)
	now := f.Must(t, "PUT", text, obj{"based_on": old["sha256"], "content": "changed", "when": "now"})
	equal(t, "saved at once", fmt.Sprint(now["version"], f.Must(t, "GET", text, nil)["content"]), "currentchanged")

	equal(t, "audit", f.sql(t, `SELECT string_agg(action || ' ' || outcome, ', ' ORDER BY id) FROM audit_events WHERE action IN ('uploadFile', 'changeFiles')`),
		"uploadFile succeeded, uploadFile succeeded, uploadFile succeeded, uploadFile succeeded, changeFiles succeeded, changeFiles failed, changeFiles succeeded, uploadFile succeeded")
	equal(t, "audit details", f.sql(t, `SELECT details #>> '{changes,1,to}' FROM audit_events WHERE action = 'changeFiles' ORDER BY id LIMIT 1`), "x/old")
	agent.Stop()
	f.waitHost(t, host, "offline")
	f.Fails(t, "host_offline", "GET", files, nil)
	send(409, "path=late.txt", "x")
}

func TestOldAgentError(t *testing.T) {
	var e *httpapi.Error
	old := &agentapi.Error{Status: 400, Code: "invalid_request", Message: "size_bytes: number must be at most 2.68435456e+08"}
	if err := refusedAddon(old, 300<<20); !errors.As(err, &e) || e.Code != "agent_outdated" {
		t.Errorf("an older agent and a large add-on: %v", err)
	}
	if err := refusedAddon(old, 1); !errors.As(err, &e) || e.Code != "invalid_request" {
		t.Errorf("a small add-on: %v", err)
	}
	if err := agentError(&agentapi.Error{Status: 404, Code: "not_found", Message: "The agent has no such function"}); !errors.As(err, &e) || e.Code != "agent_outdated" {
		t.Error(err)
	}
}

func TestExposure(t *testing.T) {
	f := setup(t)
	host, agent := f.host(t, "one", "10.0.0.1")
	id := f.deploy(t, "lobby", f.paper, host, direct(25565))
	path := "/instances/" + id + "/exposure"
	f.Fails(t, "invalid_request", "PUT", path, obj{"exposure": "direct", "confirm_restarts": true})
	agent.Control(t, "fail-next", obj{"action": "configure_instance", "code": "config_rolled_back"})
	job := f.Must(t, "PUT", path, obj{"exposure": "proxy_only", "confirm_restarts": true})
	// The old port may be needed again, so nobody else gets it meanwhile.
	f.Fails(t, "port_unavailable", "POST", "/instances", f.body("other", f.paper, host, direct(25565)))
	equal(t, "job", f.job(t, job), "failed config_rolled_back")
	equal(t, "restored", fmt.Sprint(f.get(t, id)["exposure"], f.get(t, id)["host_port"]), "direct25565")
	f.waitState(t, id, "running")
	f.do(t, "succeeded", "PUT", path, obj{"exposure": "proxy_only", "confirm_restarts": true})
	equal(t, "changed", fmt.Sprint(f.get(t, id)["exposure"], f.get(t, id)["host_port"]), "proxy_only<nil>")
}

func TestVolumes(t *testing.T) {
	f := setup(t)
	host, agent := f.host(t, "one", "10.0.0.1")
	id := f.deploy(t, "old", f.paper, host, nil)
	f.Fails(t, "confirmation_mismatch", "DELETE", "/instances/"+id+"?confirm_name=x", nil)
	out := f.Must(t, "DELETE", "/instances/"+id+"?confirm_name=old", nil)
	equal(t, "remove", f.job(t, out["job"]), "succeeded")
	equal(t, "instance", f.get(t, id)["state"], any("removed"))
	equal(t, "instances", len(f.list(t, "/instances")), 0)
	vol := f.list(t, "/volumes?state=retained")[0]
	path := "/volumes/" + vol["id"].(string)
	equal(t, "volume", fmt.Sprint(vol["label"], vol["minecraft_version"], vol["size_mb"]), "old26.3850")

	// Use it again.
	reuse := func(template string) obj { return f.body("new", template, host, obj{"volume_id": vol["id"]}) }
	f.Fails(t, "unsupported_software", "POST", "/instances", reuse(f.fabric))
	f.exec(t, `UPDATE volumes SET minecraft_version = '26.4'`)
	f.Fails(t, "world_downgrade", "POST", "/instances", reuse(f.paper))
	f.exec(t, `UPDATE volumes SET minecraft_version = '1.21.11'`)
	f.Fails(t, "world_upgrade_not_confirmed", "POST", "/instances", reuse(f.paper))
	body := reuse(f.paper)
	body["accept_world_upgrade"] = true
	agent.Control(t, "fail-next", obj{"action": "deploy", "code": "health_check_failed"})
	equal(t, "deploy", f.job(t, f.Must(t, "POST", "/instances", body)["job"]), "failed health_check_failed")
	vol = f.list(t, "/volumes")[0]
	equal(t, "after a failure", fmt.Sprint(vol["state"], vol["minecraft_version"]), "retained26.3")
	id = f.deploy(t, "new", f.paper, host, obj{"volume_id": vol["id"]})
	equal(t, "source", f.get(t, id)["source"], any("existing_volume"))
	f.Fails(t, "wrong_state", "DELETE", path+"?confirm_name=old", nil)
	equal(t, "remove", f.job(t, f.Must(t, "DELETE", "/instances/"+id+"?confirm_name=new", nil)["job"]), "succeeded")

	// Delete, undo, and delete again.
	f.Fails(t, "confirmation_mismatch", "DELETE", path+"?confirm_name=new", nil)
	f.Fails(t, "wrong_state", "DELETE", path+"?confirm_name=old&immediately=true", nil)
	marked := f.Must(t, "DELETE", path+"?confirm_name=old", nil)
	after, _ := time.Parse(time.RFC3339, marked["delete_after"].(string))
	if d := time.Until(after); marked["state"] != "pending_deletion" || d < 167*time.Hour || d > 169*time.Hour {
		t.Error(marked)
	}
	equal(t, "restored", f.Must(t, "POST", path+"/restore", nil)["state"], any("retained"))
	f.Must(t, "DELETE", path+"?confirm_name=old", nil)
	ctx := context.Background()
	if err := f.deleteDueVolumes(ctx); err != nil || f.sql(t, `SELECT count(*)::text FROM jobs WHERE type = 'delete_volume'`) != "0" {
		t.Fatal("deleted too early", err)
	}
	f.exec(t, `UPDATE volumes SET delete_after = now()`)
	agent.Control(t, "fail-next", obj{"action": "delete_volume", "code": "engine_error"})
	for range 2 { // the second time does nothing, because it has just failed
		if err := f.deleteDueVolumes(ctx); err != nil {
			t.Fatal(err)
		}
		hoststest.Eventually(t, "the deletion to fail", func() bool {
			return f.sql(t, `SELECT string_agg(state, ' ') FROM jobs WHERE type = 'delete_volume'`) == "failed"
		})
	}
	f.Must(t, "POST", path+"/restore", nil) // still possible
	f.Must(t, "DELETE", path+"?confirm_name=old", nil)
	f.Must(t, "DELETE", path+"?confirm_name=old&immediately=true", nil)
	hoststest.Eventually(t, "the deletion", func() bool { return len(f.list(t, "/volumes")) == 0 })
	f.Fails(t, "wrong_state", "POST", path+"/restore", nil)
}

func TestHostRemovedGivesUpVolumes(t *testing.T) {
	f := setup(t)
	host, _ := f.host(t, "one", "10.0.0.1")
	id := f.deploy(t, "old", f.paper, host, nil)
	f.job(t, f.Must(t, "DELETE", "/instances/"+id+"?confirm_name=old", nil)["job"])
	f.Fails(t, "host_not_empty", "DELETE", "/hosts/"+host+"?confirm_name=one", nil)
	f.Must(t, "DELETE", "/hosts/"+host+"?abandon_volumes=true&confirm_name=one", nil)
	equal(t, "volumes", len(f.list(t, "/volumes")), 0)
}

// sent is what the agent gets for an instance, or for the list of a proxy.
func (f *fixture) sent(t *testing.T, id string) string {
	t.Helper()
	x, err := f.spec(context.Background(), f.Pool, id, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := x.Network.Bind
	if x.Network.HostPort != nil {
		s += fmt.Sprint(" ", *x.Network.HostPort)
	}
	if x.Network.ProxyNetwork != nil {
		s += " network"
	}
	if x.ForwardingSecret != nil {
		s += " secret"
	}
	return s
}

func (f *fixture) servers(t *testing.T, proxy string) string {
	t.Helper()
	x, err := f.proxyRequest(context.Background(), f.Pool, proxy, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, b := range x.(obj)["backends"].([]obj) {
		order := "-"
		if o := b["default_order"].(*int); o != nil {
			order = fmt.Sprint(*o)
		}
		out = append(out, fmt.Sprintf("%s=%s:%v/%s", b["alias"], b["address"], b["port"], order))
	}
	return strings.Join(out, " ")
}

func (f *fixture) config(t *testing.T, proxy string) (revision int, applied bool) {
	t.Helper()
	c := f.Must(t, "GET", "/instances/"+proxy+"/proxy", nil)
	return int(c["revision"].(float64)), c["revision"] == c["applied_revision"]
}

func (f *fixture) assignment(t *testing.T, proxy string, backends []obj, landing []string, more obj) obj {
	t.Helper()
	revision, _ := f.config(t, proxy)
	b := obj{"based_on": revision, "backends": backends, "landing": landing, "forced_hosts": []obj{}, "removed": []obj{}, "confirm_moves": false, "confirm_restarts": true}
	for k, v := range more {
		b[k] = v
	}
	return b
}

func codes(preview obj) (out []string) {
	for _, p := range preview["problems"].([]any) {
		out = append(out, p.(obj)["code"].(string))
	}
	return out
}

func TestProxy(t *testing.T) {
	f := setup(t)
	one, a1 := f.host(t, "one", "10.0.0.1")
	two, _ := f.host(t, "two", "10.0.0.2")
	main := f.deploy(t, "main", f.velocity, one, direct(25565))
	other := f.deploy(t, "other", f.velocity, two, direct(25565))
	join := func(proxy, alias string) obj {
		return obj{"proxy": obj{"proxy_id": proxy, "alias": alias, "landing": true, "confirm_restarts": true}}
	}

	// Deploy straight behind a proxy, on its host and on another one.
	lobby := f.deploy(t, "lobby", f.paper, one, join(main, "lobby"))
	sky := f.deploy(t, "sky", f.fabric, two, join(main, "sky"))
	f.Fails(t, "name_taken", "POST", "/instances", f.body("x1", f.paper, one, join(main, "Lobby")))
	f.Fails(t, "name_taken", "POST", "/instances", f.body("x1", f.paper, one, join(main, "Try"))) // Velocity needs the name itself
	equal(t, "lobby", f.sent(t, lobby), "none network secret")
	equal(t, "sky", f.sent(t, sky), "private 25600 secret")
	equal(t, "list", f.servers(t, main), "lobby=cm-"+lobby+":25565/1 sky=10.0.0.2:25600/2")
	if n, applied := f.config(t, main); n != 3 || !applied {
		t.Error(n, applied)
	}
	equal(t, "proxy_id", f.get(t, sky)["proxy_id"], any(main))
	f.Fails(t, "already_behind_proxy", "PUT", "/instances/"+lobby+"/exposure", obj{"exposure": "direct", "host_port": 25570, "confirm_restarts": true})

	// Every problem is listed.
	path := "/instances/" + main + "/proxy"
	bad := f.assignment(t, main, []obj{{"alias": "a", "server_id": other}, {"alias": "A", "server_id": lobby}, {"alias": "b", "backend_id": lobby}, {"alias": "c"}},
		[]string{"nobody"}, obj{"forced_hosts": []obj{{"domain": "x.example", "aliases": []string{"gone"}}}})
	equal(t, "problems", codes(f.Must(t, "POST", path+"/preview", bad)),
		[]string{"not_a_server", "name_taken", "unknown_entry", "unknown_entry", "unknown_name", "unknown_name", "exposure_missing", "exposure_missing"})
	f.Fails(t, "conflict", "PUT", path, bad)

	equal(t, "a reserved name", codes(f.Must(t, "POST", path+"/preview", f.assignment(t, main, []obj{{"alias": "try", "server_id": lobby}, {"alias": "sky", "server_id": sky}}, []string{"sky"}, nil))), []string{"name_taken"})

	// Assign, rename, reorder and remove in one change.
	free := f.deploy(t, "free", f.fabric, one, direct(25580))
	change := f.assignment(t, main, []obj{{"alias": "Sky Block", "server_id": sky}, {"alias": "free", "server_id": free}}, []string{"free", "sky block"},
		obj{"removed": []obj{{"server_id": lobby, "exposure": "direct", "host_port": 25590}}, "forced_hosts": []obj{{"domain": "sky.example", "aliases": []string{"SKY BLOCK"}}}, "confirm_restarts": false})
	p := f.Must(t, "POST", path+"/preview", change)
	order := []string{}
	for _, r := range p["restarts"].([]any) {
		order = append(order, fmt.Sprint(r.(obj)["name"], r.(obj)["players_online"]))
	}
	equal(t, "restarts", order, []string{"free2", "main2", "lobby2"})
	f.mods.none = true
	equal(t, "without a mod", codes(f.Must(t, "POST", path+"/preview", change)), []string{"no_forwarding_mod"})
	f.mods.none = false
	f.Fails(t, "confirmation_mismatch", "PUT", path, change)
	change["confirm_restarts"] = true
	b := f.Must(t, "PUT", path, change)
	f.Fails(t, "instance_busy", "POST", "/instances/"+lobby+"/stop", obj{}) // its job still waits
	state, done := f.batch(t, b)
	equal(t, "batch", state, "succeeded")
	equal(t, "jobs", done, []string{"sync_plugins free succeeded", "configure_instance free succeeded", "configure_proxy main succeeded", "configure_instance lobby succeeded"})
	equal(t, "list", f.servers(t, main), "free=cm-"+free+":25565/1 Sky Block=10.0.0.2:25600/2")
	equal(t, "free", f.sent(t, free), "none network secret")
	equal(t, "lobby", f.sent(t, lobby), "public 25590")
	equal(t, "locked mods", f.mods.locked, map[string]bool{free: true})
	f.Fails(t, "stale_revision", "PUT", path, change)

	// Move a server to a proxy on its own host.
	f.waitState(t, sky, "running")
	move := f.assignment(t, other, []obj{{"alias": "sky", "server_id": sky}}, []string{}, nil)
	equal(t, "move", codes(f.Must(t, "POST", "/instances/"+other+"/proxy/preview", move)), []string{"move_not_confirmed"})
	move["confirm_moves"] = true
	state, done = f.batch(t, f.Must(t, "PUT", "/instances/"+other+"/proxy", move))
	equal(t, "batch", state, "succeeded")
	equal(t, "jobs", done, []string{"configure_proxy main succeeded", "configure_instance sky succeeded", "configure_proxy other succeeded"})
	equal(t, "old list", f.servers(t, main), "free=cm-"+free+":25565/1")
	equal(t, "new list", f.servers(t, other), "sky=cm-"+sky+":25565/-")
	equal(t, "new servers with a mod", f.mods.added, []bool{true, false})

	// A server that leaves turns its mod off, and on again if that fails.
	for _, id := range []string{main, free} {
		f.waitState(t, id, "running")
	}
	leave := func() obj {
		return f.assignment(t, main, []obj{}, []string{}, obj{"removed": []obj{{"server_id": free, "exposure": "direct", "host_port": 25580}}})
	}
	a1.Control(t, "fail-next", obj{"action": "configure_instance", "code": "engine_error"})
	state, done = f.batch(t, f.Must(t, "PUT", path, leave()))
	equal(t, "batch", state, "failed succeeded")
	equal(t, "jobs", done, []string{"configure_proxy main succeeded", "sync_plugins free succeeded", "configure_instance free failed",
		"sync_plugins free succeeded", "configure_instance free succeeded", "configure_proxy main succeeded"})
	equal(t, "locked mods", f.mods.locked, map[string]bool{free: true})
	for _, id := range []string{main, free} {
		f.waitState(t, id, "running")
	}
	state, _ = f.batch(t, f.Must(t, "PUT", path, leave()))
	equal(t, "batch", state, "succeeded")
	equal(t, "locked mods", len(f.mods.locked), 0)
	equal(t, "domains", len(f.Must(t, "GET", path, nil)["forced_hosts"].([]any)), 0)

	// Remove a server, and then its proxy.
	f.Fails(t, "in_use", "DELETE", "/instances/"+other+"?confirm_name=other", nil)
	f.Fails(t, "confirmation_mismatch", "DELETE", "/instances/"+sky+"?confirm_name=sky", nil)
	f.waitState(t, sky, "running")
	state, done = f.batch(t, f.Must(t, "DELETE", "/instances/"+sky+"?confirm_name=sky&confirm_restarts=true", nil)["batch"])
	equal(t, "batch", state, "succeeded")
	equal(t, "jobs", done, []string{"configure_proxy other succeeded", "remove sky succeeded"})
	if _, applied := f.config(t, other); !applied || f.servers(t, other) != "" {
		t.Error("the proxy still lists the server")
	}
	equal(t, "remove", f.job(t, f.Must(t, "DELETE", "/instances/"+other+"?confirm_name=other", nil)["job"]), "succeeded")
	f.Fails(t, "not_found", "GET", "/instances/"+other+"/proxy", nil)
}

func TestFailedAssignmentGoesBack(t *testing.T) {
	f := setup(t)
	one, a1 := f.host(t, "one", "10.0.0.1")
	two, a2 := f.host(t, "two", "10.0.0.2")
	main := f.deploy(t, "main", f.velocity, one, direct(25565))
	other := f.deploy(t, "other", f.velocity, two, direct(25565))
	proxied := func(proxy, alias string) obj {
		return obj{"proxy": obj{"proxy_id": proxy, "alias": alias, "landing": true, "confirm_restarts": true}}
	}
	lobby := f.deploy(t, "lobby", f.paper, one, proxied(main, "lobby"))
	sky := f.deploy(t, "sky", f.paper, two, proxied(other, "sky"))
	free := f.deploy(t, "free", f.fabric, one, direct(25580))
	setup := func() string {
		s := []string{f.servers(t, main), f.servers(t, other)}
		for _, id := range []string{lobby, sky, free} {
			s = append(s, f.sent(t, id), fmt.Sprint(f.get(t, id)["exposure"], f.get(t, id)["host_port"], f.get(t, id)["proxy_id"]))
		}
		return strings.Join(s, "\n")
	}
	before := setup()
	path := "/instances/" + main + "/proxy"
	change := func() obj {
		for _, id := range []string{main, other, lobby, sky, free} {
			f.waitState(t, id, "running")
		}
		return f.assignment(t, main, []obj{{"alias": "sky", "server_id": sky}, {"alias": "free", "server_id": free}}, []string{"sky"},
			obj{"removed": []obj{{"server_id": lobby, "exposure": "direct", "host_port": 25590}}, "confirm_moves": true})
	}
	check := func() {
		t.Helper()
		equal(t, "setup", setup(), before)
		for _, p := range []string{main, other} {
			if n, applied := f.config(t, p); !applied {
				t.Error("a change still waits on a proxy", n)
			}
		}
		equal(t, "locked mods", len(f.mods.locked), 0)
	}

	// The proxy itself refuses the new list, and has put the old one back.
	a1.Control(t, "fail-next", obj{"action": "configure_proxy", "code": "config_rolled_back"})
	state, done := f.batch(t, f.Must(t, "PUT", path, change()))
	equal(t, "batch", state, "failed succeeded")
	equal(t, "jobs", done, []string{"configure_proxy other succeeded", "configure_instance sky succeeded", "sync_plugins free succeeded", "configure_instance free succeeded",
		"configure_proxy main failed", "configure_instance lobby skipped",
		"sync_plugins free succeeded", "configure_instance free succeeded", "configure_instance sky succeeded", "configure_proxy other succeeded"})
	check()

	// The last step fails without saying how far it came.
	b := change()
	a1.Control(t, "fail-next", obj{"action": "configure_instance", "code": "config_rolled_back"}) // free, the first on this host
	state, done = f.batch(t, f.Must(t, "PUT", path, b))
	equal(t, "batch", state, "failed succeeded")
	equal(t, "undone", done[len(done)-3:], []string{"configure_instance sky succeeded", "configure_proxy other succeeded", "sync_plugins free succeeded"})
	check()

	// A host is lost halfway. The rest goes back at once, and its part when it
	// returns.
	b = change()
	a1.Control(t, "fail-next", obj{"action": "configure_proxy", "code": "engine_error"})
	out := f.Must(t, "PUT", path, b)
	hoststest.Eventually(t, "the server on the other host", func() bool {
		return f.sql(t, `SELECT state FROM jobs WHERE batch_id = $1 AND instance_id = $2 ORDER BY batch_position LIMIT 1`, out["id"], sky) == "succeeded"
	})
	a2.Control(t, "offline", obj{"seconds": 4})
	state, done = f.batch(t, out)
	equal(t, "batch", state, "failed succeeded")
	equal(t, "undone", slices.Contains(done, "configure_proxy main succeeded"), true)
	f.waitHost(t, two, "online")
	check()
}

func TestImportedProxy(t *testing.T) {
	f := setup(t)
	one, agent := f.host(t, "one", "10.0.0.1")
	ctx := context.Background()
	c, err := f.inventory.Client(ctx, one)
	if err != nil {
		t.Fatal(err)
	}
	upload := func(content, item string) string {
		id := f.sql(t, `SELECT gen_random_uuid()::text`)
		if err := c.Call(ctx, "PUT", "/uploads/"+id, obj{"content": content, "folder_item": item}, nil); err != nil {
			t.Fatal(err)
		}
		hoststest.Eventually(t, "the inspection", func() bool {
			var u obj
			return c.Call(ctx, "GET", "/uploads/"+id, nil, &u) == nil && u["state"] == "ready"
		})
		return id
	}
	create := func(in ImportedInstance) (Accepted, error) {
		q := &httpapi.Request{Request: httptest.NewRequest("POST", "/", nil), Op: "deployImport", User: &f.user}
		var out Accepted
		err := pgx.BeginFunc(ctx, f.Pool, func(tx pgx.Tx) (err error) { out, err = f.CreateImported(q, tx, in); return err })
		if err == nil {
			f.AfterCommit(out)
		}
		return out, err
	}
	in := ImportedInstance{HostID: one, UploadID: upload("proxy", "old-proxy"), Secret: new("short-secret-16c"), ProxyFile: &ProxyFile{Landing: []string{"Old Lobby", "skyblock"}}}
	in.Name, in.TemplateID, in.Exposure, in.HostPort = "main", f.velocity, "direct", new(25565)
	in.ProxyFile.ForcedHosts = []forcedHost{{"sky.example.com", []string{"skyblock"}}}
	for alias, address := range map[string]string{"Old Lobby": "localhost", "skyblock": "10.0.0.1", "far": "198.51.100.7"} {
		in.ProxyFile.Backends = append(in.ProxyFile.Backends, struct {
			Alias   string `json:"alias"`
			Address string `json:"address"`
			Port    int    `json:"port"`
		}{alias, address, 25570})
	}
	out, err := create(in)
	if err != nil {
		t.Fatal(err)
	}
	main := out.InstanceID()
	state, done := f.batch(t, obj{"id": out.Batch.ID})
	equal(t, "import", fmt.Sprint(state, done), "succeeded[import main succeeded configure_proxy main succeeded]")
	equal(t, "hook", <-f.imports, in.UploadID+" true")
	secret, err := f.secret(ctx, f.Pool, main)
	equal(t, "secret", fmt.Sprint(secret, err), "short-secret-16c<nil>")
	path := "/instances/" + main + "/proxy"
	entries := func() (out []string, ids map[string]any) {
		ids = map[string]any{}
		for _, x := range f.Must(t, "GET", path, nil)["backends"].([]any) {
			b := x.(obj)
			out = append(out, fmt.Sprintf("%s %v %v", b["alias"], b["default_order"], b["state"]))
			ids[b["alias"].(string)] = b["id"]
		}
		return out, ids
	}
	list, ids := entries()
	equal(t, "entries", list, []string{"Old Lobby 1 host_needed", "skyblock 2 ready_to_import", "far <nil> host_needed"})
	hoststest.Eventually(t, "the status of outside servers", func() bool {
		return f.sql(t, `SELECT count(*)::text FROM proxy_backends WHERE online AND seen_version = 'Paper 1.21.4'`) == "3"
	})

	// The host of "localhost" is sent with the next restart.
	f.waitState(t, main, "running")
	f.Must(t, "PUT", path+"/address-host", obj{"address": "localhost", "host_id": one})
	if _, applied := f.config(t, main); applied {
		t.Error("applied without a restart")
	}
	equal(t, "list", f.servers(t, main), "Old Lobby=10.0.0.1:25570/1 skyblock=10.0.0.1:25570/2 far=198.51.100.7:25570/-")
	f.do(t, "succeeded", "POST", "/instances/"+main+"/restart", obj{})
	if _, applied := f.config(t, main); !applied {
		t.Error("not applied by the restart")
	}

	// A server takes the place of its entry, but only once it runs.
	server := ImportedInstance{HostID: one, UploadID: upload("server", "old-survival"), World: new("world")}
	server.Name, server.TemplateID, server.Exposure, server.EULAAccepted = "sky", f.paper, "proxy_only", true
	server.Replaces = &struct {
		ProxyID   string `json:"proxy_id"`
		BackendID string `json:"backend_id"`
	}{main, ids["skyblock"].(string)}
	f.waitState(t, main, "running")
	agent.Control(t, "fail-next", obj{"action": "import", "code": "start_failed"})
	out, err = create(server)
	if err != nil {
		t.Fatal(err)
	}
	state, _ = f.batch(t, obj{"id": out.Batch.ID})
	equal(t, "import", state, "failed")
	equal(t, "hook", <-f.imports, server.UploadID+" false")
	list, _ = entries()
	equal(t, "entry", list[1], "skyblock 2 ready_to_import")
	if out, err = create(server); err != nil {
		t.Fatal(err)
	}
	state, _ = f.batch(t, obj{"id": out.Batch.ID})
	equal(t, "import", state, "succeeded")
	list, _ = entries()
	equal(t, "entry", list[1], "skyblock 2 managed")
	sky := out.InstanceID()
	equal(t, "server", f.sent(t, sky), "none network secret")

	// If the proxy fails, the server is not removed and stays listed.
	before := f.servers(t, main)
	f.waitState(t, main, "running")
	agent.Control(t, "fail-next", obj{"action": "configure_proxy", "code": "config_rolled_back"})
	state, done = f.batch(t, f.Must(t, "DELETE", "/instances/"+sky+"?confirm_name=sky&confirm_restarts=true", nil)["batch"])
	equal(t, "remove", fmt.Sprint(state, done), "failed[configure_proxy main failed remove sky skipped]")
	equal(t, "list", f.servers(t, main), before)
	f.waitState(t, sky, "running")

	// An assignment can rename an outside entry, drop one, and put a server
	// that already runs in the place of one.
	f.waitState(t, main, "running")
	lobby := f.deploy(t, "lobby", f.paper, one, nil)
	_, ids = entries()
	state, done = f.batch(t, f.Must(t, "PUT", path, f.assignment(t, main, []obj{{"alias": "Old Lobby", "backend_id": ids["Old Lobby"], "server_id": lobby}, {"alias": "remote", "backend_id": ids["far"]}},
		[]string{"Old Lobby"}, obj{"removed": []obj{{"server_id": sky, "exposure": "proxy_only"}}})))
	equal(t, "assignment", fmt.Sprint(state, done), "succeeded[configure_instance lobby succeeded configure_proxy main succeeded configure_instance sky succeeded]")
	equal(t, "list", f.servers(t, main), "Old Lobby=cm-"+lobby+":25565/1 remote=198.51.100.7:25570/-")
	list, _ = entries()
	equal(t, "entries", list, []string{"Old Lobby 1 managed", "remote <nil> host_needed"})
}

func TestGroupsAndSchedules(t *testing.T) {
	f := setup(t)
	host, agent := f.host(t, "one", "10.0.0.1")
	a, b, c := f.deploy(t, "a1", f.paper, host, nil), f.deploy(t, "b1", f.paper, host, nil), f.deploy(t, "c1", f.paper, host, nil)
	running := func() {
		t.Helper()
		for _, id := range []string{a, b, c} {
			f.waitState(t, id, "running")
		}
	}
	group := f.Must(t, "POST", "/groups", obj{"name": "All", "instance_ids": []string{c, a, b}})
	path := "/groups/" + group["id"].(string)
	f.Fails(t, "name_taken", "POST", "/groups", obj{"name": "all", "instance_ids": []string{}})
	group = f.Must(t, "PUT", path, obj{"name": "All", "instance_ids": []string{b, a, c}})
	equal(t, "members", group["instance_ids"], any([]any{b, a, c}))

	// A waiting change is applied by a group restart too.
	f.Must(t, "PUT", "/instances/"+b+"/settings", obj{"based_on": 1, "config": obj{"memory_mb": 1024, "cpu_limit": 2, "stop_timeout_seconds": 60, "settings": obj{}}})
	batch := f.Must(t, "POST", path+"/restart", obj{})
	f.Fails(t, "instance_busy", "POST", path+"/restart", obj{})
	state, done := f.batch(t, batch)
	equal(t, "group", fmt.Sprint(state, done), "succeeded[restart b1 succeeded restart a1 succeeded restart c1 succeeded]")
	equal(t, "settings", f.get(t, b)["cpu_limit"], any(2.0))
	running()
	agent.Control(t, "fail-next", obj{"action": "restart", "code": "stop_timeout"})
	state, done = f.batch(t, f.Must(t, "POST", path+"/restart", obj{}))
	equal(t, "group", fmt.Sprint(state, done), "failed[restart b1 failed restart a1 skipped restart c1 skipped]")
	running()

	// A server that somebody stopped stays stopped.
	f.do(t, "succeeded", "POST", "/instances/"+a+"/stop", obj{})
	f.waitState(t, a, "stopped")
	_, done = f.batch(t, f.Must(t, "POST", path+"/restart", obj{}))
	equal(t, "group", done, []string{"restart b1 succeeded", "restart c1 succeeded"})
	f.do(t, "succeeded", "POST", "/instances/"+a+"/start", nil)
	running()

	// So does one that is stopped while it waits for its turn.
	batch = f.Must(t, "POST", path+"/restart", obj{})
	f.Must(t, "POST", "/instances/"+a+"/stop", obj{"warning_seconds": 0})
	state, done = f.batch(t, batch)
	equal(t, "group", fmt.Sprint(state, done), "succeeded[restart b1 succeeded restart a1 skipped restart c1 succeeded]")
	f.waitState(t, a, "stopped")
	equal(t, "wanted state", f.sql(t, `SELECT desired_state FROM instances WHERE id = $1`, a), "stopped")

	body := func(name, kind string, id any) obj {
		return obj{"name": name, "target": obj{"type": kind, "id": id}, "cron": "0 4 * * *", "timezone": "America/Chicago"}
	}
	wrong := body("x", "instance", a)
	wrong["timezone"] = "Mars/Base"
	f.Fails(t, "invalid_request", "POST", "/schedules", wrong)
	wrong = body("x", "instance", a)
	wrong["cron"] = "0 4 30 2 *"
	f.Fails(t, "invalid_request", "POST", "/schedules", wrong)
	one := f.Must(t, "POST", "/schedules", body("One", "instance", b))
	all := f.Must(t, "POST", "/schedules", body("Night", "group", group["id"]))
	stopped := f.Must(t, "POST", "/schedules", body("Stopped", "instance", a))
	next, _ := time.Parse(time.RFC3339, one["next_run_at"].(string))
	chicago, _ := time.LoadLocation("America/Chicago")
	equal(t, "next run", next.In(chicago).Format("15:04"), "04:00")

	f.waitState(t, b, "running")
	f.waitState(t, c, "running")
	run := func(at time.Time) {
		t.Helper()
		if err := f.runSchedules(context.Background(), at); err != nil {
			t.Fatal(err)
		}
	}
	runs := func(s obj) string {
		out := ""
		for _, r := range f.list(t, "/schedules/"+s["id"].(string)+"/runs") {
			out += fmt.Sprintf("%v %v,", r["outcome"], r["reason"])
		}
		return out
	}
	run(time.Now())
	equal(t, "too early", runs(one), "")
	run(next.Add(time.Second))
	run(next.Add(2 * time.Second)) // each time counts once
	equal(t, "one", runs(one), "started <nil>,")
	equal(t, "stopped", runs(stopped), "skipped wrong_state,")
	id := f.list(t, "/schedules/"+all["id"].(string)+"/runs")[0]["batch_id"]
	f.batch(t, obj{"id": id})
	equal(t, "requester", f.Must(t, "GET", "/batches/"+id.(string), nil)["requested_by"], any("Night"))
	equal(t, "audit", f.sql(t, `SELECT actor_type || ' ' || actor_name || ' ' || outcome || ' ' || (details ->> 'last_changed_by') FROM audit_events WHERE action = 'restartGroup' AND actor_type = 'schedule'`), "schedule Night accepted root")
	run(next.Add(24*time.Hour + 11*time.Minute))
	equal(t, "too late", runs(one), "skipped missed,started <nil>,")

	// Removing a server cleans up behind it.
	hoststest.Eventually(t, "the server to be free", func() bool { return f.get(t, b)["active_job_id"] == nil })
	equal(t, "remove", f.job(t, f.Must(t, "DELETE", "/instances/"+b+"?confirm_name=b1", nil)["job"]), "succeeded")
	equal(t, "members", f.list(t, "/groups")[0]["instance_ids"], any([]any{a, c}))
	equal(t, "schedules", len(f.list(t, "/schedules")), 2)
	f.Must(t, "DELETE", path, nil)
	equal(t, "schedules", len(f.list(t, "/schedules")), 1)
}

// Servers can run only at certain times.
func TestScheduledStartsAndStops(t *testing.T) {
	f := setup(t)
	host, agent := f.host(t, "one", "10.0.0.1")
	a, b := f.deploy(t, "a1", f.paper, host, nil), f.deploy(t, "b1", f.paper, host, nil)
	both := func(state string) {
		t.Helper()
		f.waitState(t, a, state)
		f.waitState(t, b, state)
	}
	both("running")
	group := f.Must(t, "POST", "/groups", obj{"name": "All", "instance_ids": []string{b, a}})
	day := time.Now()
	run := func(action, kind string, id any) obj {
		t.Helper()
		f.Must(t, "POST", "/schedules", obj{"name": action, "action": action, "target": obj{"type": kind, "id": id}, "cron": "0 4 * * *", "timezone": "UTC", "warning_seconds": 0})
		s := f.list(t, "/schedules")[0]
		day, _ = time.Parse(time.RFC3339, s["next_run_at"].(string))
		if err := f.runSchedules(context.Background(), day.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		r := f.list(t, "/schedules/"+s["id"].(string)+"/runs")[0]
		f.Must(t, "DELETE", "/schedules/"+s["id"].(string), nil)
		return r
	}

	// One that fails does not keep the other from it.
	equal(t, "nothing to start", run("start", "group", group["id"])["reason"], any("wrong_state"))
	agent.Control(t, "fail-next", obj{"action": "stop", "code": "stop_timeout"})
	state, done := f.batch(t, obj{"id": run("stop", "group", group["id"])["batch_id"]})
	equal(t, "stop", fmt.Sprint(state, done), "failed[stop b1 failed stop a1 succeeded]")
	f.waitState(t, a, "stopped")
	if r := run("stop", "instance", b); r["job_id"] != nil {
		equal(t, "stop one", f.job(t, obj{"id": r["job_id"]}), "succeeded")
	}
	both("stopped")
	equal(t, "already stopped", run("stop", "instance", b)["reason"], any("wrong_state"))

	agent.Control(t, "fail-next", obj{"action": "start", "code": "start_failed"})
	state, done = f.batch(t, obj{"id": run("start", "group", group["id"])["batch_id"]})
	equal(t, "start", fmt.Sprint(state, done), "failed[start b1 failed start a1 succeeded]")
	f.waitState(t, a, "running")
	equal(t, "start one", f.job(t, obj{"id": run("start", "instance", b)["job_id"]}), "succeeded")
	both("running")
	equal(t, "audit", f.sql(t, `SELECT string_agg(DISTINCT action, ' ' ORDER BY action) FROM audit_events WHERE actor_type = 'schedule' AND outcome = 'accepted'`), "startGroup startInstance stopGroup stopInstance")

	// Started by hand while it waits for its turn.
	f.do(t, "succeeded", "POST", "/instances/"+a+"/stop", obj{"warning_seconds": 0})
	f.do(t, "succeeded", "POST", "/instances/"+b+"/stop", obj{"warning_seconds": 0})
	both("stopped")
	batch := run("start", "group", group["id"])["batch_id"]
	f.Must(t, "POST", "/instances/"+a+"/start", nil)
	_, done = f.batch(t, obj{"id": batch})
	equal(t, "start", done, []string{"start b1 succeeded", "start a1 skipped"})
}

// as returns a client for a new user with this role.
func (f *fixture) as(t *testing.T, role string) *apitest.Client {
	t.Helper()
	var id string
	if err := f.Pool.QueryRow(t.Context(), `INSERT INTO users (username, password_hash, role) VALUES ($1, 'x', $1) RETURNING id`, role).Scan(&id); err != nil {
		t.Fatal(err)
	}
	srv, err := httpapi.New(httpapi.Config{Auth: apitest.Auth{User: httpapi.User{ID: id, Name: role, Role: role}}})
	if err != nil {
		t.Fatal(err)
	}
	srv.Handle(f.Service.Handlers())
	h, err := srv.Build()
	if err != nil {
		t.Fatal(err)
	}
	return apitest.Serve(t, h).Client()
}

func TestScheduledCommands(t *testing.T) {
	f := setup(t)
	host, _ := f.host(t, "one", "10.0.0.1")
	a, b := f.deploy(t, "a1", f.paper, host, nil), f.deploy(t, "b1", f.paper, host, nil)
	proxy := f.deploy(t, "hub", f.velocity, host, obj{"exposure": "direct", "host_port": 25565})
	for _, id := range []string{a, b, proxy} {
		f.waitState(t, id, "running")
	}
	group := f.Must(t, "POST", "/groups", obj{"name": "All", "instance_ids": []string{b, a, proxy}})
	body := func(kind string, id, command any) obj {
		return obj{"name": "Count", "action": "command", "command": command, "target": obj{"type": kind, "id": id}, "cron": "0 4 * * *", "timezone": "UTC"}
	}
	f.Fails(t, "invalid_request", "POST", "/schedules", body("instance", a, nil))
	f.Fails(t, "invalid_request", "POST", "/schedules", body("instance", a, "/stop"))
	f.Fails(t, "invalid_request", "POST", "/schedules", body("instance", a, "say a\nop b"))
	f.Fails(t, "invalid_request", "POST", "/schedules", body("instance", proxy, "list"))
	operator := f.as(t, "operator")
	operator.Fails(t, "forbidden", "POST", "/schedules", body("instance", a, "list"))

	s := f.Must(t, "POST", "/schedules", body("group", group["id"], " /list"))
	path := "/schedules/" + s["id"].(string)
	equal(t, "command", s["command"], any("list"))
	operator.Fails(t, "forbidden", "PUT", path, body("group", group["id"], "list"))
	run := func() obj {
		t.Helper()
		due, _ := time.Parse(time.RFC3339, f.list(t, "/schedules")[0]["next_run_at"].(string))
		if err := f.runSchedules(context.Background(), due.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		return f.list(t, path+"/runs")[0]
	}
	const answer = "There are 1 of a max of 20 players online: Alex"
	r := run()
	equal(t, "group", fmt.Sprint(r["outcome"], " ", r["message"]), "started b1: "+answer+"\na1: "+answer)
	equal(t, "a viewer sees", f.as(t, "viewer").Must(t, "GET", path+"/runs", nil)["items"].([]any)[0].(obj)["message"], nil)

	one := body("instance", a, "list")
	one["cron"] = "1 4 1 * *" // after the run above, whatever the time is now
	f.Must(t, "PUT", path, one)
	equal(t, "one", run()["message"], any(answer))

	f.do(t, "succeeded", "POST", "/instances/"+a+"/stop", obj{"warning_seconds": 0})
	f.waitState(t, a, "stopped")
	r = run()
	equal(t, "stopped", fmt.Sprint(r["outcome"], r["reason"]), "skippedwrong_state")

	// One server of the group does not answer.
	x := schedule{ID: s["id"].(string), Name: "Count", Command: new("list"), Target: target{Type: "group"}}
	due, _ := time.Parse(time.RFC3339, r["due_at"].(string))
	x.NextRunAt = &due
	if err := f.sendScheduled(context.Background(), sending{schedule: x, servers: []receiver{{b, "b1"}, {a, "a1"}}, event: audit.Event{ActorType: "schedule", ActorName: "Count", Action: "sendCommand"}}); err != nil {
		t.Fatal(err)
	}
	r = f.list(t, path+"/runs")[0]
	equal(t, "failed", fmt.Sprint(r["outcome"], " ", r["reason"], " ", r["message"]), "failed wrong_state a1: The server takes commands only while it is running\nb1: "+answer)
	equal(t, "audit", f.sql(t, `SELECT string_agg(outcome || ' ' || coalesce(details ->> 'command', ''), ', ' ORDER BY id) FROM audit_events WHERE action = 'sendCommand'`), "accepted list, accepted list, failed list, failed ")
}

func TestCatalog(t *testing.T) {
	f := setup(t)
	images := f.list(t, "/images")
	equal(t, "first images", len(images), 3)
	f.Fails(t, "invalid_request", "POST", "/images", obj{"reference": "itzg/minecraft-server", "kind": "server"})
	img := f.Must(t, "POST", "/images", obj{"reference": "ghcr.io/me/server:1", "kind": "server"})
	f.Fails(t, "name_taken", "POST", "/images", obj{"reference": "ghcr.io/me/server:1", "kind": "server"})
	body := func(software string, version any) obj {
		return obj{"name": "Mine", "kind": "server", "software": software, "minecraft_version": version, "image_id": img["id"], "memory_mb": 1024}
	}
	f.Fails(t, "unsupported_software", "POST", "/templates", body("forge", "1.13.2"))
	f.Fails(t, "invalid_request", "POST", "/templates", body("paper", nil))
	f.Fails(t, "invalid_request", "POST", "/templates", body("velocity", nil))
	f.Fails(t, "invalid_request", "POST", "/templates", body("paper", "latest"))
	tpl := f.Must(t, "POST", "/templates", body("forge", "1.20.1"))
	equal(t, "mod", tpl["forwarding_mod"], any("proxy-compatible-forge"))
	f.Fails(t, "unsupported_software", "POST", "/templates", body("neoforge", "1.19.2"))
	path := "/templates/" + tpl["id"].(string)
	f.Fails(t, "invalid_request", "PUT", path, body("paper", "1.20.1"))
	equal(t, "version", f.Must(t, "PUT", path, body("forge", "1.20.4"))["minecraft_version"], any("1.20.4"))
	f.Fails(t, "in_use", "DELETE", "/images/"+img["id"].(string), nil)
	f.Must(t, "DELETE", path, nil)
	f.Fails(t, "not_found", "DELETE", path, nil)
	if err := f.addFirstTemplates(context.Background()); err != nil || len(f.list(t, "/images")) != 4 {
		t.Error("the first templates came twice", err)
	}
}

func TestSettingsRules(t *testing.T) {
	for name, ok := range map[string]bool{"spawn-protection": true, "rcon.port": false, "query.port": false, "level-seed": false, "motd": false, "a=b": false, "": false} {
		if err := checkSettings("server", "paper", Settings{Properties: map[string]string{name: "1"}}, nil); (err == nil) != ok {
			t.Errorf("%q: %v", name, err)
		}
	}
	if checkSettings("proxy", "velocity", Settings{MOTD: new("hi"), MaxPlayers: new(5)}, nil) != nil || checkSettings("proxy", "velocity", Settings{PVP: new(true)}, nil) == nil {
		t.Error("wrong settings for a proxy")
	}
	for text, ok := range map[string]bool{"Paper 1.21.4": true, "1.21.4": true, "Paper 1.12.2": false, "Spigot 1.20": false, "ViaVersion 1.8-1.21.4": true, "?": true, "BungeeCord 1.8.x-1.21.x": false} {
		if canForward(text) != ok {
			t.Errorf("%s: not %v", text, ok)
		}
	}
	if CompareVersions("26.3", "1.21.11") <= 0 || CompareVersions("1.20", "1.20.0") != 0 {
		t.Error("wrong order of versions")
	}
}
