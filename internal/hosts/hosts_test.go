package hosts

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/hosts/hoststest"
	"craftmatrix/internal/platform/apitest"
	"craftmatrix/internal/platform/db/dbtest"
	"craftmatrix/internal/platform/events"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/platform/secrets"
	"craftmatrix/pkg/enroll"

	"github.com/jackc/pgx/v5"
)

type fixture struct {
	*Service
	*apitest.Client
}

// setup starts the module with short intervals. change may adjust it before.
func setup(t *testing.T, change func(*Config)) *fixture {
	t.Parallel()
	pool := dbtest.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	box, _ := secrets.NewBox(make([]byte, 32))
	ca, err := enroll.NewCA()
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Pool: pool, Box: box, CA: ca, Hub: events.NewHub(), PublicURL: "https://panel.example", Version: "0.1.0", Install: hoststest.Files(),
		PollEvery: 100 * time.Millisecond, EnrollEvery: 100 * time.Millisecond, OfflineAfter: time.Second}
	if change != nil {
		change(&cfg)
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var admin string
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, role) VALUES ('root', 'x', 'admin') RETURNING id`).Scan(&admin); err != nil {
		t.Fatal(err)
	}
	srv, err := httpapi.New(httpapi.Config{Auth: apitest.Auth{User: httpapi.User{ID: admin, Name: "root", Role: "admin"}}})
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
	var wg sync.WaitGroup
	wg.Go(func() { s.Run(ctx) })
	wg.Go(func() { s.Hub.Run(ctx) })
	t.Cleanup(func() { cancel(); wg.Wait() })
	f := &fixture{Service: s, Client: apitest.Serve(t, h).Client()}
	hoststest.Eventually(t, "the service to run", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.running })
	return f
}

// add creates a host and returns its id and token.
func (f *fixture) add(t *testing.T, name, mode string, port int) (id, token string) {
	t.Helper()
	out := f.Must(t, "POST", "/hosts", obj{"name": name, "agent_address": "127.0.0.1", "agent_port": port, "network_mode": mode})
	return out["host"].(obj)["id"].(string), out["token"].(string)
}

func (f *fixture) host(t *testing.T, id string) obj { return f.Must(t, "GET", "/hosts/"+id, nil) }

func (f *fixture) wait(t *testing.T, id, status string) {
	t.Helper()
	hoststest.Eventually(t, "host "+status, func() bool { return f.host(t, id)["status"] == status })
}

// online adds a host with a running agent.
func (f *fixture) online(t *testing.T, name, mode string) (string, *hoststest.Agent) {
	t.Helper()
	port := hoststest.FreePort(t)
	id, token := f.add(t, name, mode, port)
	a := hoststest.Start(t, port, token)
	f.wait(t, id, "online")
	return id, a
}

func (f *fixture) count(t *testing.T, sql string, args ...any) (n int) {
	t.Helper()
	if err := f.Pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (f *fixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := f.Pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func TestInstallCommandHasTheHostsOptions(t *testing.T) {
	f := setup(t, nil)
	for _, c := range []struct {
		in   obj
		want string
	}{
		{obj{}, " --network shared"},
		{obj{"private_address": "10.0.0.7", "backend_port_min": 26000, "backend_port_max": 26010}, " --network shared --address 10.0.0.7 --backend-ports 26000-26010"},
	} {
		in := obj{"name": fmt.Sprint("host", len(c.in)), "agent_address": "192.0.2.1", "network_mode": "shared"}
		maps.Copy(in, c.in)
		h := f.Must(t, "POST", "/hosts", in)["host"].(obj)
		if got := f.Must(t, "GET", "/hosts/"+h["id"].(string)+"/install-command", nil)["command"].(string); !strings.HasSuffix(got, "--from https://panel.example --control-plane-ca "+enroll.Fingerprint(f.CA.Cert)+c.want) {
			t.Errorf("got %s\nwant the end %s", got, c.want)
		}
	}
}

func TestEnrollByItself(t *testing.T) {
	f := setup(t, nil)
	live, stop := f.Hub.Subscribe()
	defer stop()
	port := hoststest.FreePort(t)
	out := f.Must(t, "POST", "/hosts", obj{"name": "alpha", "agent_address": "127.0.0.1", "agent_port": port, "network_mode": "wireguard"})
	h := out["host"].(obj)
	id := h["id"].(string)
	if h["status"] != "pending" || h["private_address"] != "10.213.0.1" || h["enrollment"].(obj)["state"] != "waiting_for_agent" {
		t.Errorf("got %v", h)
	}
	if n := h["network"].(obj); n["endpoint"] != "127.0.0.1:51820" || n["up_to_date"] != false {
		t.Errorf("got %v", n)
	}
	command := out["install"].(obj)["command"].(string)
	want := `curl -fsSLO https://panel.example/api/v1/install/install.sh && echo "` + f.install[installScript] +
		`  install.sh" | sha256sum -c && sudo sh install.sh --from https://panel.example --control-plane-ca ` + enroll.Fingerprint(f.CA.Cert) + ` --network wireguard --subnet 10.213.0.0/24 --port ` + strconv.Itoa(port)
	if command != want || strings.Contains(command, out["token"].(string)) {
		t.Errorf("got  %s\nwant %s", command, want)
	}
	f.Fails(t, "agent_unreachable", "POST", "/hosts/"+id+"/enroll", nil)
	hoststest.Eventually(t, "a try", func() bool { return f.host(t, id)["enrollment"].(obj)["last_tried_at"] != nil })
	if e := f.host(t, id)["enrollment"].(obj); e["state"] != "waiting_for_agent" || e["message"] != nil {
		t.Errorf("got %v", e)
	}

	hoststest.Start(t, port, out["token"].(string))
	f.wait(t, id, "online")
	hoststest.Eventually(t, "the network list", func() bool { return f.host(t, id)["network"].(obj)["up_to_date"] == true })
	h = f.host(t, id)
	if h["enrollment"] != nil || h["agent_version"] != "0.1.0-mock" || h["agent_outdated"] != true || h["engine"].(obj)["name"] != "podman" ||
		h["capacity"].(obj)["memory_total_mb"] != 32768.0 || len(h["checks"].([]any)) != 2 || h["network"].(obj)["public_key"] == nil {
		t.Errorf("got %v", h)
	}
	if n := f.count(t, `SELECT count(*) FROM agent_certificates WHERE revoked_at IS NULL`); n != 1 {
		t.Errorf("%d certificates", n)
	}
	if n := f.count(t, `SELECT count(*) FROM audit_events WHERE action = 'enrollHost' AND outcome = 'succeeded' AND actor_type = 'system' AND target_name = 'alpha'`); n != 1 {
		t.Errorf("%d audit events", n)
	}
	for {
		select {
		case e := <-live:
			if e.Name == "host" && strings.Contains(string(e.Data), `"status":"online"`) {
				return
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no event for the host")
		}
	}
}

