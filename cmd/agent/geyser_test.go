package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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
