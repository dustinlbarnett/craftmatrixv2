package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"craftmatrix/pkg/enroll"
)

// TestInstaller runs the real install command on a clean host. The host is a
// container that boots systemd, so it needs Docker and is not a full
// replacement for a real host. See README.md.
//
//	CM_TEST_HOST_IMAGE  an image that boots systemd, from testdata/hosts/build.sh
//	CM_TEST_HOST_ENGINE docker or podman, which the installer must set up
//	CM_TEST_APT_PROXY   optional proxy for packages, as http://address:port

type testHost struct {
	t      *testing.T
	name   string
	engine string
}

func docker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func (h testHost) try(stdin, script string) (string, error) {
	c := exec.Command("docker", "exec", "-i", h.name, "sh", "-c", script)
	c.Stdin = strings.NewReader(stdin)
	out, err := c.CombinedOutput()
	return string(out), err
}

func (h testHost) sh(script string) string {
	h.t.Helper()
	out, err := h.try("", script)
	if err != nil {
		h.t.Fatalf("%s: %v\n%s", script, err, out)
	}
	return strings.TrimSpace(out)
}

// cli runs the engine's command line as the user that owns the containers.
func (h testHost) cli(args string) string {
	h.t.Helper()
	if h.engine == "docker" {
		return h.sh("docker " + args)
	}
	return h.sh(`cd / && runuser -u craftmatrix -- env HOME=/var/lib/craftmatrix XDG_RUNTIME_DIR=/run/user/$(id -u craftmatrix) podman ` + args)
}

func (h testHost) boot() {
	h.t.Helper()
	eventually(h.t, time.Minute, func() error {
		out, _ := h.try("", "systemctl is-system-running")
		if s := strings.TrimSpace(out); s != "running" && s != "degraded" {
			return errors.New("systemd is " + s)
		}
		return nil
	})
}

