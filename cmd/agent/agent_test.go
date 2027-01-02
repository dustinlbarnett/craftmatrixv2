package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"craftmatrix/contracts"
	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/ops/engine"
	"craftmatrix/pkg/enroll"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"
)

// These tests run the real agent program against a real container engine and
// talk to it like the control plane does. They need the images from
// testdata/images/build.sh. See README.md.
//
//	CM_TEST_SOCKET  the engine's socket. Without it, the tests are skipped
//	CM_TEST_ENGINE  docker or podman
//	CM_TEST_USER    the user that runs the agent, for rootless Podman
//	CM_TEST_PORT    first of 100 free ports, default 29000

type obj = map[string]any

const (
	hostID = "11111111-1111-4111-8111-111111111111"
	secret = "test-forwarding-secret-1234"
)

var agentBinary string

func TestMain(m *testing.M) {
	if os.Getenv("CM_TEST_SOCKET") == "" {
		os.Exit(m.Run())
	}
	dir, err := os.MkdirTemp("", "cm-agent-")
	if err == nil {
		err = os.Chmod(dir, 0o755)
	}
	if err != nil {
		panic(err)
	}
	agentBinary = filepath.Join(dir, "craftmatrix-agent")
	build := exec.Command("go", "build", "-o", agentBinary, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		panic(string(out))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type agent struct {
	t      *testing.T
	dir    string
	config string
	port   int    // of the agent, and first of ten for this test
	host   string // where the agent runs
	ca     *enroll.CA
	client tls.Certificate
	cmd    *exec.Cmd
	http   *http.Client
	router routers.Router
	jobs   int
	uid    *syscall.Credential
	home   string
	slow   int // how many times longer an operation may take than usual
}

var nextPort = 0

func start(t *testing.T) *agent {
	socket := os.Getenv("CM_TEST_SOCKET")
	if socket == "" {
		t.Skip("CM_TEST_SOCKET is not set")
	}
	base := 29000
	if p, err := strconv.Atoi(os.Getenv("CM_TEST_PORT")); err == nil {
		base = p
	}
	a := &agent{t: t, host: "127.0.0.1", port: base + nextPort, dir: t.TempDir(), home: "/"}
	nextPort += 10
	for d := a.dir; d != "/"; d = filepath.Dir(d) {
		if i, err := os.Stat(d); err == nil && i.Mode().Perm()&0o005 == 0 {
			must(t, os.Chmod(d, 0o755))
		}
	}
	state := filepath.Join(a.dir, "state")
	must(t, os.Mkdir(state, 0o700))
	if name := os.Getenv("CM_TEST_USER"); name != "" {
		u, err := user.Lookup(name)
		must(t, err)
		uid, _ := strconv.Atoi(u.Uid)
		gid, _ := strconv.Atoi(u.Gid)
		must(t, os.Chown(state, uid, gid))
		a.uid, a.home = &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}, u.HomeDir
	}
	engineName := os.Getenv("CM_TEST_ENGINE")
	if engineName == "" {
		engineName = "docker"
	}
	a.config = filepath.Join(a.dir, "agent.json")
	b, _ := json.Marshal(core.Config{Listen: a.addr(), StateDir: state, ImportDir: filepath.Join(a.dir, "import"), EngineSocket: socket, EngineName: engineName, Network: core.NetworkShared,
		Subnet: "127.0.0.0/8", PrivateAddress: "127.0.0.1", BackendPortMin: 25600, BackendPortMax: 25699, HelperSocket: filepath.Join(a.dir, "none.sock")})
	must(t, os.WriteFile(a.config, b, 0o644))

	token := a.controlPlane()
	give := a.command("enroll", a.config)
	give.Stdin = strings.NewReader(token.String())
	out, err := give.CombinedOutput()
	if err != nil {
		t.Fatalf("enroll: %v %s", err, out)
	}
	a.run()
	eventually(t, 10*time.Second, func() error {
		_, err := enroll.Enroll(context.Background(), a.ca, a.client, a.addr(), token, func([]byte, string) error { return nil })
		return err
	})
	t.Cleanup(a.cleanup)
	return a
}

// controlPlane prepares what the control plane has: its CA, its certificate,
// a new token and the contract.
func (a *agent) controlPlane() enroll.Token {
	doc, err := openapi3.NewLoader().LoadFromData(contracts.Agent)
	must(a.t, err)
	a.router, err = gorillamux.NewRouter(doc)
	must(a.t, err)
	a.ca, err = enroll.NewCA()
	must(a.t, err)
	a.client, err = a.ca.ControlPlaneCert()
	must(a.t, err)
	a.http = &http.Client{Transport: &http.Transport{TLSClientConfig: enroll.ClientTLS(a.ca.Cert, a.client, hostID)}}
	return enroll.NewToken(hostID, a.ca.Cert)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func eventually(t *testing.T, d time.Duration, f func() error) {
	t.Helper()
	end := time.Now().Add(d)
	for {
		err := f()
		if err == nil {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("still failing after %s: %v", d, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (a *agent) addr() string { return fmt.Sprintf("%s:%d", a.host, a.port) }

func (a *agent) command(args ...string) *exec.Cmd {
	c := exec.Command(agentBinary, args...)
	c.Dir = a.home
	c.SysProcAttr = &syscall.SysProcAttr{Credential: a.uid}
	return c
}

func (a *agent) run() {
	a.t.Helper()
	log, err := os.OpenFile(filepath.Join(a.dir, "agent.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	must(a.t, err)
	defer log.Close()
	a.cmd = a.command("run", a.config)
	a.cmd.Stdout, a.cmd.Stderr = log, log
	must(a.t, a.cmd.Start())
}

// crash ends the agent without a chance to clean up, and starts it again.
func (a *agent) crash() {
	a.t.Helper()
	a.cmd.Process.Kill()
	a.cmd.Wait()
	a.http.CloseIdleConnections()
	a.run()
	eventually(a.t, 20*time.Second, func() error { _, err := a.try("GET", "/status", nil); return err })
}

func (a *agent) cleanup() {
	a.cmd.Process.Signal(syscall.SIGTERM)
	a.cmd.Wait()
	if a.t.Failed() {
		b, _ := os.ReadFile(filepath.Join(a.dir, "agent.log"))
		a.t.Logf("agent log:\n%s", b)
	}
}

type answer struct {
	status int
	body   []byte
}

func (r answer) json() obj {
	var o obj
	json.Unmarshal(r.body, &o)
	return o
}

// try sends one request and checks the answer against the contract.
func (a *agent) try(method, path string, body any) (answer, error) {
	var raw []byte
	kind := "application/json"
	switch b := body.(type) {
	case nil:
	case []byte:
		raw, kind = b, "application/octet-stream"
	default:
		raw, _ = json.Marshal(b)
	}
	req, err := http.NewRequest(method, "https://"+a.addr()+"/v1"+path, bytes.NewReader(raw))
	if err != nil {
		return answer{}, err
	}
	if body != nil {
		req.Header.Set("Content-Type", kind)
	}
	res, err := a.http.Do(req)
	if err != nil {
		return answer{}, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return answer{}, err
	}
	check, _ := http.NewRequest(method, "https://"+a.addr()+"/v1"+path, nil)
	check.URL.Scheme, check.URL.Host = "", ""
	route, params, err := a.router.FindRoute(check)
	if err != nil {
		return answer{}, fmt.Errorf("%s: %w", path, err)
	}
	in := &openapi3filter.RequestValidationInput{Request: check, PathParams: params, Route: route}
	if err := openapi3filter.ValidateResponse(context.Background(), &openapi3filter.ResponseValidationInput{RequestValidationInput: in, Status: res.StatusCode,
		Header: res.Header, Body: io.NopCloser(bytes.NewReader(b)), Options: &openapi3filter.Options{IncludeResponseStatus: true}}); err != nil {
		return answer{}, fmt.Errorf("the answer to %s %s breaks the contract: %w\n%s", method, path, err, b)
	}
	return answer{res.StatusCode, b}, nil
}

func (a *agent) call(want int, method, path string, body any) obj {
	a.t.Helper()
	r, err := a.try(method, path, body)
	must(a.t, err)
	if r.status != want {
		a.t.Fatalf("%s %s: got %d, want %d: %s", method, path, r.status, want, r.body)
	}
	return r.json()
}

func (a *agent) begin(body obj) string {
	a.t.Helper()
	a.jobs++
	id := fmt.Sprintf("00000000-0000-4000-8000-%012d", a.jobs)
	a.call(202, "PUT", "/operations/"+id, body)
	return id
}

func (a *agent) wait(id string) obj {
	a.t.Helper()
	rev, end := 0, time.Now().Add(time.Duration(5*max(a.slow, 1))*time.Minute)
	for time.Now().Before(end) {
		o := a.call(200, "GET", fmt.Sprintf("/operations/%s?after_revision=%d&wait_seconds=5", id, rev), nil)
		rev = int(o["revision"].(float64))
		if o["state"] != "running" {
			return o
		}
	}
	a.t.Fatal("the operation does not end")
	return nil
}

// ok runs an operation that must succeed. fails wants an error code.
func (a *agent) ok(body obj) obj {
	a.t.Helper()
	o := a.wait(a.begin(body))
	if o["state"] != "succeeded" {
		b, _ := json.MarshalIndent(o, "", " ")
		a.t.Fatalf("%s failed: %s", body["action"], b)
	}
	return o
}

func (a *agent) fails(code string, body obj) obj {
	a.t.Helper()
	o := a.wait(a.begin(body))
	b, _ := json.MarshalIndent(o, "", " ")
	if e, _ := o["error"].(obj); e == nil || e["code"] != code {
		a.t.Fatalf("%s: want %s, got %s", body["action"], code, b)
	}
	return o
}

func steps(o obj) string {
	var out []string
	for _, s := range o["steps"].([]any) {
		st := s.(obj)
		if st["state"] == "skipped" {
			out = append(out, "("+st["name"].(string)+")")
		} else {
			out = append(out, st["name"].(string))
		}
	}
	return strings.Join(out, " ")
}

func (a *agent) wantSteps(o obj, want string) {
	a.t.Helper()
	if got := steps(o); got != want {
		a.t.Errorf("steps of %s:\n got %s\nwant %s", o["action"], got, want)
	}
}

func (a *agent) instance(id string) obj {
	a.t.Helper()
	for _, i := range a.call(200, "GET", "/status", nil)["instances"].([]any) {
		if i.(obj)["instance_id"] == id {
			return i.(obj)
		}
	}
	return obj{}
}

func (a *agent) wantState(id, state, desired string) {
	a.t.Helper()
	if i := a.instance(id); i["state"] != state || i["desired_state"] != desired {
		a.t.Fatalf("instance is %v, wanted %v. Expected %s, wanted %s", i["state"], i["desired_state"], state, desired)
	}
}

// engine calls the container engine directly, to look behind the agent's back.
func engineCall(t *testing.T, method, path string, out any) int {
	t.Helper()
	c := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", os.Getenv("CM_TEST_SOCKET"))
	}}}
	req, _ := http.NewRequest(method, "http://engine/v1.41"+path, nil)
	res, err := c.Do(req)
	must(t, err)
	defer res.Body.Close()
	if out != nil {
		json.NewDecoder(res.Body).Decode(out)
	}
	return res.StatusCode
}

// file reads a file of an instance, or "" if there is none.
func file(t *testing.T, id, path string) string {
	t.Helper()
	c := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", os.Getenv("CM_TEST_SOCKET"))
	}}}
	res, err := c.Get("http://engine/v1.41/containers/cm-" + id + "/archive?path=" + url.QueryEscape(path))
	must(t, err)
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return ""
	}
	b, _ := io.ReadAll(res.Body)
	if len(b) < 512 {
		return ""
	}
	return strings.TrimRight(string(b[512:]), "\x00")
}

// exec runs a command in the container of an instance and returns what it says.
func (a *agent) exec(id string, command ...string) string {
	a.t.Helper()
	cli := os.Getenv("CM_TEST_ENGINE")
	if cli == "" {
		cli = "docker"
	}
	c := exec.Command(cli, append([]string{"--url=unix://" + os.Getenv("CM_TEST_SOCKET"), "exec", "-u", "1000", "cm-" + id}, command...)...)
	if cli == "docker" {
		c = exec.Command("docker", append([]string{"-H", "unix://" + os.Getenv("CM_TEST_SOCKET"), "exec", "-u", "1000", "cm-" + id}, command...)...)
	}
	out, err := c.CombinedOutput()
	if err != nil {
		a.t.Fatalf("%v: %v %s", command, err, out)
	}
	return strings.TrimSpace(string(out))
}

// logs returns the output of a container.
func (a *agent) logs(id string) string {
	a.t.Helper()
	lines, err := engine.New(os.Getenv("CM_TEST_SOCKET")).Logs(context.Background(), "cm-"+id, 1000)
	must(a.t, err)
	return strings.Join(lines, "\n")
}

func wipe(t *testing.T, ids ...string) {
	drop := func() {
		for _, id := range ids {
			for _, n := range []string{"cm-" + id, "cm-" + id + "-old"} {
				engineCall(t, "POST", "/containers/"+n+"/kill?signal=SIGKILL", nil)
				engineCall(t, "DELETE", "/containers/"+n+"?force=true", nil)
			}
			engineCall(t, "DELETE", "/volumes/cm-test-"+id, nil)
		}
	}
	drop()
	t.Cleanup(drop)
}

func newID(n int) string { return fmt.Sprintf("22222222-2222-4222-8222-%012d", n+os.Getpid()*100) }

func spec(id string, port int) obj {
	return obj{"name": "test", "kind": "server", "software": "paper", "minecraft_version": "1.21.11", "image": "localhost/cm-test-stub",
		"memory_mb": 768, "cpu_limit": nil, "stop_timeout_seconds": 60, "volume_name": "cm-test-" + id, "forwarding_secret": nil,
		"settings": obj{"motd": "Hello \\ §aworld: \"quoted\"", "max_players": 7, "whitelist_enabled": true, "properties": obj{"spawn-protection": "3"}},
		"network":  obj{"bind": "public", "host_port": port, "proxy_network": nil}}
}

func with(o obj, change func(obj)) obj {
	b, _ := json.Marshal(o)
	var c obj
	json.Unmarshal(b, &c)
	change(c)
	return c
}

func deploy(id string, s obj) obj {
	return obj{"action": "deploy", "instance_id": id, "spec": s, "volume": obj{"create": true}, "eula_accepted": true}
}

func want(t *testing.T, what, text string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(text, p) {
			t.Errorf("%s lacks %q:\n%s", what, p, text)
		}
	}
}