func TestEnrollRefusesWrongAgent(t *testing.T) {
	f := setup(t, nil)
	port := hoststest.FreePort(t)
	id, _ := f.add(t, "alpha", "shared", port)

	// A machine that knows the CA but not the secret.
	hoststest.Start(t, port, enroll.NewToken(id, f.CA.Cert).String())
	hoststest.Eventually(t, "the failure", func() bool { return f.host(t, id)["enrollment"].(obj)["state"] == "failed" })
	if m := f.host(t, id)["enrollment"].(obj)["message"].(string); !strings.Contains(m, "proof is wrong") {
		t.Errorf("got %q", m)
	}
	if n := f.count(t, `SELECT count(*) FROM agent_certificates`); n != 0 {
		t.Errorf("%d certificates were signed", n)
	}
}

func TestExpiredToken(t *testing.T) {
	f := setup(t, nil)
	port := hoststest.FreePort(t)
	id, token := f.add(t, "alpha", "shared", port)
	f.exec(t, `UPDATE host_enrollment_tokens SET expires_at = now()`)
	hoststest.Start(t, port, token)
	f.Fails(t, "enrollment_failed", "POST", "/hosts/"+id+"/enroll", nil)
	time.Sleep(300 * time.Millisecond)
	if h := f.host(t, id); h["status"] != "pending" || h["enrollment"].(obj)["state"] != "token_expired" {
		t.Errorf("got %v", h)
	}
	if again := f.Must(t, "POST", "/hosts/"+id+"/enrollment-token", nil); again["token"] == token || again["host"].(obj)["enrollment"].(obj)["state"] != "waiting_for_agent" {
		t.Errorf("got %v", again)
	}
}