func TestInstaller(t *testing.T) {
	image, engine := os.Getenv("CM_TEST_HOST_IMAGE"), os.Getenv("CM_TEST_HOST_ENGINE")
	if image == "" {
		t.Skip("CM_TEST_HOST_IMAGE is not set")
	}
	// The control plane's downloads.
	dist := t.TempDir()
	if out, err := exec.Command("installer/build.sh", "1.2.3", dist).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	script, err := os.ReadFile(filepath.Join(dist, "install.sh"))
	must(t, err)
	sum := sha256.Sum256(script)
	broken := false
	files := http.StripPrefix("/api/v1/install/", http.FileServer(http.Dir(dist)))
	l, err := net.Listen("tcp", ":0")
	must(t, err)
	web := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken && !strings.HasSuffix(r.URL.Path, ".sh") {
			w.Write([]byte("#!/bin/sh\ntouch /hacked\n"))
			return
		}
		files.ServeHTTP(w, r)
	}))
	web.Listener = l
	web.Start()
	defer web.Close()

	// Two networks: hosts share the private one, and the other is the internet.
	h := testHost{t, fmt.Sprintf("cm-host-%d", os.Getpid()), engine}
	private := h.name + "-private"
	prefix := fmt.Sprintf("10.99.%d", os.Getpid()%250)
	drop := func() {
		exec.Command("docker", "rm", "-fv", h.name).Run()
		exec.Command("docker", "network", "rm", private).Run()
	}
	drop()
	if os.Getenv("CM_TEST_KEEP") == "" {
		t.Cleanup(drop)
	}
	docker(t, "network", "create", "--subnet", prefix+".0/24", private)
	docker(t, "create", "--name", h.name, "--privileged", "--cgroupns=private", "--tmpfs", "/run", "--tmpfs", "/tmp:exec", "-e", "CM_ADDRESS="+prefix+".20/24",
		"-v", "/var/lib/docker", "-v", "/var/lib/containerd", "-v", "/var/lib/craftmatrix", image)
	docker(t, "network", "connect", "--ip", prefix+".10", private, h.name)
	docker(t, "start", h.name)
	h.boot()
	gateway := docker(t, "network", "inspect", "-f", "{{(index .IPAM.Config 0).Gateway}}", "bridge")
	if p := os.Getenv("CM_TEST_APT_PROXY"); p != "" {
		h.sh(`if [ -d /etc/apt ]; then echo 'Acquire::http::Proxy "` + p + `"; Acquire::https::Proxy "` + p + `";' > /etc/apt/apt.conf.d/99proxy; else echo 'proxy=` + p + `' >> /etc/dnf/dnf.conf; fi`)
	}
	from := fmt.Sprintf("http://%s:%d", gateway, l.Addr().(*net.TCPAddr).Port)
	ca := "" // of the control plane, once there is one
	command := func(more string) string {
		if ca != "" {
			more += " --control-plane-ca " + ca
		}
		return fmt.Sprintf(`cd /root && curl -fsSLO %s/api/v1/install/install.sh && echo "%s  install.sh" | sha256sum -c && sh install.sh --from %s --network shared --subnet %s.0/24 --address %s.20 %s`,
			from, hex.EncodeToString(sum[:]), from, prefix, prefix, more)
	}

	// A changed program is not run, and a refused question changes nothing.
	broken = true
	if out, err := h.try("", command("--yes")); err == nil || !strings.Contains(out, "is not the one that belongs to this installer") {
		t.Fatalf("a changed download was accepted: %v\n%s", err, out)
	}
	broken = false
	if out, err := h.try("", command("--engine "+engine)); err == nil || !strings.Contains(out, "Add --yes") {
		t.Fatalf("without a terminal: %v\n%s", err, out)
	}
	h.sh("test ! -e /hacked && test ! -e /etc/craftmatrix && ! id craftmatrix")

	address := func() string {
		return docker(t, "inspect", "-f", "{{.NetworkSettings.Networks.bridge.IPAddress}}", h.name)
	}
	a := &agent{t: t, host: address(), port: 9443}
	token := a.controlPlane()
	enrolled := make(chan error, 1)
	go func() {
		for end := time.Now().Add(6 * time.Minute); ; time.Sleep(time.Second) {
			_, err := enroll.Enroll(context.Background(), a.ca, a.client, a.addr(), token, func([]byte, string) error { return nil })
			if err == nil || time.Now().After(end) {
				enrolled <- err
				return
			}
		}
	}()
	begin := time.Now()
	out, err := h.try(token.String()+"\n", command("--yes --engine "+engine))
	t.Logf("installed in %s:\n%s", time.Since(begin).Round(time.Second), out)
	if err != nil {
		t.Fatal(err)
	}
	must(t, <-enrolled)
	want(t, "installer output", out, "Connected.")
	if strings.Contains(out, token.String()) {
		t.Error("the installer shows the token")
	}

	status := a.call(200, "GET", "/status", nil)
	eventually(t, 30*time.Second, func() error { // the checks run in the background
		status = a.call(200, "GET", "/status", nil)
		if len(status["checks"].([]any)) < 5 {
			return errors.New("no checks yet")
		}
		return nil
	})
	for _, c := range status["checks"].([]any) {
		c := c.(obj)
		t.Logf("check %v: %v %v", c["name"], c["result"], c["message"])
		if c["result"] == "fail" {
			t.Errorf("the check %v fails: %v", c["name"], c["message"])
		}
	}
	want(t, "status", fmt.Sprint(status), "1.2.3", engine)

	// A server on a public port, and one for a proxy on another host.
	load := "docker load"
	if engine == "podman" {
		load = "cd / && runuser -u craftmatrix -- env HOME=/var/lib/craftmatrix XDG_RUNTIME_DIR=/run/user/$(id -u craftmatrix) podman load"
	}
	pipe := exec.Command("sh", "-c", `docker save localhost/cm-test-stub | docker exec -i "$0" sh -c "$1"`, h.name, load)
	if out, err := pipe.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	one, two := newID(51), newID(52)
	a.ok(deploy(one, spec(one, 25565)))
	a.ok(deploy(two, with(spec(two, 25600), func(o obj) {
		o["network"].(obj)["bind"] = "private"
		o["forwarding_secret"] = secret
	})))

	// The port must be open from the private network and closed from outside,
	// also for someone who sends packets for the private address to this host.
	reach := func(network, address, route string) error {
		out, err := exec.Command("docker", "run", "--rm", "--privileged", "--network", network, "--entrypoint", "bash", image, "-c",
			route+fmt.Sprintf(" timeout 4 bash -c '</dev/tcp/%s/25600'", address)).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w %s", err, out)
		}
		return nil
	}
	inside, outside := prefix+".20", fmt.Sprintf("ip route add %s.20/32 via %s && ", prefix, a.host)
	must(t, reach(private, inside, ""))
	if reach("bridge", a.host, "") == nil {
		t.Error("the port is open on the public address")
	}
	if reach("bridge", inside, outside) == nil {
		t.Error("the port is open from outside the private network")
	}
	// Without the rule it is open, so the test above really tests the rule.
	h.sh("systemctl stop craftmatrix-net && nft delete table inet craftmatrix")
	if err := reach("bridge", inside, outside); err != nil {
		t.Error("the test cannot reach the port even without the rule, so it proves nothing:", err)
	}
	h.sh("systemctl start craftmatrix-net")
	if reach("bridge", inside, outside) == nil {
		t.Error("the rule is not back")
	}
	h.sh("nft flush ruleset; systemctl restart craftmatrix-net")
	if reach("bridge", inside, outside) == nil {
		t.Error("the rule is not back after all rules were cleared")
	}
	if engine == "docker" { // it lost its own rules just now
		h.sh("systemctl restart docker")
		eventually(t, 2*time.Minute, func() error {
			for _, id := range []string{one, two} {
				if s := a.instance(id)["state"]; s != "running" {
					return fmt.Errorf("the server is %v", s)
				}
			}
			return nil
		})
	}

	// A second run asks for nothing and leaves servers alone.
	started := func(id string) string { return h.cli("inspect -f '{{.State.StartedAt}}' cm-" + id) }
	before := started(one)
	out, err = h.try("", command("--yes"))
	t.Logf("second run:\n%s", out)
	must(t, err)
	want(t, "second run", out, "up to date")
	if started(one) != before {
		t.Error("the second run restarted a server")
	}
	a.call(200, "GET", "/status", nil)

	// Updates from the console: none before the installer knows whom to trust,
	// and then a good one, one that does not begin and one that does not run.
	send := func(want int, version string, program []byte) (id string) {
		t.Helper()
		id = newID(int(time.Now().UnixNano() % 1e9))
		sum := sha256.Sum256(program)
		q, err := a.ca.SignRelease(enroll.Release{ID: id, Version: version, Arch: runtime.GOARCH, SHA256: hex.EncodeToString(sum[:]), IssuedAt: time.Now().Unix()})
		must(t, err)
		a.call(want, "PUT", "/agent?"+q.Encode(), program)
		return id
	}
	ends := func(id, state, version string) (message string) {
		t.Helper()
		eventually(t, 2*time.Minute, func() error {
			r, err := a.try("GET", "/status", nil)
			if err != nil {
				return err
			}
			status = r.json()
			update, _ := status["update"].(obj) // null while the root helper restarts
			last, _ := update["last"].(obj)
			if last["id"] != id || last["state"] != state || status["agent_version"] != version {
				return fmt.Errorf("version %v, %v", status["agent_version"], last)
			}
			message, _ = last["message"].(string)
			return nil
		})
		return message
	}
	if u := a.call(200, "GET", "/status", nil)["update"]; u != nil {
		t.Errorf("updates work without a known control plane: %v", u)
	}
	send(409, "1.2.4", []byte("x"))
	ca = enroll.Fingerprint(a.ca.Cert)
	h.sh(command("--yes"))
	newer := t.TempDir()
	if out, err := exec.Command("installer/build.sh", "1.2.4", newer).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	program, err := os.ReadFile(filepath.Join(newer, "craftmatrix-agent-linux-"+runtime.GOARCH))
	must(t, err)
	begin = time.Now()
	ends(send(202, "1.2.4", program), "succeeded", "1.2.4")
	t.Logf("updated in %s", time.Since(begin).Round(time.Second))
	want(t, "an update that does not begin", ends(send(202, "1.2.5", []byte("#!/bin/sh\necho 'Error: wrong moon' >&2\nexit 1\n")), "failed", "1.2.4"),
		"before it changed the agent. wrong moon")
	broken5 := "#!/bin/sh\ncp --remove-destination \"$0\" /usr/local/bin/craftmatrix-agent\nsystemctl stop craftmatrix-agent\nrm /etc/systemd/system/craftmatrix-net.service\necho 'Error: no luck'\nexit 1\n"
	want(t, "an update that does not run", ends(send(202, "1.2.5", []byte(broken5)), "failed", "1.2.4"), "so version 1.2.4 runs again. no luck")
	h.sh("systemctl is-active craftmatrix-net craftmatrix-agent && test ! -e /usr/local/bin/craftmatrix-agent.new && test ! -e /var/lib/craftmatrix-net/update/agent")
	if started(one) != before {
		t.Error("an update restarted a server")
	}
	a.ok(obj{"action": "restart", "instance_id": one, "warning_seconds": 0})

	// Restarting the host stops servers cleanly and starts them again.
	docker(t, "stop", "-t", "120", h.name)
	docker(t, "start", h.name)
	h.boot()
	a.host = address() // Docker may give it another one
	outside = fmt.Sprintf("ip route add %s.20/32 via %s && ", prefix, a.host)
	eventually(t, 2*time.Minute, func() error {
		r, err := a.try("GET", "/status", nil)
		if err != nil {
			return err
		}
		if n := strings.Count(string(r.body), `"state":"running"`); n != 2 {
			return fmt.Errorf("%d servers run: %s", n, r.body)
		}
		return nil
	})
	want(t, "log", h.cli("logs cm-"+one+" 2>&1"), "previous shutdown: clean")
	if reach("bridge", inside, outside) == nil {
		t.Error("the port is open from outside after a restart")
	}

	// Uninstalling keeps worlds, unless asked otherwise.
	h.sh("mkdir -p /var/lib/craftmatrix/agent/logs && touch /var/lib/craftmatrix/agent/logs/x")
	out = h.sh("craftmatrix-agent uninstall --yes")
	t.Logf("uninstall:\n%s", out)
	h.sh("test ! -e /etc/craftmatrix && test ! -e /usr/local/bin/craftmatrix-agent && ! nft list table inet craftmatrix && test \"$(ls /var/lib/craftmatrix/agent | xargs)\" = 'backups logs'")
	want(t, "volumes", h.cli("volume ls -q"), "cm-test-"+one, "cm-test-"+two)
	if s := h.cli("ps -aq"); s != "" {
		t.Error("containers are left:", s)
	}
	token = a.controlPlane()
	ca = enroll.Fingerprint(a.ca.Cert)
	go func() {
		for err := errors.New(""); err != nil; time.Sleep(time.Second) {
			_, err = enroll.Enroll(context.Background(), a.ca, a.client, a.addr(), token, func([]byte, string) error { return nil })
		}
	}()
	out, err = h.try(token.String()+"\n", command("--yes --engine "+engine))
	if err != nil {
		t.Fatalf("install again: %v\n%s", err, out)
	}
	a.ok(with(deploy(one, spec(one, 25565)), func(o obj) { o["volume"].(obj)["create"] = false }))
	want(t, "log", h.cli("logs cm-"+one+" 2>&1"), "previous shutdown: clean")
	t.Logf("uninstall with data:\n%s", h.sh("craftmatrix-agent uninstall --yes --delete-data"))
	h.sh("test ! -e /var/lib/craftmatrix/agent && ! id craftmatrix")
	if engine == "docker" {
		if s := h.cli("volume ls -q"); s != "" {
			t.Error("volumes are left:", s)
		}
	}
}