func TestLifecycle(t *testing.T) {
	a := start(t)
	id := newID(1)
	wipe(t, id)
	s := spec(id, a.port+1)

	// Refused before anything happens.
	a.call(400, "PUT", "/operations/"+newID(90), with(deploy(id, s), func(o obj) { o["surprise"] = 1 }))
	a.call(400, "PUT", "/operations/"+newID(90), with(deploy(id, s), func(o obj) { o["eula_accepted"] = false }))
	for _, k := range []string{"online-mode", "rcon.password", "Enable-RCON", "server-port"} {
		a.call(400, "PUT", "/operations/"+newID(90), with(deploy(id, s), func(o obj) { o["spec"].(obj)["settings"].(obj)["properties"] = obj{k: "x"} }))
	}
	a.call(404, "PUT", "/operations/"+newID(90), obj{"action": "start", "instance_id": id})

	first := with(deploy(id, s), func(o obj) {
		o["initial_whitelist"], o["initial_operators"] = []string{"Alice", "Nobody"}, []string{"Alice"}
	})
	job := a.begin(first)
	if o := a.call(200, "PUT", "/operations/"+job, first); o["id"] != job {
		t.Error("repeating a request did not return the operation")
	}
	a.call(409, "PUT", "/operations/"+job, deploy(id, s))
	a.call(409, "PUT", "/operations/"+newID(91), obj{"action": "kill", "instance_id": id})
	o := a.wait(job)
	if o["state"] != "succeeded" {
		t.Fatalf("deploy: %v", o)
	}
	a.wantSteps(o, "pull_image create_volume write_config create_container start health_check")
	want(t, "deploy", fmt.Sprint(o), "sha256:", "Nobody: That player does not exist")
	a.wantState(id, "running", "running")
	if p := a.instance(id)["players"].(obj); p["max"] != 20.0 {
		t.Error("players", p)
	}
	props := file(t, id, "/data/server.properties")
	want(t, "server.properties", props, "max-players=7", "spawn-protection=3", "white-list=true", "online-mode=true", "enable-query=false")
	t.Logf("motd line: %s", grep(props, "motd="))
	var c struct {
		HostConfig struct {
			Memory        int64
			RestartPolicy struct{ Name string }
		}
	}
	engineCall(t, "GET", "/containers/cm-"+id+"/json", &c)
	if c.HostConfig.RestartPolicy.Name != "on-failure" {
		t.Error("restart policy", c.HostConfig.RestartPolicy.Name)
	}

	players := a.call(200, "GET", "/instances/"+id+"/players", nil)
	want(t, "players", fmt.Sprint(players), "whitelist:[Alice]", "operators:[Alice]")
	a.ok(obj{"action": "manage_players", "instance_id": id, "changes": []obj{{"action": "ban", "name": "Mallory", "reason": "bad\nstop"}, {"action": "whitelist_remove", "name": "Alice"}}})
	want(t, "players", fmt.Sprint(a.call(200, "GET", "/instances/"+id+"/players", nil)), "Mallory", "whitelist:[]")
	a.fails("command_failed", obj{"action": "manage_players", "instance_id": id, "changes": []obj{{"action": "whitelist_add", "name": "Nobody"}}})

	online := func() string { return fmt.Sprint(a.call(200, "GET", "/instances/"+id+"/online-players", nil)) }
	want(t, "nobody online", online(), "map[names:[] online:0]")
	a.exec(id, "rcon-cli", "join Alex")
	a.exec(id, "rcon-cli", "join .Sam")
	want(t, "online", online(), "map[names:[.Sam Alex] online:2]")
	a.call(404, "POST", "/instances/"+id+"/kick", obj{"name": "Steve"})
	a.call(400, "POST", "/instances/"+id+"/kick", obj{"name": "Alex\nstop"})
	a.call(204, "POST", "/instances/"+id+"/kick", obj{"name": "alex", "reason": "Be nice"})
	want(t, "online after a kick", online(), "map[names:[.Sam] online:1]")
	a.call(204, "POST", "/instances/"+id+"/kick", obj{"name": ".Sam"})

	say := func(status int, command string) obj {
		return a.call(status, "POST", "/instances/"+id+"/command", obj{"command": command})
	}
	want(t, "answer", fmt.Sprint(say(200, "whitelist add Bob")["output"]), "Bob")
	want(t, "whitelist", fmt.Sprint(a.call(200, "GET", "/instances/"+id+"/players", nil)), "whitelist:[Bob]")
	say(400, "--host example.com")
	say(400, "say one\nstop")

	a.wantSteps(a.ok(obj{"action": "restart", "instance_id": id, "warning_seconds": 2}), "warn_players save_world stop start health_check")
	if got := file(t, id, "/data/stub-state"); got != "running" {
		t.Error("state", got)
	}
	a.wantState(id, "running", "running")

	// A server that does not stop is left alone.
	quick := with(s, func(o obj) { o["stop_timeout_seconds"] = 10 })
	a.ok(obj{"action": "configure_instance", "instance_id": id, "spec": quick, "start": true, "warning_seconds": 0})
	a.exec(id, "touch", "/data/stub-hang-on-stop")
	a.fails("stop_timeout", obj{"action": "stop", "instance_id": id, "warning_seconds": 0})
	a.wantState(id, "running", "stopped")
	a.ok(obj{"action": "kill", "instance_id": id})
	a.wantState(id, "stopped", "stopped")
	time.Sleep(2 * time.Second) // the restart policy must not bring it back
	a.wantState(id, "stopped", "stopped")
	a.call(409, "GET", "/instances/"+id+"/online-players", nil)
	if e := say(409, "list"); e["code"] != "not_running" {
		t.Error("a command to a stopped server", e)
	}
	a.fails("not_running", obj{"action": "manage_players", "instance_id": id, "changes": []obj{{"action": "unban", "name": "Mallory"}}})

	a.wantSteps(a.ok(obj{"action": "start", "instance_id": id}), "start health_check")
	a.exec(id, "rm", "/data/stub-hang-on-stop")
	a.wantSteps(a.ok(obj{"action": "stop", "instance_id": id, "warning_seconds": 0}), "warn_players save_world stop")
	a.wantState(id, "stopped", "stopped")
	if got := file(t, id, "/data/stub-state"); got != "clean" {
		t.Errorf("the server did not stop cleanly: %q", got)
	}

	// Remove keeps the volume, which can then be used again or deleted.
	vol := "cm-test-" + id
	a.fails("volume_in_use", obj{"action": "delete_volume", "volume_name": vol})
	a.wantSteps(a.ok(obj{"action": "remove", "instance_id": id, "warning_seconds": 0}), "(warn_players) (save_world) (stop) remove_container")
	if len(a.instance(id)) != 0 {
		t.Error("the instance is still listed")
	}
	a.fails("volume_in_use", deploy(id, s))
	a.ok(with(deploy(id, s), func(o obj) { o["volume"].(obj)["create"] = false }))
	want(t, "players", fmt.Sprint(a.call(200, "GET", "/instances/"+id+"/players", nil)), "Mallory")
	a.ok(obj{"action": "remove", "instance_id": id, "warning_seconds": 0})
	a.ok(obj{"action": "delete_volume", "volume_name": vol})
	a.fails("volume_missing", obj{"action": "delete_volume", "volume_name": vol})
	a.fails("volume_missing", with(deploy(id, s), func(o obj) { o["volume"].(obj)["create"] = false }))

	a.call(204, "DELETE", "/operations/"+job, nil)
	a.call(404, "GET", "/operations/"+job, nil)
}

