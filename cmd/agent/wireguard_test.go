package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"craftmatrix/pkg/enroll"
)

// TestWireGuard installs the agent with WireGuard on a machine with its own
// kernel, such as a virtual machine, and restarts it. It changes that machine,
// so never use one that matters.
//
//	CM_TEST_SSH        command that logs in as root, such as "ssh -p 2222 root@127.0.0.1"
//	CM_TEST_SSH_AGENT  address and port where the machine's port 9443 is reached
//	CM_TEST_HOST_ENGINE docker or podman
//	CM_TEST_BUNDLE     craftmatrix-install-amd64.tar.gz, from installer/build.sh
func TestWireGuard(t *testing.T) {
	login, engine := strings.Fields(os.Getenv("CM_TEST_SSH")), os.Getenv("CM_TEST_HOST_ENGINE")
	if len(login) == 0 {
		t.Skip("CM_TEST_SSH is not set")
	}
	try := func(stdin *os.File, script string) (string, error) {
		c := exec.Command(login[0], append(login[1:], script)...)
		if stdin != nil {
			c.Stdin = stdin
		}
		out, err := c.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	sh := func(script string) string {
		t.Helper()
		out, err := try(nil, script)
		if err != nil {
			t.Fatalf("%s: %v\n%s", script, err, out)
		}
		return out
	}

	// "peer" is another host of the platform, in a network namespace.
	peer := `ip netns add peer && ip link add out type veth peer name eth0 netns peer
ip address add 192.168.77.1/24 dev out && ip link set out up
ip -n peer address add 192.168.77.2/24 dev eth0 && ip -n peer link set eth0 up && ip -n peer link set lo up
ip -n peer link add wg0 type wireguard && ip netns exec peer wg set wg0 private-key /root/peer.key listen-port 51820
ip -n peer address add 10.213.0.2/24 dev wg0 && ip -n peer link set wg0 up`
	sh("command -v wg >/dev/null || (apt-get -q update && apt-get -q -y install wireguard-tools) >/dev/null 2>&1; umask 077; [ -e /root/peer.key ] || wg genkey > /root/peer.key")
	sh("ip netns list | grep -q peer || {\n" + peer + "\n}")
	peerKey := sh("wg pubkey < /root/peer.key")

	bundle, err := os.Open(os.Getenv("CM_TEST_BUNDLE"))
	must(t, err)
	defer bundle.Close()
	if out, err := try(bundle, "mkdir -p /root/bundle && tar -xz -C /root/bundle"); err != nil {
		t.Fatal(out)
	}
	host, port, _ := strings.Cut(os.Getenv("CM_TEST_SSH_AGENT"), ":")
	a := &agent{t: t, host: host, slow: 5} // an emulated processor is slow
	a.port, _ = strconv.Atoi(port)
	token := a.controlPlane()
	key := make(chan string, 1)
	go func() {
		for err := errors.New(""); err != nil; time.Sleep(time.Second) {
			_, err = enroll.Enroll(context.Background(), a.ca, a.client, a.addr(), token, func(_ []byte, k string) error { key <- k; return nil })
		}
	}()
	begin := time.Now()
	// The machine may be from an earlier run.
	out := sh("cd /root/bundle && echo '" + token.String() + "' | sh install.sh --network wireguard --subnet 10.213.0.0/24 --yes --enroll-again --engine " + engine)
	t.Logf("installed in %s:\n%s", time.Since(begin).Round(time.Second), out)
	hostKey := <-key

	a.call(204, "PUT", "/network", obj{"revision": "one", "own_address": "10.213.0.1", "subnet": "10.213.0.0/24", "peers": []obj{
		{"host_id": newID(1), "public_key": peerKey, "endpoint": "192.168.77.2:51820", "address": "10.213.0.2"}}})
	sh("ip netns exec peer wg set wg0 peer " + hostKey + " endpoint 192.168.77.1:51820 allowed-ips 10.213.0.1/32")
	sh("ip netns exec peer timeout 20 bash -c '</dev/tcp/10.213.0.1/9443'") // the agent answers through WireGuard

	as := ""
	if engine == "podman" {
		as = "cd / && runuser -u craftmatrix -- env HOME=/var/lib/craftmatrix XDG_RUNTIME_DIR=/run/user/$(id -u craftmatrix) "
	}
	if _, err := try(nil, as+engine+" image inspect localhost/cm-test-stub"); err != nil {
		load := exec.Command("sh", append([]string{"-c", `docker save localhost/cm-test-stub | gzip -1 | "$@"`, "sh"}, append(login, "gunzip | ("+as+engine+" load)")...)...)
		if out, err := load.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	id := newID(71)
	a.ok(deploy(id, with(spec(id, 25600), func(o obj) {
		o["network"].(obj)["bind"] = "private"
		o["forwarding_secret"] = secret
	})))
	check := func() {
		t.Helper()
		reach := func(address string) error {
			_, err := try(nil, "ip netns exec peer timeout 5 bash -c '</dev/tcp/"+address+"/25600'")
			return err
		}
		if err := reach("10.213.0.1"); err != nil {
			t.Error("the port is closed inside WireGuard:", err)
		}
		if reach("192.168.77.1") == nil {
			t.Error("the port is open on the public address")
		}
		// Unencrypted packets for the private address, from the same network.
		sh("ip -n peer route add 10.213.0.1/32 via 192.168.77.1 dev eth0")
		if reach("10.213.0.1") == nil {
			t.Error("the port is open outside WireGuard")
		}
		sh("ip -n peer route del 10.213.0.1/32 via 192.168.77.1 dev eth0")
	}
	check()
	eventually(t, 90*time.Second, func() error {
		list := a.call(200, "GET", "/status", nil)["checks"].([]any)
		for _, c := range list {
			c := c.(obj)
			if c["name"] == "memory_limits" || c["name"] == "private_network" || c["name"] == "firewall" {
				if c["result"] != "pass" {
					return fmt.Errorf("%v", c)
				}
			}
		}
		t.Log(list...)
		return nil
	})
	limit := sh("cat $(find /sys/fs/cgroup -type d ! -name '*conmon*' -name \"*$(" + as + engine + " inspect -f '{{.Id}}' cm-" + id + " 2>/dev/null).scope\")/memory.max")
	if limit == "max" || limit == "" {
		t.Error("the server has no memory limit")
	}
	t.Log("memory limit of the container:", limit)

	before := sh("cat /proc/sys/kernel/random/boot_id")
	try(nil, "systemctl reboot")
	eventually(t, 10*time.Minute, func() error {
		if now, err := try(nil, "cat /proc/sys/kernel/random/boot_id"); err != nil || now == before {
			return fmt.Errorf("not restarted yet: %v", err)
		}
		return nil
	})
	eventually(t, 20*time.Minute, func() error {
		r, err := a.try("GET", "/status", nil)
		if err == nil && !strings.Contains(string(r.body), `"state":"running"`) {
			err = fmt.Errorf("%s", r.body)
		}
		return err
	})
	want(t, "log", sh(as+engine+" logs cm-"+id+" 2>&1"), "previous shutdown: clean")
	sh(peer + "\nip netns exec peer wg set wg0 peer " + hostKey + " endpoint 192.168.77.1:51820 allowed-ips 10.213.0.1/32")
	check()
	want(t, "status", fmt.Sprint(a.call(200, "GET", "/status", nil)), "network_revision:one")
	t.Log(sh("craftmatrix-agent uninstall --yes --delete-data"))
	sh("! ip link show craftmatrix0 && test ! -e /var/lib/craftmatrix-net && ! id craftmatrix")
}