// The control plane stops after the agent got its certificate, but before it
// noticed. The agent then refuses to enroll again.
func TestEnrollmentCutOff(t *testing.T) {
	f := setup(t, func(c *Config) { c.EnrollEvery = time.Hour })
	port := hoststest.FreePort(t)
	id, token := f.add(t, "alpha", "wireguard", port)
	hoststest.Start(t, port, token)
	ctx := context.Background()
	var tokenID string
	f.Pool.QueryRow(ctx, `SELECT id FROM host_enrollment_tokens`).Scan(&tokenID)
	parsed, _ := enroll.ParseToken(token)
	own, _ := f.conns.ownCert()
	if _, err := enroll.Enroll(ctx, f.CA, own, fmt.Sprintf("127.0.0.1:%d", port), parsed, func(der []byte, key string) error {
		return f.signed(ctx, id, tokenID, der, key)
	}); err != nil {
		t.Fatal(err)
	}
	if h := f.host(t, id); h["status"] != "pending" {
		t.Fatalf("got %v", h["status"])
	}
	h := f.Must(t, "POST", "/hosts/"+id+"/enroll", nil)
	if h["status"] != "online" || h["network"].(obj)["public_key"] == nil {
		t.Errorf("got %v", h)
	}
}

func TestOfflineAndRebuiltHost(t *testing.T) {
	f := setup(t, nil)
	id, a := f.online(t, "alpha", "wireguard")
	key := f.host(t, id)["network"].(obj)["public_key"]
	f.exec(t, instanceSQL, id)

	a.Control(t, "offline", obj{"seconds": 2})
	f.wait(t, id, "offline")
	if n := f.count(t, `SELECT count(*) FROM instances WHERE observed_state = 'unknown'`); n != 1 {
		t.Error("the instance of an offline host is not unknown")
	}
	f.wait(t, id, "online")

	a.Stop()
	f.wait(t, id, "offline")
	if e := f.host(t, id)["enrollment"]; e != nil {
		t.Errorf("got %v", e)
	}
	out := f.Must(t, "POST", "/hosts/"+id+"/enrollment-token", nil)
	if out["host"].(obj)["enrollment"] == nil {
		t.Error("the new token is not shown")
	}
	hoststest.Start(t, a.Port, out["token"].(string)) // the rebuilt machine
	f.wait(t, id, "online")
	if f.host(t, id)["network"].(obj)["public_key"] == key {
		t.Error("the old WireGuard key is still there")
	}
	if n := f.count(t, `SELECT count(*) FROM agent_certificates WHERE revoked_at IS NULL`); n != 1 {
		t.Errorf("%d valid certificates", n)
	}
}

const instanceSQL = `WITH img AS (INSERT INTO approved_images (reference, kind) VALUES ('img', 'server') RETURNING id),
	tpl AS (INSERT INTO templates (name, kind, software, minecraft_version, image_id, memory_mb) SELECT 'paper', 'server', 'paper', '1.21.4', id, 2048 FROM img RETURNING id),
	vol AS (INSERT INTO volumes (host_id, engine_name, label) VALUES ($1, 'v1', 'lobby') RETURNING id)
	INSERT INTO instances (host_id, template_id, volume_id, name, kind, software, image_reference, source, eula_accepted_at, observed_state)
	SELECT $1, tpl.id, vol.id, 'lobby', 'server', 'paper', 'img', 'new', now(), 'running' FROM tpl, vol`