// TestSpeed waits for the speed of two servers, which takes two answers half a
// minute apart. One answers like Forge. CM_TEST_PAPER and CM_TEST_FORGE replace
// the stand-ins with real servers.
func TestSpeed(t *testing.T) {
	a := start(t)
	paper, forge := newID(1), newID(2)
	wipe(t, paper, forge)
	for i, x := range []struct{ id, software, real string }{{paper, "paper", "CM_TEST_PAPER"}, {forge, "forge", "CM_TEST_FORGE"}} {
		s := spec(x.id, a.port+1+i)
		s["software"] = x.software
		if os.Getenv(x.real) != "" {
			s["image"], s["memory_mb"] = "localhost/cm-test-"+x.software, 2048
		}
		a.ok(deploy(x.id, s))
	}
	tps := func(id string, after time.Time) float64 {
		for end := time.Now().Add(100 * time.Second); time.Now().Before(end); time.Sleep(time.Second) {
			samples := a.call(200, "GET", "/metrics?after="+url.QueryEscape(after.UTC().Format(time.RFC3339)), nil)["items"].([]any)
			for _, x := range samples {
				if v, ok := x.(obj)["tps"].(float64); ok && x.(obj)["instance_id"] == id {
					return v
				}
			}
		}
		t.Fatal("the speed was not measured")
		return 0
	}
	begin := time.Now()
	for _, id := range []string{paper, forge} {
		// Newer versions pause a minute after the start, because nobody is online.
		if v := tps(id, begin); v < 18 {
			t.Errorf("a server without load runs at %v ticks per second", v)
		}
	}
	if os.Getenv("CM_TEST_PAPER") != "" {
		signal := func(name string) {
			a.exec(paper, "sh", "-c", `for p in /proc/[0-9]*; do [ "$(cat $p/comm)" != java ] || kill -`+name+` ${p#/proc/}; done`)
		}
		begin := time.Now()
		signal("STOP")
		time.Sleep(12 * time.Second)
		signal("CONT")
		if v := tps(paper, begin); v < 5 || v > 17 {
			t.Errorf("after a hang of 12 seconds, the server has %v ticks per second", v)
		}
	}
	for _, id := range []string{paper, forge} {
		connections := 0
		for l := range strings.Lines(a.logs(id)) {
			if strings.Contains(l, "rcon login") || strings.Contains(l, "Thread RCON Client") {
				connections++
			}
		}
		if connections != 1 { // it stays open
			t.Errorf("measuring wrote %d lines to the log:\n%s", connections, a.logs(id))
		}
	}
}

