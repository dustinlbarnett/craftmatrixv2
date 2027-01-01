package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestGeyser lets Bedrock players join a real Velocity with the real plugins.
// CM_TEST_GEYSER is a folder with geyser.jar, floodgate.jar and
// mcxboxbroadcast.jar. Geyser needs the internet to start.
func TestGeyser(t *testing.T) {
	dir := os.Getenv("CM_TEST_GEYSER")
	if dir == "" {
		t.Skip("CM_TEST_GEYSER is not set")
	}
	a := start(t)
	a.slow = 3
	id := newID(45)
	wipe(t, id)
	engineCall(t, "DELETE", "/networks/cm-test-net", nil)
	t.Cleanup(func() { engineCall(t, "DELETE", "/networks/cm-test-net", nil) })
	port := a.port + 3
	ps := func(bedrock any) obj {
		n := obj{"bind": "public", "host_port": a.port + 1, "proxy_network": "cm-test-net"}
		if bedrock != nil {
			n["bedrock"] = bedrock
		}
		return obj{"name": "proxy", "kind": "proxy", "software": "velocity", "minecraft_version": nil, "image": "localhost/cm-test-proxy", "memory_mb": 768,
			"cpu_limit": nil, "stop_timeout_seconds": 30, "volume_name": "cm-test-" + id, "forwarding_secret": secret, "settings": obj{}, "network": n}
	}
	a.ok(deploy(id, ps(nil)))

	rev := 0
	sync := func(names ...string) obj {
		rev++
		list := []obj{}
		for _, name := range names {
			b, err := os.ReadFile(filepath.Join(dir, name))
			must(t, err)
			h := sha256.Sum256(b)
			sum := hex.EncodeToString(h[:])
			a.call(204, "PUT", "/plugin-files/"+sum, b)
			p := obj{"file_name": name, "sha256": sum, "enabled": true}
			if name == "mcxboxbroadcast.jar" {
				p["folder"] = "Geyser-Velocity/extensions"
			}
			list = append(list, p)
		}
		return obj{"action": "sync_plugins", "instance_id": id, "revision": rev, "plugins": list, "restart": false, "warning_seconds": 0}
	}
	configure := func(bedrock any) obj {
		return obj{"action": "configure_instance", "instance_id": id, "spec": ps(bedrock), "start": true, "warning_seconds": 0}
	}
	answers := func() bool {
		c := http.Client{Timeout: 3 * time.Second}
		res, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/v1/join", port))
		if err != nil {
			return false
		}
		res.Body.Close()
		return res.StatusCode == 200
	}
	on := obj{"port": port, "addresses": []string{"192.168.1.5"}}

	// Without the plugins, nothing answers on the port. The old setup returns.
	a.fails("config_rolled_back", configure(on))
	a.wantState(id, "running", "running")

	a.ok(sync("floodgate.jar", "geyser.jar"))
	a.ok(configure(on))
	if !answers() {
		t.Error("Geyser does not answer")
	}
	want(t, "Geyser's settings", file(t, id, "/server/plugins/Geyser-Velocity/config.yml"), "192.168.1.5", fmt.Sprintf("port: %d", port), "auth-type: floodgate")

	a.ok(sync("floodgate.jar", "geyser.jar", "mcxboxbroadcast.jar"))
	a.ok(obj{"action": "restart", "instance_id": id, "warning_seconds": 0})
	started := false
	for range 40 {
		if started = strings.Contains(a.logs(id), "[mcxboxbroadcast] Starting MCXboxBroadcast"); started {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if !started {
		t.Error("the extension did not start")
	}
	want(t, "plugin files", fmt.Sprint(a.call(200, "GET", "/instances/"+id+"/plugin-files", nil)), "map[file_name:Geyser-Velocity/extensions/mcxboxbroadcast.jar managed:true]")

	a.ok(sync())
	a.ok(configure(nil))
	if answers() {
		t.Error("the port is still open")
	}
	want(t, "plugin files", fmt.Sprint(a.call(200, "GET", "/instances/"+id+"/plugin-files", nil)), "items:[]")
}

// TestJavaAndBedrock makes what the template of that name does: a proxy that
// starts with the plugins, and then the first server behind it. Games in the
// local network hear of the proxy.
func TestJavaAndBedrock(t *testing.T) {
	dir := os.Getenv("CM_TEST_GEYSER")
	if dir == "" {
		t.Skip("CM_TEST_GEYSER is not set")
	}
	if engineCall(t, "GET", "/images/localhost/cm-test-paper/json", nil) != 200 {
		t.Skip("the image localhost/cm-test-paper was not built")
	}
	a := start(t)
	a.slow = 3
	proxy, server := newID(46), newID(47)
	wipe(t, proxy, server)
	engineCall(t, "DELETE", "/networks/cm-test-net3", nil)
	t.Cleanup(func() { engineCall(t, "DELETE", "/networks/cm-test-net3", nil) })
	heard, err := net.ListenMulticastUDP("udp4", privateNetwork(t), &net.UDPAddr{IP: net.IPv4(224, 0, 2, 60), Port: 4445})
	must(t, err)
	defer heard.Close()

	plugins := []obj{}
	for _, name := range []string{"floodgate.jar", "geyser.jar"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		must(t, err)
		h := sha256.Sum256(b)
		sum := hex.EncodeToString(h[:])
		a.call(204, "PUT", "/plugin-files/"+sum, b)
		plugins = append(plugins, obj{"file_name": name, "sha256": sum, "enabled": true})
	}
	java, bedrock := a.port+1, a.port+3
	request := deploy(proxy, obj{"name": "island-proxy", "kind": "proxy", "software": "velocity", "minecraft_version": nil, "image": "localhost/cm-test-proxy", "memory_mb": 768,
		"cpu_limit": nil, "stop_timeout_seconds": 30, "volume_name": "cm-test-" + proxy, "forwarding_secret": secret, "settings": obj{"motd": "<green>Our island", "lan_visible": true},
		"network": obj{"bind": "public", "host_port": java, "proxy_network": "cm-test-net3", "bedrock": obj{"port": bedrock, "addresses": []string{"192.168.1.5"}}}})
	request["plugins"] = plugins
	a.ok(request)
	// The job ends only when Bedrock players can join too.
	res, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/v1/join", bedrock))
	must(t, err)
	res.Body.Close()
	want(t, "Geyser's answer", res.Status, "200")
	want(t, "Geyser's settings", file(t, proxy, "/server/plugins/Geyser-Velocity/config.yml"), "192.168.1.5", fmt.Sprintf("port: %d", bedrock), "auth-type: floodgate")

	a.ok(deploy(server, with(spec(server, 25600), func(o obj) {
		o["software"], o["image"], o["memory_mb"], o["forwarding_secret"] = "paper", "localhost/cm-test-paper", 2048, secret
		o["network"] = obj{"bind": "none", "host_port": nil, "proxy_network": "cm-test-net3"}
		o["settings"].(obj)["whitelist_enabled"] = false
	})))
	a.ok(obj{"action": "configure_proxy", "instance_id": proxy, "revision": 1, "forwarding_secret": secret, "forced_hosts": []obj{},
		"backends": []obj{{"alias": "island", "address": "cm-" + server, "port": 25565, "default_order": 1}}})

	// A game takes the address of the sender and the port in the message.
	b := make([]byte, 1000)
	must(t, heard.SetReadDeadline(time.Now().Add(15*time.Second)))
	n, from, err := heard.ReadFromUDP(b)
	must(t, err)
	want(t, "announcement", string(b[:n]), fmt.Sprintf("[MOTD]Our island[/MOTD][AD]%d[/AD]", java))
	c, err := net.DialTimeout("tcp", net.JoinHostPort(from.IP.String(), fmt.Sprint(java)), 5*time.Second)
	must(t, err)
	c.Close()

	// There is no account to test with, so the proxy stops to ask for one.
	a.changeProxy(proxy, withoutAccounts)
	a.joined(server, "Bob", uuidOf("Bob"))
}

// privateNetwork is an interface like that of a host at home. A machine for
// tests may only have the one of the engine.
func privateNetwork(t *testing.T) *net.Interface {
	list, err := net.Interfaces()
	must(t, err)
	for _, i := range list {
		addresses, err := i.Addrs()
		must(t, err)
		for _, a := range addresses {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() && i.Flags&net.FlagMulticast != 0 {
				return &i
			}
		}
	}
	t.Skip("this machine is in no private network")
	return nil
}