func TestInstanceStates(t *testing.T) {
	f := setup(t, nil)
	id, _ := f.online(t, "alpha", "shared")
	f.exec(t, instanceSQL, id)
	f.exec(t, `INSERT INTO settings_revisions (instance_id, number, state, memory_mb) SELECT id, 1, 'active', 3072 FROM instances`)
	f.exec(t, `INSERT INTO settings_revisions (instance_id, number, state, memory_mb) SELECT id, 2, 'pending', 9999 FROM instances`)
	hoststest.Eventually(t, "the instance to be missing", func() bool {
		return f.count(t, `SELECT count(*) FROM instances WHERE observed_state = 'missing'`) == 1
	})
	if m := f.host(t, id)["capacity"].(obj)["memory_allocated_mb"]; m != 3072.0 {
		t.Errorf("allocated %v", m)
	}

	var inst string
	ctx := context.Background()
	f.Pool.QueryRow(ctx, `SELECT id FROM instances`).Scan(&inst)
	// The control plane also reads the host by itself meanwhile, so what must hold
	// for one report is set up in its transaction, by `before`.
	before := ""
	store := func(asked time.Time, list ...agentapi.InstanceStatus) (state string, changed []string) {
		t.Helper()
		tx, err := f.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err := tx.Exec(ctx, before); err != nil {
			t.Fatal(err)
		}
		if changed, err = storeInstances(ctx, tx, id, list, asked); err != nil {
			t.Fatal(err)
		}
		tx.QueryRow(ctx, `SELECT observed_state FROM instances`).Scan(&state)
		return state, changed
	}
	running := agentapi.InstanceStatus{InstanceID: inst, State: "running", Players: &agentapi.Players{Online: 2, Max: 20}}
	unknown := agentapi.InstanceStatus{InstanceID: "00000000-0000-4000-8000-000000000099", State: "running"}
	if state, changed := store(time.Now(), running, unknown); state != "running" || !slices.Equal(changed, []string{inst}) {
		t.Errorf("got %s, %v", state, changed)
	}
	if _, changed := store(time.Now()); len(changed) != 0 {
		t.Errorf("an unchanged instance was announced: %v", changed)
	}
	f.exec(t, `INSERT INTO jobs (type, host_id, instance_id, requester_name) VALUES ('import', $1, $2, 'x')`, id, inst)
	f.exec(t, `UPDATE instances SET observed_state = 'stopped'`)
	if state, _ := store(time.Now()); state != "stopped" {
		t.Errorf("%s during a job", state)
	}
	before = `UPDATE jobs SET state = 'succeeded', finished_at = now()`
	if state, _ := store(time.Now().Add(-time.Minute), running); state != "stopped" {
		t.Errorf("a report from before the end of a job was stored: %s", state)
	}
}

func TestCertificateRenewal(t *testing.T) {
	f := setup(t, func(c *Config) { c.RenewBefore = enroll.AgentCertLife + time.Hour }) // always due
	id, _ := f.online(t, "alpha", "shared")
	hoststest.Eventually(t, "the renewal", func() bool {
		return f.count(t, `SELECT count(*) FROM audit_events WHERE action = 'renewCertificate'`) == 1
	})
	if f.count(t, `SELECT count(*) FROM agent_certificates WHERE revoked_at IS NULL`) != 1 || f.count(t, `SELECT count(*) FROM agent_certificates`) != 2 {
		t.Error("the old certificate was not revoked")
	}
	seen := f.host(t, id)["last_seen_at"]
	hoststest.Eventually(t, "another report", func() bool { return f.host(t, id)["last_seen_at"] != seen })
}