func grep(text, part string) string {
	for l := range strings.Lines(text) {
		if strings.Contains(l, part) {
			return strings.TrimSpace(l)
		}
	}
	return ""
}

// The engine starts a crashing server again and again, until it is stopped.
func TestStopCrashingServer(t *testing.T) {
	a := start(t)
	id := newID(6)
	wipe(t, id)
	a.ok(deploy(id, spec(id, a.port+1)))
	a.exec(id, "touch", "stub-no-start")
	engineCall(t, "POST", "/containers/cm-"+id+"/kill?signal=SIGKILL", nil)
	engineCall(t, "POST", "/containers/cm-"+id+"/start", nil)
	eventually(t, time.Minute, func() error {
		if s := a.instance(id)["state"]; s != "crashed" {
			return fmt.Errorf("state %v", s)
		}
		return nil
	})
	a.ok(obj{"action": "stop", "instance_id": id, "warning_seconds": 0})
	a.wantState(id, "stopped", "stopped")
}

func TestFailedDeploymentLeavesNothing(t *testing.T) {
	a := start(t)
	id := newID(11)
	wipe(t, id)
	bad := with(spec(id, a.port+1), func(o obj) { o["settings"].(obj)["properties"] = obj{"stub-fail": "true"} })
	o := a.fails("start_failed", deploy(id, bad))
	want(t, "log tail", fmt.Sprint(o["error"]), "cannot start with these settings")
	gone := func() {
		t.Helper()
		if engineCall(t, "GET", "/containers/cm-"+id+"/json", nil) != 404 || engineCall(t, "GET", "/volumes/cm-test-"+id, nil) != 404 {
			t.Error("the failed deployment left something behind")
		}
	}
	gone()
	a.fails("image_pull_failed", deploy(id, with(spec(id, a.port+1), func(o obj) { o["image"] = "localhost/cm-test-does-not-exist:1" })))
	l, err := net.Listen("tcp", fmt.Sprintf(":%d", a.port+1))
	must(t, err)
	a.fails("port_unavailable", deploy(id, spec(id, a.port+1)))
	l.Close()
	gone()

	// The agent dies in the middle, and cleans up when it is back.
	job := a.begin(deploy(id, spec(id, a.port+1)))
	eventually(t, time.Minute, func() error {
		if engineCall(t, "GET", "/containers/cm-"+id+"/json", nil) != 200 {
			return errors.New("no container yet")
		}
		return nil
	})
	a.crash()
	if e := a.wait(job)["error"].(obj); e["code"] != "agent_restarted" {
		t.Error("error", e)
	}
	eventually(t, 30*time.Second, func() error {
		if engineCall(t, "GET", "/volumes/cm-test-"+id, nil) != 404 {
			return errors.New("the volume is still there")
		}
		return nil
	})
	gone()
}

func TestSettingsAndRollback(t *testing.T) {
	a := start(t)
	id := newID(21)
	wipe(t, id)
	s := spec(id, a.port+1)
	a.ok(deploy(id, s))
	configure := func(change func(obj)) obj {
		return obj{"action": "configure_instance", "instance_id": id, "spec": with(s, change), "start": false, "warning_seconds": 0}
	}
	settings := func(o obj) obj { return o["settings"].(obj) }

	o := a.ok(configure(func(o obj) {
		settings(o)["max_players"] = 9
		o["network"].(obj)["host_port"] = a.port + 2
	}))
	a.wantSteps(o, "warn_players save_world stop write_config create_container start health_check")
	want(t, "server.properties", file(t, id, "/data/server.properties"), "max-players=9")
	if _, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", a.port+2), time.Second); err != nil {
		t.Error("the new port is not open:", err)
	}
	for _, change := range []func(obj){func(o obj) { settings(o)["seed"] = "1" }, func(o obj) { o["volume_name"] = "other" }, func(o obj) { o["software"] = "forge" }} {
		a.call(400, "PUT", "/operations/"+newID(92), configure(change))
	}

	o = a.fails("config_rolled_back", configure(func(o obj) {
		settings(o)["max_players"] = 5
		settings(o)["properties"] = obj{"stub-fail": "true"}
	}))
	want(t, "log tail", fmt.Sprint(o["error"]), "cannot start with these settings")
	a.wantState(id, "running", "running")
	props := file(t, id, "/data/server.properties")
	want(t, "server.properties", props, "max-players=9")
	if strings.Contains(props, "stub-fail") {
		t.Error("the refused entry is still in server.properties")
	}
	if engineCall(t, "GET", "/containers/cm-"+id+"-old/json", nil) != 404 {
		t.Error("the old container is still there")
	}

	// A stopped server that does not start with new settings gets its old ones back.
	stop := obj{"action": "stop", "instance_id": id, "warning_seconds": 0}
	bad := configure(func(o obj) { settings(o)["properties"] = obj{"stub-fail": "true"} })
	bad["start"] = true
	a.ok(stop)
	a.wantSteps(a.fails("config_rolled_back", bad), "(warn_players) (save_world) (stop) write_config create_container start health_check")
	a.wantState(id, "running", "running")
	if strings.Contains(file(t, id, "/data/server.properties"), "stub-fail") {
		t.Error("the refused entry is still in server.properties")
	}
	// A change that fails before the start leaves it stopped.
	a.ok(stop)
	bad = configure(func(o obj) { o["image"] = "localhost/cm-test-none" })
	bad["start"] = true
	a.fails("image_pull_failed", bad)
	a.wantState(id, "stopped", "stopped")
	a.ok(obj{"action": "start", "instance_id": id})

	// Settings files wait for a start, and come back if it fails.
	a.exec(id, "sh", "-c", "mkdir -p plugins/Demo && echo 'a: 1' > plugins/Demo/config.yml && ln -s /etc/hostname plugins/Demo/link.yml && echo 'settings: {}' > bukkit.yml")
	list := fmt.Sprint(a.call(200, "GET", "/instances/"+id+"/config-files", nil))
	want(t, "files", list, "plugins/Demo/config.yml", "bukkit.yml")
	if strings.Contains(list, "link.yml") || strings.Contains(list, "server.properties") {
		t.Error("the list has files that cannot be edited:", list)
	}
	at := func(p string) string { return "/instances/" + id + "/config-files/content?path=" + url.QueryEscape(p) }
	for _, p := range []string{"../etc/passwd", "/etc/passwd", "plugins/../ops.json", ".rcon-cli.yaml", "plugins/Demo/link.yml"} {
		a.call(403, "GET", at(p), nil)
	}
	want(t, "server.properties", fmt.Sprint(a.call(200, "GET", at("server.properties"), nil)), "rcon.password=<managed by CraftMatrix>")
	a.call(403, "PUT", at("server.properties"), obj{"based_on": "x", "content": "x"})
	a.call(404, "GET", at("plugins/none.yml"), nil)
	cur := a.call(200, "GET", at("plugins/Demo/config.yml"), nil)
	a.call(409, "PUT", at("plugins/Demo/config.yml"), obj{"based_on": "x", "content": "a: 2\n"})
	a.call(200, "PUT", at("plugins/Demo/config.yml"), obj{"based_on": cur["sha256"], "content": "a: 2\n"})
	if got := file(t, id, "/data/plugins/Demo/config.yml"); got != "a: 1\n" {
		t.Errorf("the file changed before a start: %q", got)
	}
	a.wantSteps(a.ok(obj{"action": "restart", "instance_id": id, "warning_seconds": 0}), "warn_players save_world stop write_files start health_check")
	if got := file(t, id, "/data/plugins/Demo/config.yml"); got != "a: 2\n" {
		t.Errorf("the file was not changed: %q", got)
	}
	if got := a.call(200, "GET", at("plugins/Demo/config.yml")+"&version=previous", nil)["content"]; got != "a: 1\n" {
		t.Errorf("previous version: %q", got)
	}
	cur = a.call(200, "GET", at("bukkit.yml"), nil)
	a.call(200, "PUT", at("bukkit.yml"), obj{"based_on": cur["sha256"], "content": "broken"})
	a.fails("config_rolled_back", obj{"action": "restart", "instance_id": id, "warning_seconds": 0})
	a.wantState(id, "running", "running")
	if got := file(t, id, "/data/bukkit.yml"); got != "settings: {}\n" {
		t.Errorf("the file was not put back: %q", got)
	}
	a.call(200, "GET", at("bukkit.yml")+"&version=failed", nil)
	a.call(204, "DELETE", at("bukkit.yml"), nil)
	a.call(404, "GET", at("bukkit.yml")+"&version=failed", nil)

	// The agent dies during a change. The server must be back with its old settings.
	a.exec(id, "sh", "-c", "echo 3 > stub-slow-stop")
	job := a.begin(configure(func(o obj) { settings(o)["max_players"] = 4 }))
	eventually(t, 3*time.Minute, func() error {
		if !strings.Contains(fmt.Sprint(a.call(200, "GET", "/operations/"+job, nil)), "name:create_container state:succeeded") {
			return errors.New("not there yet")
		}
		return nil
	})
	a.crash()
	eventually(t, 3*time.Minute, func() error {
		if i := a.instance(id); i["state"] != "running" {
			return fmt.Errorf("state %v", i["state"])
		}
		return nil
	})
	want(t, "server.properties", file(t, id, "/data/server.properties"), "max-players=9")

	// The agent dies while the server stops for a restart.
	job = a.begin(obj{"action": "restart", "instance_id": id, "warning_seconds": 0})
	eventually(t, 3*time.Minute, func() error {
		if !strings.Contains(fmt.Sprint(a.call(200, "GET", "/operations/"+job, nil)), "name:stop state:running") {
			return errors.New("not there yet")
		}
		return nil
	})
	time.Sleep(500 * time.Millisecond)
	a.crash()
	time.Sleep(4 * time.Second)
	eventually(t, 3*time.Minute, func() error {
		if i := a.instance(id); i["state"] != "running" {
			return fmt.Errorf("state %v", i["state"])
		}
		return nil
	})
}

// The file manager on a server and on a proxy, both running.
func TestFileManager(t *testing.T) {
	a := start(t)
	server, proxy := newID(7), newID(8)
	wipe(t, server, proxy)
	a.ok(deploy(proxy, with(spec(proxy, a.port+1), func(o obj) {
		o["kind"], o["software"], o["image"], o["minecraft_version"], o["settings"] = "proxy", "velocity", "localhost/cm-test-proxy", nil, obj{}
		o["forwarding_secret"] = secret
		o["network"].(obj)["proxy_network"] = "cm-test-files"
	})))
	jar := sha256.Sum256([]byte("jar"))
	a.call(204, "PUT", "/plugin-files/"+hex.EncodeToString(jar[:]), []byte("jar"))
	a.ok(with(deploy(server, with(spec(server, 0), func(o obj) {
		o["network"] = obj{"bind": "none", "host_port": nil, "proxy_network": "cm-test-files"}
		o["forwarding_secret"] = secret
	})), func(o obj) {
		o["plugins"] = []obj{{"file_name": "Ours.jar", "sha256": hex.EncodeToString(jar[:]), "enabled": true}}
	}))

	for _, id := range []string{server, proxy} {
		files := "/instances/" + id + "/files"
		root := map[string]string{server: "/data/", proxy: "/server/"}[id]
		list := func(dir string) string {
			t.Helper()
			out := ""
			for _, x := range a.call(200, "GET", files+strings.TrimSuffix("?path="+url.QueryEscape(dir), "?path="), nil)["items"].([]any) {
				e := x.(obj)
				out += fmt.Sprint(" ", e["name"], ":", e["type"], ":", e["access"], ":", e["managed_by"], " ")
			}
			return out
		}
		at := func(p string) string {
			if p == "" {
				return files + "/content"
			}
			return files + "/content?path=" + url.QueryEscape(p)
		}
		send := func(status int, p, more string, body []byte) {
			t.Helper()
			a.call(status, "PUT", at(p)+fmt.Sprintf("&size_bytes=%d", len(body))+more, body)
		}
		get := func(p string) string {
			t.Helper()
			r, err := a.try("GET", at(p), nil)
			must(t, err)
			if r.status != 200 {
				t.Fatalf("download of %q: %d %s", p, r.status, r.body)
			}
			return string(r.body)
		}

		// Up and down again, small and too large to be looked at as text.
		large := bytes.Repeat([]byte("0123456789abcdef"), 3<<16)
		send(204, "my files/deep/large.bin", "", large)
		send(204, "my files/ünï.txt", "", []byte("key: <managed by CraftMatrix>"))
		send(204, "my files/empty", "", nil)
		if got := get("my files/deep/large.bin"); got != string(large) {
			t.Errorf("a file of %d bytes came back with %d", len(large), len(got))
		}
		if got := a.exec(id, "cat", root+"my files/ünï.txt"); got != "key: "+secret {
			t.Errorf("the secret was not put back: %q", got)
		}
		if got := get("my files/ünï.txt"); got != "key: <managed by CraftMatrix>" {
			t.Errorf("the secret left the host: %q", got)
		}
		if got := a.exec(id, "stat", "-c", "%u %a", root+"my files/deep", root+"my files/deep/large.bin"); got != "1000 755\n1000 640" {
			t.Errorf("owner and mode: %q", got)
		}
		send(409, "my files/empty", "", []byte("x"))
		send(204, "my files/empty", "&replace=true", []byte("x"))
		a.call(400, "PUT", at("short")+"&size_bytes=5", []byte("four"))
		a.call(400, "PUT", at("long")+"&size_bytes=3", []byte("four"))
		a.call(400, "PUT", at("long")+fmt.Sprintf("&size_bytes=%d", len(large)-1), large)
		if top := a.exec(id, "ls", "-A", root); strings.Contains(top, "craftmatrix-upload") || strings.Contains(top, "short") || strings.Contains(top, "long") {
			t.Error("a broken upload left something behind:", top)
		}

		// Folders are .zip files, without what must stay.
		a.exec(id, "ln", "-s", "/etc/hostname", root+"my files/link")
		want(t, "list", list("my files"), " deep:folder:full:<nil> ", " link:link:full:<nil> ", " empty:file:full:<nil> ")
		all := get("")
		z, err := zip.NewReader(strings.NewReader(all), int64(len(all)))
		must(t, err)
		names := ""
		for _, f := range z.File {
			names += " " + f.Name + " "
			r, err := f.Open()
			must(t, err)
			b, err := io.ReadAll(r)
			must(t, err)
			if strings.Contains(string(b), secret) {
				t.Errorf("%s in the .zip file holds the secret", f.Name)
			}
		}
		want(t, "zip", names, " my files/deep/large.bin ", " my files/empty ")
		for _, n := range []string{"link", "forwarding.secret", ".rcon-cli"} {
			if strings.Contains(names, n) {
				t.Errorf("the .zip file has %s: %s", n, names)
			}
		}

		// The archive goes back in as a new folder.
		send(204, "all.mcworld", "", []byte(all))
		unzip := func(status int, from, to string) obj {
			t.Helper()
			return a.call(status, "POST", files+"/unzip", obj{"path": from, "to": to})
		}
		unzip(204, "all.mcworld", "worlds/Castle")
		if got := file(t, id, root+"worlds/Castle/my files/deep/large.bin"); got != string(large) {
			t.Errorf("an unzipped file has %d bytes, want %d", len(got), len(large))
		}
		if got := a.exec(id, "stat", "-c", "%u %a", root+"worlds/Castle", root+"worlds/Castle/my files/deep/large.bin"); got != "1000 755\n1000 640" {
			t.Errorf("owner and mode after unzipping: %q", got)
		}
		unzip(409, "all.mcworld", "worlds/Castle")
		if e := unzip(409, "my files/deep/large.bin", "x"); e["code"] != "archive_invalid" {
			t.Error("not an archive:", e)
		}
		unzip(404, "none.zip", "x")
		for _, p := range []string{"..", "forwarding.secret", "my files/link/x"} {
			unzip(403, "all.mcworld", p)
		}
		unzip(403, "forwarding.secret", "x")
		if top := a.exec(id, "ls", "-A", root); strings.Contains(top, "craftmatrix-upload") {
			t.Error("unzipping left something behind:", top)
		}
		a.call(204, "POST", files, obj{"changes": []obj{{"action": "delete", "path": "worlds"}, {"action": "delete", "path": "all.mcworld"}}})

		// Links and paths out of the volume lead nowhere.
		a.call(403, "GET", at("my files/link"), nil)
		send(403, "my files/link", "&replace=true", []byte("x"))
		for _, p := range []string{"..", "/etc", "my files/../..", "forwarding.secret"} {
			a.call(403, "GET", at(p), nil)
			send(403, p, "&replace=true", []byte("x"))
		}
		a.call(404, "GET", at("none"), nil)
		a.call(404, "GET", files+"?path=none", nil)
		a.call(403, "GET", files+"?path=..", nil)

		change := func(status int, c ...obj) { t.Helper(); a.call(status, "POST", files, obj{"changes": c}) }
		change(204, obj{"action": "create_folder", "path": "new/folder"}, obj{"action": "move", "path": "my files/empty", "to": "new/folder/x.txt"})
		change(409, obj{"action": "move", "path": "my files/deep", "to": "new/folder"})
		change(400, obj{"action": "move", "path": "new", "to": "new/folder/inside"})
		change(404, obj{"action": "delete", "path": "none"})
		if got := file(t, id, root+"new/folder/x.txt"); got != "x" {
			t.Errorf("moved file: %q", got)
		}

		// A text can be saved at once, and keeps the version before it.
		text := "/instances/" + id + "/config-files/content?path=" + url.QueryEscape("new/folder/x.txt")
		cur := a.call(200, "GET", text, nil)
		a.call(409, "PUT", text, obj{"based_on": "x", "content": "y", "when": "now"})
		a.call(200, "PUT", text, obj{"based_on": cur["sha256"], "content": "y", "when": "now"})
		if got := file(t, id, root+"new/folder/x.txt"); got != "y" {
			t.Errorf("saved text: %q", got)
		}
		change(204, obj{"action": "move", "path": "new", "to": "newer"})
		if got := a.call(200, "GET", strings.Replace(text, "new", "newer", 1)+"&version=previous", nil)["content"]; got != "x" {
			t.Errorf("the previous version did not move along: %q", got)
		}
		change(204, obj{"action": "delete", "path": "my files"}, obj{"action": "delete", "path": "newer"})
		if top := list(""); strings.Contains(top, "my files") || strings.Contains(top, "newer") {
			t.Error("still there:", top)
		}
		a.wantState(id, "running", "running")
	}

	// What the platform manages.
	files := "/instances/" + server + "/files"
	a.exec(server, "sh", "-c", "echo '[]' > whitelist.json")
	top := fmt.Sprint(a.call(200, "GET", files, nil))
	want(t, "top folder", top, "managed_by:settings", "managed_by:players", "name:server.properties")
	want(t, "plugins", fmt.Sprint(a.call(200, "GET", files+"?path=plugins", nil)), "access:read managed_by:plugins")
	for _, p := range []string{"plugins", "plugins/Ours.jar", "config", "config/paper-global.yml", "server.properties"} {
		a.call(403, "POST", files, obj{"changes": []obj{{"action": "delete", "path": p}}})
	}
	forwarding := "/instances/" + server + "/config-files/content?path=config/paper-global.yml"
	cur := a.call(200, "GET", forwarding, nil)
	a.call(403, "PUT", forwarding, obj{"based_on": cur["sha256"], "content": "x: 1", "when": "now"})
	a.call(200, "PUT", forwarding, obj{"based_on": cur["sha256"], "content": cur["content"], "when": "restart"})
	want(t, "proxy", fmt.Sprint(a.call(200, "GET", "/instances/"+proxy+"/files", nil)), "name:velocity.toml")
}