func TestRevokedCertificate(t *testing.T) {
	f := setup(t, nil)
	id, _ := f.online(t, "alpha", "shared")
	f.exec(t, `UPDATE agent_certificates SET revoked_at = now()`)
	f.conns.forget(id)
	c, err := f.Service.Client(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Call(context.Background(), "GET", "/status", nil, nil); !errors.Is(err, agentapi.ErrNotSent) || !strings.Contains(err.Error(), "revoked") {
		t.Errorf("got %v", err)
	}
	f.wait(t, id, "offline")
}

func TestWireguardNetwork(t *testing.T) {
	f := setup(t, nil)
	p1, p2 := hoststest.FreePort(t), hoststest.FreePort(t)
	a, tokenA := f.add(t, "alpha", "wireguard", p1)
	b, tokenB := f.add(t, "beta", "wireguard", p2)
	f.Fails(t, "invalid_request", "PUT", "/wireguard-settings", obj{"subnet": "10.999.0.0/24"})
	if s := f.Must(t, "PUT", "/wireguard-settings", obj{"subnet": "192.168.77.0/24"}); s["locked"] != false {
		t.Errorf("got %v", s)
	}
	if x, y := f.host(t, a)["private_address"], f.host(t, b)["private_address"]; x == y || !strings.HasPrefix(x.(string), "192.168.77.") || !strings.HasPrefix(y.(string), "192.168.77.") {
		t.Errorf("got %v and %v", x, y)
	}
	hoststest.Start(t, p1, tokenA)
	hoststest.Start(t, p2, tokenB)
	current := func(id string) bool { return f.host(t, id)["network"].(obj)["up_to_date"] == true }
	peers := func(id string) []peer {
		n, err := f.networks(context.Background(), f.Pool)
		if err != nil {
			t.Fatal(err)
		}
		return n[id].Peers
	}
	hoststest.Eventually(t, "both hosts to know each other", func() bool { return len(peers(a)) == 1 && current(a) && current(b) })
	f.Fails(t, "in_use", "PUT", "/wireguard-settings", obj{"subnet": "10.1.2.0/24"})

	f.Must(t, "PATCH", "/hosts/"+b, obj{"wireguard_endpoint": "beta.example:4000"})
	if p := peers(a); *p[0].Endpoint != "beta.example:4000" || p[0].HostID != b {
		t.Errorf("got %v", p)
	}
	hoststest.Eventually(t, "the new endpoint", func() bool { return current(a) })
	f.Must(t, "PATCH", "/hosts/"+b, obj{"wireguard_endpoint": nil, "name": "beta"}) // from now on it follows the address
	if p := peers(a); *p[0].Endpoint != "127.0.0.1:51820" {
		t.Errorf("got %v", *p[0].Endpoint)
	}
	f.Fails(t, "invalid_request", "PATCH", "/hosts/"+b, obj{"private_address": "10.0.0.9"})

	f.Must(t, "DELETE", "/hosts/"+b, nil)
	hoststest.Eventually(t, "the smaller list", func() bool { return len(peers(a)) == 0 && current(a) })
}

func TestManageHosts(t *testing.T) {
	f := setup(t, nil)
	id, _ := f.add(t, "alpha", "shared", 9443)
	for name, body := range map[string]obj{
		"address with a port":    {"name": "x", "agent_address": "a.example:1", "network_mode": "shared"},
		"address with a command": {"name": "x", "agent_address": "a;reboot", "network_mode": "shared"},
		"private name":           {"name": "x", "agent_address": "a", "network_mode": "shared", "private_address": "a.example"},
		"private for wireguard":  {"name": "x", "agent_address": "a", "network_mode": "wireguard", "private_address": "10.0.0.1"},
		"endpoint for shared":    {"name": "x", "agent_address": "a", "network_mode": "shared", "wireguard_endpoint": "a:1"},
		"ports the wrong way":    {"name": "x", "agent_address": "a", "network_mode": "shared", "backend_port_min": 3000, "backend_port_max": 2000},
		"blank name":             {"name": " ", "agent_address": "a", "network_mode": "shared"},
	} {
		if r := f.Do(t, "POST", "/hosts", body); r.Code() != "invalid_request" {
			t.Errorf("%s: %d %v", name, r.Status, r.Body)
		}
	}
	f.Fails(t, "name_taken", "POST", "/hosts", obj{"name": "ALPHA", "agent_address": "a", "network_mode": "shared"})
	h := f.Must(t, "PATCH", "/hosts/"+id, obj{"name": "gamma", "private_address": "10.0.0.5", "backend_port_max": 25610})
	if h["name"] != "gamma" || h["private_address"] != "10.0.0.5" || h["backend_port_max"] != 25610.0 || h["backend_port_min"] != 25600.0 {
		t.Errorf("got %v", h)
	}
	f.Fails(t, "conflict", "POST", "/hosts", obj{"name": "other", "agent_address": "a", "network_mode": "shared", "private_address": "10.0.0.5"})
	f.Fails(t, "invalid_request", "PATCH", "/hosts/"+id, obj{"backend_port_min": 30000})
	if h := f.Must(t, "PATCH", "/hosts/"+id, obj{"private_address": nil}); h["private_address"] != nil {
		t.Errorf("got %v", h["private_address"])
	}
	if items := f.Must(t, "GET", "/hosts", nil)["items"].([]any); len(items) != 1 {
		t.Errorf("%d hosts", len(items))
	}

	f.exec(t, instanceSQL, id)
	f.Fails(t, "host_not_empty", "DELETE", "/hosts/"+id+"?abandon_volumes=true", nil)
	f.exec(t, `UPDATE instances SET volume_id = NULL, removed_at = now(), observed_state = 'removed'`)
	f.exec(t, `UPDATE volumes SET state = 'retained'`)
	r := f.Fails(t, "host_not_empty", "DELETE", "/hosts/"+id, nil)
	if v := r.Body["details"].(obj)["volumes"].([]any); len(v) != 1 || v[0] != "lobby" {
		t.Errorf("got %v", r.Body)
	}
	f.Fails(t, "host_not_empty", "DELETE", "/hosts/"+id+"?abandon_volumes=true", nil) // nobody gives them up
	f.OnRemove(func(ctx context.Context, tx pgx.Tx, hostID string, abandon bool) (func(), error) {
		_, err := tx.Exec(ctx, `UPDATE volumes SET state = 'deleted', deleted_at = now() WHERE host_id = $1 AND $2`, hostID, abandon)
		return nil, err
	})
	f.Must(t, "DELETE", "/hosts/"+id+"?abandon_volumes=true", nil)
	f.Fails(t, "not_found", "GET", "/hosts/"+id, nil)
	f.add(t, "gamma", "shared", 9443) // the name is free again
}

func TestUpdateAgent(t *testing.T) {
	f := setup(t, nil)
	id, a := f.online(t, "alpha", "shared")
	path := "/hosts/" + id + "/agent-update"
	events := func(outcome string) int {
		return f.count(t, `SELECT count(*) FROM audit_events WHERE action = 'updateAgent' AND target_name = 'alpha' AND outcome = $1`, outcome)
	}
	update := func() obj { u, _ := f.host(t, id)["agent_update"].(obj); return u }
	failed := func(want string) {
		t.Helper()
		hoststest.Eventually(t, "the failure", func() bool { u := update(); return u != nil && u["state"] == "failed" })
		if m := update()["message"].(string); !strings.Contains(m, want) {
			t.Errorf("got %q, want %q", m, want)
		}
	}
	if h := f.host(t, id); h["agent_outdated"] != true || h["agent_updatable"] != true || h["agent_update"] != nil {
		t.Fatalf("got %v", h)
	}

	f.exec(t, instanceSQL, id)
	f.exec(t, `INSERT INTO jobs (type, host_id, instance_id, requester_name) SELECT 'backup', host_id, id, 'x' FROM instances`)
	f.Fails(t, "instance_busy", "POST", path, nil)
	f.exec(t, `DELETE FROM jobs`)

	a.Control(t, "fail-next", obj{"action": "update", "code": "update_refused"})
	f.Must(t, "POST", path, nil)
	failed("update_refused")
	a.Control(t, "fail-next", obj{"action": "update", "code": "broken"})
	h := f.Must(t, "POST", path, nil)
	if u := h["agent_update"].(obj); u["state"] != "running" || u["version"] != "0.1.0" {
		t.Errorf("got %v", u)
	}
	f.Fails(t, "wrong_state", "POST", path, nil)
	// The audit log finds a running update by its time.
	if n := f.count(t, `SELECT count(*) FROM audit_events e JOIN hosts h ON h.id::text = e.target_id AND (h.agent_update ->> 'started_at')::timestamptz = e.occurred_at`); n != 1 {
		t.Errorf("%d events belong to the running update", n)
	}
	failed("broken")

	f.Must(t, "POST", path, nil)
	hoststest.Eventually(t, "the new version", func() bool {
		h := f.host(t, id)
		return h["agent_version"] == "0.1.0" && h["agent_outdated"] == false && h["agent_update"] == nil
	})
	f.Fails(t, "wrong_state", "POST", path, nil)
	if a, s, n := events("accepted"), events("succeeded"), events("failed"); a != 3 || s != 1 || n != 2 {
		t.Errorf("%d started, %d succeeded and %d failed in the audit log", a, s, n)
	}

	// What the agent never got, and what nobody hears of again.
	running := func(sent, started string) {
		f.exec(t, `UPDATE hosts SET agent_update = jsonb_build_object('id', 'x', 'state', 'running', 'version', '0.3.0', 'message', NULL,
			'sent_at', now() - $1::interval, 'started_at', now() - $2::interval)`, sent, started)
	}
	running("1 second", "1 minute")
	failed("connection broke")
	a.Stop()
	f.wait(t, id, "offline")
	running("1 second", "1 minute")
	f.Fails(t, "wrong_state", "POST", path, nil)
	if update()["state"] != "running" {
		t.Error("gave up on the update too early")
	}
	running("1 second", "20 minutes")
	failed("did not say")
	f.Fails(t, "host_offline", "POST", path, nil)
}

func TestAgentWithoutUpdates(t *testing.T) {
	f := setup(t, nil)
	id, a := f.online(t, "alpha", "shared")
	a.Stop()
	f.wait(t, id, "offline")
	f.exec(t, `UPDATE hosts SET agent_arch = NULL, status = 'online', last_seen_at = now() + interval '1 minute'`)
	if f.host(t, id)["agent_updatable"] != false {
		t.Error("an agent from before updates looks updatable")
	}
	f.Fails(t, "agent_outdated", "POST", "/hosts/"+id+"/agent-update", nil)
}

func TestInstallFiles(t *testing.T) {
	f := setup(t, nil)
	res, err := http.Get(f.API.URL + "/install/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.ContentLength != int64(len("test install.sh")) {
		t.Errorf("got %s with %d bytes", res.Status, res.ContentLength)
	}
	f.Fails(t, "invalid_request", "GET", "/install/passwd", nil)

	files := hoststest.Files()
	delete(files, installScript)
	for name, change := range map[string]func(*Config){
		"no installer":     func(c *Config) { c.Install = files },
		"command in a URL": func(c *Config) { c.PublicURL = "https://a.example;reboot" },
		"no scheme":        func(c *Config) { c.PublicURL = "panel.example" },
		"path in the URL":  func(c *Config) { c.PublicURL = "https://panel.example/$(id)" },
	} {
		cfg := f.Config
		change(&cfg)
		if _, err := New(cfg); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestOpenCA(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ca.pem")
	a, err := OpenCA(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := OpenCA(path)
	if err != nil {
		t.Fatal(err)
	}
	if !a.Cert.Equal(b.Cert) || !a.Key.Equal(b.Key) {
		t.Error("a restart changed the CA")
	}
}

func TestOutdated(t *testing.T) {
	for _, c := range []struct {
		agent, own string
		want       bool
	}{{"0.1.0", "0.2.0", true}, {"0.2.0", "0.2.0", false}, {"0.10.0", "0.9.0", false}, {"0.2.0", "dev", false}, {"dev", "0.2.0", false}} {
		if got := Outdated(&c.agent, c.own); got != c.want {
			t.Errorf("%s against %s: %v", c.agent, c.own, got)
		}
	}
}