func TestPlugins(t *testing.T) {
	a := start(t)
	id := newID(31)
	wipe(t, id)
	store := func(text string) string {
		h := sha256.Sum256([]byte(text))
		sum := hex.EncodeToString(h[:])
		a.call(204, "PUT", "/plugin-files/"+sum, []byte(text))
		return sum
	}
	jar := func(name, sum string, on bool) obj { return obj{"file_name": name, "sha256": sum, "enabled": on} }
	rev := 0
	sync := func(restart bool, list ...obj) obj {
		rev++
		return obj{"action": "sync_plugins", "instance_id": id, "revision": rev, "plugins": append([]obj{}, list...), "restart": restart, "warning_seconds": 0}
	}
	one, two := store("one"), store("two")
	a.call(400, "PUT", "/plugin-files/"+one[:63]+"0", []byte("one"))
	a.ok(with(deploy(id, spec(id, a.port+1)), func(o obj) { o["plugins"] = []obj{jar("Forward.jar", one, true)} }))
	in := func(name, text string) {
		t.Helper()
		if got := file(t, id, "/data/plugins/"+name); got != text {
			t.Errorf("%s contains %q, want %q", name, got, text)
		}
	}
	in("Forward.jar", "one")
	a.exec(id, "sh", "-c", "echo mine > plugins/Mine.jar")

	a.fails("plugin_file_missing", sync(false, jar("A.jar", strings.Repeat("0", 64), true)))
	a.fails("plugin_file_conflict", sync(false, jar("Mine.jar", one, true)))
	// Staged only.
	a.wantSteps(a.ok(sync(false, jar("Forward.jar", two, true), jar("Off.jar", one, false))), "check_files")
	in("Forward.jar", "one")
	o := a.ok(obj{"action": "restart", "instance_id": id, "warning_seconds": 0})
	a.wantSteps(o, "warn_players save_world stop write_plugins start health_check")
	in("Forward.jar", "two")
	in("Off.jar.disabled", "one")
	if a.instance(id)["plugins_revision"] != float64(rev) || o["result"].(obj)["plugins_revision"] != float64(rev) {
		t.Error("revision", a.instance(id)["plugins_revision"], o["result"])
	}
	want(t, "plugin files", fmt.Sprint(a.call(200, "GET", "/instances/"+id+"/plugin-files", nil)),
		"map[file_name:Forward.jar managed:true]", "map[file_name:Mine.jar managed:false]", "map[file_name:Off.jar managed:true]")

	good := rev
	a.fails("config_rolled_back", sync(true, jar("bad.jar", two, true)))
	a.wantState(id, "running", "running")
	in("Forward.jar", "two")
	in("Off.jar.disabled", "one")
	in("bad.jar", "")
	in("Mine.jar", "mine\n")
	if a.instance(id)["plugins_revision"] != float64(good) {
		t.Error("revision after rollback", a.instance(id)["plugins_revision"])
	}
	a.wantSteps(a.ok(obj{"action": "restart", "instance_id": id, "warning_seconds": 0}), "warn_players save_world stop start health_check")

	a.ok(obj{"action": "stop", "instance_id": id, "warning_seconds": 0})
	a.wantSteps(a.ok(sync(true, jar("Off.jar", one, true))), "check_files write_plugins")
	in("Off.jar", "one")
	in("Off.jar.disabled", "")
	in("Forward.jar", "")
	a.wantState(id, "stopped", "stopped")

	// A start with a waiting change that the server cannot take.
	a.ok(obj{"action": "start", "instance_id": id})
	good = rev
	a.ok(sync(false, jar("Off.jar", one, true), jar("bad.jar", two, true)))
	a.ok(obj{"action": "stop", "instance_id": id, "warning_seconds": 0})
	start := obj{"action": "start", "instance_id": id}
	a.wantSteps(a.fails("config_rolled_back", start), "write_plugins start health_check")
	a.wantState(id, "running", "running")
	in("Off.jar", "one")
	in("bad.jar", "")
	if a.instance(id)["plugins_revision"] != float64(good) {
		t.Error("revision after rollback", a.instance(id)["plugins_revision"])
	}
}

func TestProxy(t *testing.T) {
	a := start(t)
	proxy, server := newID(41), newID(42)
	wipe(t, proxy, server)
	engineCall(t, "DELETE", "/networks/cm-test-net", nil)
	t.Cleanup(func() { engineCall(t, "DELETE", "/networks/cm-test-net", nil) })
	ps := obj{"name": "proxy", "kind": "proxy", "software": "velocity", "minecraft_version": nil, "image": "localhost/cm-test-proxy", "memory_mb": 512,
		"cpu_limit": nil, "stop_timeout_seconds": 30, "volume_name": "cm-test-" + proxy, "forwarding_secret": secret,
		"settings": obj{"motd": "§aHi §lthere", "max_players": 77}, "network": obj{"bind": "public", "host_port": a.port + 1, "proxy_network": "cm-test-net"}}
	a.ok(deploy(proxy, ps)) // Velocity does not start with color codes, so they must be tags by then
	if p := a.instance(proxy)["players"].(obj); p["max"] != 77.0 {
		t.Error("players", p)
	}
	behind := with(spec(server, 0), func(o obj) {
		o["network"] = obj{"bind": "none", "host_port": nil, "proxy_network": "cm-test-net"}
		o["forwarding_secret"] = secret
	})
	a.ok(deploy(server, behind))
	want(t, "server.properties", file(t, server, "/data/server.properties"), "online-mode=false")
	want(t, "paper-global.yml", file(t, server, "/data/config/paper-global.yml"), "enabled: true", secret)
	text := a.call(200, "GET", "/instances/"+server+"/config-files/content?path=config/paper-global.yml", nil)
	if strings.Contains(fmt.Sprint(text), secret) {
		t.Error("the secret left the host")
	}
	// An Admin edits the file. The platform's own values must survive.
	edited := strings.Replace(text["content"].(string), "enabled: true", "enabled: false", 1) + "other: 5\n"
	a.call(200, "PUT", "/instances/"+server+"/config-files/content?path=config/paper-global.yml", obj{"based_on": text["sha256"], "content": edited})
	a.ok(obj{"action": "restart", "instance_id": server, "warning_seconds": 0})
	want(t, "paper-global.yml", file(t, server, "/data/config/paper-global.yml"), "enabled: true", secret, "other: 5")

	list := func(rev int, alias string) obj {
		return obj{"action": "configure_proxy", "instance_id": proxy, "revision": rev, "forwarding_secret": secret,
			"backends": []obj{{"alias": "second.one", "address": "10.255.0.1", "port": 25565, "default_order": 2, "outside": true},
				{"alias": alias, "address": "cm-" + server, "port": 25565, "default_order": 1}},
			"forced_hosts": []obj{{"domain": "a.example.com", "aliases": []string{alias}}}}
	}
	o := a.ok(list(1, "lob by"))
	a.wantSteps(o, "write_config stop start health_check")
	if o["result"].(obj)["applied_revision"] != 1.0 {
		t.Error("result", o["result"])
	}
	want(t, "velocity.toml", file(t, proxy, "/server/velocity.toml"), `"lob by" = "cm-`+server+`:25565"`, `"second.one" = "10.255.0.1:25565"`,
		`try = ["lob by", "second.one"]`, `"a.example.com" = ["lob by"]`, `player-info-forwarding-mode = "modern"`)
	if got := a.instance(proxy)["outside_servers"].([]any); len(got) != 1 || got[0].(obj)["online"] != false {
		t.Error("outside servers", got)
	}
	a.call(400, "PUT", "/operations/"+newID(93), with(list(2, "x"), func(o obj) { o["forced_hosts"].([]any)[0].(obj)["aliases"] = []string{"unknown"} }))
	// Velocity itself refuses this address, so the old list must come back.
	o = a.fails("config_rolled_back", with(list(2, "x"), func(o obj) { o["backends"].([]any)[0].(obj)["address"] = "bad address"[:3] + ":::1" }))
	t.Log(o["error"].(obj)["message"])
	a.wantState(proxy, "running", "running")
	want(t, "velocity.toml", file(t, proxy, "/server/velocity.toml"), `"lob by"`)

	// Leaving the proxy turns account checks on again.
	a.ok(obj{"action": "configure_instance", "instance_id": server, "spec": spec(server, a.port+2), "start": true, "warning_seconds": 0})
	want(t, "server.properties", file(t, server, "/data/server.properties"), "online-mode=true")
	want(t, "paper-global.yml", file(t, server, "/data/config/paper-global.yml"), "enabled: false")

	a.ok(obj{"action": "stop", "instance_id": proxy, "warning_seconds": 0})
	time.Sleep(2 * time.Second)
	a.wantState(proxy, "stopped", "stopped")
	a.wantSteps(a.ok(list(3, "lobby")), "write_config (stop) (start) (health_check)")
	a.wantState(proxy, "stopped", "stopped")
	a.ok(obj{"action": "start", "instance_id": proxy})
	a.ok(obj{"action": "remove", "instance_id": proxy, "warning_seconds": 0})
	if engineCall(t, "GET", "/networks/cm-test-net", nil) != 404 {
		t.Error("the unused proxy network was not removed")
	}
}

func TestImport(t *testing.T) {
	a := start(t)
	id, upload := newID(81), newID(82)
	wipe(t, id)
	var level bytes.Buffer // the smallest level.dat
	z := gzip.NewWriter(&level)
	z.Write([]byte("\x0a\x00\x00\x0a\x00\x04Data\x08\x00\x09LevelName\x00\x05World\x00\x00"))
	must(t, z.Close())
	old := filepath.Join(a.dir, "import", "old-server")
	for name, text := range map[string]string{"server.properties": "level-name=survival\nmotd=Old\nonline-mode=false\nrcon.password=leaked\nmax-players=33\nserver-port=1234\n",
		"survival/level.dat": level.String(), "survival/region/r.0.0.mca": "", "plugins/Old/config.yml": "a: 1\n"} {
		p := filepath.Join(old, name)
		must(t, os.MkdirAll(filepath.Dir(p), 0o755))
		must(t, os.WriteFile(p, []byte(text), 0o644))
	}
	a.call(201, "PUT", "/uploads/"+upload, obj{"content": "server", "folder_item": "old-server"})
	eventually(t, 20*time.Second, func() error {
		if u := a.call(200, "GET", "/uploads/"+upload, nil); u["state"] != "ready" {
			return fmt.Errorf("%v", u)
		}
		return nil
	})
	s := with(spec(id, a.port+1), func(o obj) { o["settings"] = obj{} })
	o := a.ok(obj{"action": "import", "instance_id": id, "spec": s, "upload_id": upload, "world": "survival", "eula_accepted": true})
	a.wantSteps(o, "pull_image create_volume unpack write_config create_container start health_check")
	props := file(t, id, "/data/server.properties")
	want(t, "server.properties", props, "level-name=survival", "max-players=33", "online-mode=true", "server-port=25565", "motd=Old")
	if strings.Contains(props, "leaked") {
		t.Error("the old RCON password is still in use")
	}
	if file(t, id, "/data/plugins/Old/config.yml") != "a: 1\n" || file(t, id, "/data/survival/level.dat") != strings.TrimRight(level.String(), "\x00") {
		t.Error("files are missing")
	}
	a.call(404, "GET", "/uploads/"+upload, nil)
	a.ok(obj{"action": "restart", "instance_id": id, "warning_seconds": 0})
	want(t, "server.properties", file(t, id, "/data/server.properties"), "level-name=survival")

	// A downloaded backup can be imported, on this host or another.
	a.ok(obj{"action": "backup", "instance_id": id, "backup_id": newID(83)})
	r, err := a.try("GET", "/backups/"+newID(83)+"/content", nil)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(a.dir, "import", "backup.tar.gz"), r.body, 0o644))
	a.call(201, "PUT", "/uploads/"+upload, obj{"content": "server", "folder_item": "backup.tar.gz"})
	eventually(t, 20*time.Second, func() error {
		if u := a.call(200, "GET", "/uploads/"+upload, nil); u["state"] != "ready" {
			return fmt.Errorf("%v", u)
		}
		return nil
	})
}

func TestReplaceWorld(t *testing.T) {
	a := start(t)
	id, upload := newID(84), newID(85)
	wipe(t, id)
	var level bytes.Buffer
	z := gzip.NewWriter(&level)
	z.Write([]byte("\x0a\x00\x00\x0a\x00\x04Data\x08\x00\x09LevelName\x00\x05World\x00\x00"))
	must(t, z.Close())
	send := func(files map[string]string) {
		t.Helper()
		dir := filepath.Join(a.dir, "import", "map")
		must(t, os.RemoveAll(dir))
		for name, text := range files {
			p := filepath.Join(dir, name)
			must(t, os.MkdirAll(filepath.Dir(p), 0o755))
			must(t, os.WriteFile(p, []byte(text), 0o644))
		}
		a.call(204, "DELETE", "/uploads/"+upload, nil)
		a.call(201, "PUT", "/uploads/"+upload, obj{"content": "world", "folder_item": "map"})
		eventually(t, 20*time.Second, func() error {
			if u := a.call(200, "GET", "/uploads/"+upload, nil); u["state"] != "ready" {
				return fmt.Errorf("%v", u)
			}
			return nil
		})
	}
	replace := func(world string) obj {
		return obj{"action": "replace_world", "instance_id": id, "upload_id": upload, "world": world, "warning_seconds": 0}
	}
	is := func(path, text string) {
		t.Helper()
		if got := file(t, id, "/data/"+path); got != text {
			t.Errorf("%s contains %q, want %q", path, got, text)
		}
	}
	const all = "unpack warn_players save_world stop replace_world start health_check"

	a.ok(deploy(id, spec(id, a.port+1)))
	a.exec(id, "sh", "-c", "mkdir -p world/region world_nether plugins && echo old > world/region/r.mca && echo old > world_nether/n && echo mine > plugins/mine.txt")
	send(map[string]string{"Castle/level.dat": level.String(), "Castle/region/r.mca": "castle\n", "Castle/datapacks/story.zip": "z", "readme.txt": "hi"})
	a.wantSteps(a.ok(replace("Castle")), all)
	a.wantState(id, "running", "running")
	is("world/region/r.mca", "castle\n")
	is("world/datapacks/story.zip", "z")
	is("world_nether/n", "")
	is("plugins/mine.txt", "mine\n")
	want(t, "server.properties", file(t, id, "/data/server.properties"), "server-port=25565")
	for _, check := range []string{"test ! -e .craftmatrix-restore", "test ! -e readme.txt", "test ! -e Castle", "stat -c %u:%a world | grep 1000:755"} {
		a.exec(id, "sh", "-c", check)
	}
	a.call(404, "GET", "/uploads/"+upload, nil) // used up

	// Without the upload, the server is not even stopped.
	before := a.logs(id)
	a.wantSteps(a.fails("archive_invalid", replace("Castle")), "unpack (warn_players) (save_world) (stop) (replace_world) (start) (health_check)")
	if strings.Contains(strings.TrimPrefix(a.logs(id), before), "command: stop") {
		t.Error("the server was stopped for a world that is not there")
	}

	// The server cannot start afterwards, so the world from before returns and
	// the upload can be used again.
	send(map[string]string{"Tower/level.dat": level.String(), "Tower/region/r.mca": "tower\n", "Tower/stub-no-start": ""})
	a.fails("config_rolled_back", replace("Tower"))
	a.wantState(id, "running", "running")
	is("world/region/r.mca", "castle\n")
	a.call(200, "GET", "/uploads/"+upload, nil)

	// The agent dies in the middle.
	job := a.begin(replace("Tower"))
	eventually(t, 3*time.Minute, func() error {
		if !strings.Contains(fmt.Sprint(a.call(200, "GET", "/operations/"+job, nil)), "name:replace_world state:succeeded") {
			return errors.New("not there yet")
		}
		return nil
	})
	a.crash()
	eventually(t, 3*time.Minute, func() error {
		if i := a.instance(id); i["state"] != "running" {
			return fmt.Errorf("state %v", i["state"])
		}
		return nil
	})
	is("world/region/r.mca", "castle\n")
	a.exec(id, "test", "!", "-e", ".craftmatrix-restore")

	// A stopped server stays stopped.
	a.ok(obj{"action": "stop", "instance_id": id, "warning_seconds": 0})
	send(map[string]string{"level.dat": level.String(), "region/r.mca": "plain\n"})
	a.wantSteps(a.ok(with(replace(""), func(o obj) { o["world"] = nil })), "unpack (warn_players) (save_world) (stop) replace_world (start) (health_check)")
	a.wantState(id, "stopped", "stopped")
	is("world/region/r.mca", "plain\n")
}

func TestUpdateModpack(t *testing.T) {
	a := start(t)
	id := newID(36)
	wipe(t, id)
	pack := func(files map[string]string) string {
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		w := tar.NewWriter(z)
		for name, text := range files {
			must(t, w.WriteHeader(&tar.Header{Name: name, Size: int64(len(text)), Mode: 0o644}))
			io.WriteString(w, text)
		}
		must(t, w.Close())
		must(t, z.Close())
		h := sha256.Sum256(b.Bytes())
		sum := hex.EncodeToString(h[:])
		a.call(204, "PUT", "/pack-files/"+sum, b.Bytes())
		return sum
	}
	s := with(spec(id, a.port+1), func(o obj) { o["software"] = "fabric" })
	first := pack(map[string]string{"config/same.toml": "same", "config/mine.toml": "1", "config/theirs.toml": "1", "config/gone.toml": "1", "config/kept.toml": "1"})
	second := pack(map[string]string{"config/same.toml": "same", "config/mine.toml": "2", "config/theirs.toml": "2", "config/new.toml": "2", "config/kept.toml": "1"})
	o := a.ok(with(deploy(id, s), func(o obj) { o["pack_files"] = first }))
	a.wantSteps(o, "pull_image create_volume unpack write_config create_container start health_check")
	a.exec(id, "sh", "-c", "echo -n edited > config/mine.toml; echo -n edited > config/kept.toml")
	all := func() string {
		return a.exec(id, "sh", "-c", "cd config && for f in same mine theirs gone new kept; do echo -n \"$f=$(cat $f.toml 2>/dev/null) \"; done")
	}
	const before, after = "same=same mine=edited theirs=1 gone=1 new= kept=edited", "same=same mine=2 theirs=2 gone= new=2 kept=edited"
	want(t, "before", all(), before)
	update := func(change func(obj)) obj {
		return obj{"action": "configure_instance", "instance_id": id, "spec": with(s, change), "start": true, "warning_seconds": 0, "pack_files": second}
	}
	// A server that does not start gets every file back.
	a.fails("config_rolled_back", update(func(o obj) { o["settings"].(obj)["properties"] = obj{"stub-fail": "true"} }))
	a.wantState(id, "running", "running")
	want(t, "after a failure", all(), before)
	if left := a.exec(id, "sh", "-c", "ls -d before-modpack-update/* .craftmatrix-restore 2>/dev/null; true"); strings.TrimSpace(left) != "" {
		t.Error("left over:", left)
	}

	o = a.ok(update(func(obj) {}))
	a.wantSteps(o, "warn_players save_world stop update_files write_config create_container start health_check")
	want(t, "message", fmt.Sprint(o["steps"]), "before-modpack-update/")
	want(t, "after", all(), after)
	want(t, "the edited file", a.exec(id, "sh", "-c", "cat before-modpack-update/*/config/mine.toml"), "edited")
	// The same once more changes nothing, and a proxy has no modpack.
	a.ok(update(func(obj) {}))
	want(t, "again", all(), after)
}
