package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"craftmatrix/contracts"
	"craftmatrix/internal/speccheck"
)

type client struct {
	t    *testing.T
	base string
	http *http.Client
	csrf string
	seen map[string]bool // "METHOD path-with-ids"
}

func (c *client) call(method, path string, in any, want int) obj {
	c.t.Helper()
	b, _ := json.Marshal(in)
	req, _ := http.NewRequest(method, c.base+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", c.csrf)
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		c.t.Fatalf("%s %s: got %d want %d: %s", method, path, res.StatusCode, want, body)
	}
	if want < 300 {
		c.seen[method+" "+strings.SplitN(path, "?", 2)[0]] = true
	}
	var out obj
	json.Unmarshal(body, &out)
	return out
}

func (c *client) wait(kind, id, state string) obj {
	c.t.Helper()
	for range 400 {
		if o := c.call("GET", "/"+kind+"/"+id, nil, 200); o["finished_at"] != nil || kind == "imports" && o["state"] == state {
			if o["state"] != state {
				c.t.Fatalf("%s ended %v, want %s: %v", kind, o["state"], state, o)
			}
			return o
		}
		time.Sleep(2 * time.Millisecond)
	}
	c.t.Fatal("timed out waiting for " + kind)
	return nil
}

func setup(t *testing.T) (string, func(name string) *client, map[string]bool) {
	h, err := newServer(time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	seen := map[string]bool{}
	return s.URL, func(name string) *client {
		jar, _ := cookiejar.New(nil)
		c := &client{t: t, base: s.URL + "/api/v1", http: &http.Client{Jar: jar}, seen: seen}
		next := c.call("POST", "/auth/login", obj{"username": name, "password": mockPassword}, 200)
		c.csrf = next["csrf_token"].(string)
		if next["next_step"] == "enter_mfa" {
			c.call("GET", "/hosts", nil, 403)
			c.call("POST", "/auth/mfa", obj{"code": mockCode}, 200)
		}
		return c
	}, seen
}

func s(v any, path ...string) string {
	for _, p := range path {
		v = v.(obj)[p]
	}
	return v.(string)
}

func TestRoles(t *testing.T) {
	_, login, _ := setup(t)
	v, o := login("viewer"), login("operator")
	v.call("GET", "/instances", nil, 200)
	v.call("GET", "/log-sets/"+instLobby+"/lines", nil, 403)
	v.call("POST", "/instances/"+instLobby+"/restart", obj{}, 403)
	o.call("GET", "/log-sets/"+instLobby+"/lines", nil, 200)
	o.call("DELETE", "/instances/"+instLobby+"?confirm_name=lobby", nil, 403)
	good := o.csrf
	o.csrf = "wrong"
	o.call("POST", "/instances/"+instLobby+"/restart", obj{}, 403)
	o.csrf = good
	j := o.call("POST", "/instances/"+instLobby+"/restart", obj{}, 202)
	o.call("POST", "/instances/"+instLobby+"/restart", obj{}, 409)
	o.wait("jobs", s(j, "id"), "succeeded")
}

// TestEveryOperation runs the main flows. The mock checks each answer against
// the contract, and the end of the test checks that no operation was missed.
func TestRolesOnServers(t *testing.T) {
	_, login, _ := setup(t)
	f, a := login("friend"), login("admin")
	if all := f.call("GET", "/instances", nil, 200)["items"].([]any); len(all) != 1 || s(all[0], "id") != instSurv {
		t.Error(all)
	}
	f.call("GET", "/instances/"+instLobby, nil, 403)
	f.call("GET", "/groups", nil, 403)
	f.call("DELETE", "/instances/"+instSurv+"?confirm_name=survival", nil, 403)
	f.call("GET", "/instances/"+instSurv+"/files", nil, 200)
	f.call("POST", "/instances/"+instSurv+"/commands", obj{"command": "list"}, 200)
	f.call("POST", "/instances/"+instLobby+"/commands", obj{"command": "list"}, 403)
	f.call("POST", "/instances/"+instLobby+"/kick", obj{"name": "Steve"}, 403)
	f.call("GET", "/instances/"+instSurv+"/map", nil, 200)
	f.call("GET", "/instances/"+instLobby+"/map/tile?map=overworld&level=1&x=0&z=0", nil, 403)
	f.call("POST", "/instances/"+instSurv+"/move", obj{"host_id": hostB}, 403)
	f.call("POST", "/schedules", obj{"name": "Say it", "action": "command", "command": "say hi", "target": obj{"type": "instance", "id": instSurv}, "cron": "0 4 * * *", "timezone": "UTC"}, 201)
	id := s(f.call("GET", "/auth/session", nil, 200), "user", "id")
	a.call("PATCH", "/users/"+id, obj{"servers": []obj{{"instance_id": instLobby, "role": "viewer"}}}, 200)
	f.call("GET", "/instances/"+instLobby, nil, 200)
	f.call("POST", "/instances/"+instLobby+"/restart", obj{}, 403)
	f.call("GET", "/instances/"+instSurv, nil, 403)
	if u := a.call("PATCH", "/users/"+id, obj{"role": "admin"}, 200); len(u["servers"].([]any)) != 0 {
		t.Error(u)
	}
}

func TestEveryOperation(t *testing.T) {
	url, login, seen := setup(t)
	c := login("admin")
	mock := func(path string, in obj) {
		t.Helper()
		b, _ := json.Marshal(in)
		res, err := http.Post(url+"/__mock/"+path, "application/json", bytes.NewReader(b))
		if err != nil || res.StatusCode != 204 {
			t.Fatal(path, res, err)
		}
	}

	// Live events
	res, err := c.http.Get(c.base + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	events := bufio.NewReader(res.Body)
	events.ReadString('\n')
	seen["GET /events"] = true

	// Identity
	c.call("GET", "/setup", nil, 200)
	c.call("POST", "/setup", obj{"setup_token": "x", "username": "root", "password": "long-enough-pw"}, 409)
	seen["POST /setup"] = true // the mock is always set up
	u := c.call("POST", "/users", obj{"username": "newbie", "role": "viewer", "temporary_password": "long-enough-pw"}, 201)
	n := login("newbie")
	if x := n.call("GET", "/auth/session", nil, 200); x["next_step"] != "change_password" {
		t.Fatal(x)
	}
	n.call("PUT", "/auth/password", obj{"current_password": mockPassword, "new_password": "another-long-pw"}, 204)
	if x := n.call("GET", "/auth/session", nil, 200); x["next_step"] != "enroll_mfa" {
		t.Fatal(x)
	}
	n.call("POST", "/auth/mfa/enrollment", nil, 200)
	n.call("PUT", "/auth/mfa/enrollment", obj{"code": mockCode}, 200)
	if x := n.call("GET", "/auth/session", nil, 200); x["next_step"] != "none" {
		t.Fatal(x)
	}
	n.call("DELETE", "/auth/trusted-devices", nil, 204)
	n.call("DELETE", "/auth/session", nil, 204)
	n.call("GET", "/auth/session", nil, 401)
	c.call("PATCH", "/users/"+s(u, "id"), obj{"role": "operator"}, 200)
	c.call("PUT", "/users/"+s(u, "id")+"/credentials", obj{"temporary_password": "long-enough-pw", "clear_mfa": true}, 204)
	c.call("DELETE", "/users/"+s(u, "id"), nil, 204)
	admin := c.call("GET", "/users", nil, 200)["items"].([]any)[0]
	c.call("PATCH", "/users/"+s(admin, "id"), obj{"disabled": true}, 409)

	// Hosts
	host := "/hosts/" + s(c.call("POST", "/hosts", obj{"name": "host-c", "agent_address": "192.0.2.12", "network_mode": "shared"}, 201), "host", "id")
	c.call("PATCH", host, obj{"private_address": "10.8.0.12"}, 200)
	mock("fail-next", obj{"type": "enroll", "code": "agent_unreachable"})
	if e := c.call("POST", host+"/enroll", nil, 409); e["code"] != "agent_unreachable" {
		t.Fatal(e)
	}
	c.call("POST", host+"/enroll", nil, 200)
	inst := c.call("POST", host+"/enrollment-token", nil, 201)
	if cmd := s(inst, "install", "command"); strings.Contains(cmd, s(inst, "token")) || !strings.Contains(cmd, "sha256sum -c") {
		t.Fatal(cmd)
	}
	c.call("GET", host+"/install-command", nil, 200)
	c.call("POST", "/hosts", obj{"name": "x", "agent_address": "192.0.2.13", "network_mode": "wireguard", "private_address": "10.8.0.13"}, 400)
	c.call("PUT", "/wireguard-settings", obj{"subnet": "8.8.8.0/24"}, 400)
	c.call("PUT", "/wireguard-settings", obj{"subnet": "10.99.0.0/24"}, 200)
	wg := "/hosts/" + s(c.call("POST", "/hosts", obj{"name": "host-d", "agent_address": "192.0.2.13", "network_mode": "wireguard"}, 201), "host", "id")
	for i := 0; c.call("GET", wg, nil, 200)["status"] != "online"; i++ { // it connects by itself
		if i > 400 {
			t.Fatal("the host never connected")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if h := c.call("GET", wg, nil, 200); h["enrollment"] != nil || h["network"].(obj)["public_key"] == nil {
		t.Fatal(h)
	}
	if h := c.call("GET", wg, nil, 200); h["private_address"] != "10.99.0.1" {
		t.Fatal(h)
	}
	c.call("PUT", "/wireguard-settings", obj{"subnet": "10.98.0.0/24"}, 409)
	c.call("PUT", "/wireguard-settings", obj{"panel_endpoint": "direct.example:4000"}, 200)
	c.call("POST", "/hosts", obj{"name": "x", "network_mode": "shared", "behind_firewall": true}, 400)
	c.call("POST", "/hosts", obj{"name": "x", "network_mode": "wireguard"}, 400)
	out := c.call("POST", "/hosts", obj{"name": "host-e", "network_mode": "wireguard", "behind_firewall": true}, 201)
	if h := out["host"].(obj); h["agent_address"] != "10.99.0.2" || !strings.Contains(s(out, "install", "command"), "--control-plane-wireguard direct.example:4000") {
		t.Fatal(out)
	}
	c.call("POST", "/install/wireguard-key", obj{"host_id": s(out, "host", "id"), "public_key": strings.Repeat("A", 43) + "=", "proof": "AAAA"}, 204)
	c.call("DELETE", "/hosts/"+s(out, "host", "id"), nil, 204)
	if w := c.call("GET", "/wireguard-settings", nil, 200); w["locked"] != true {
		t.Fatal(w)
	}
	c.call("DELETE", wg, nil, 204)
	if res, err := http.Get(c.base + "/install/install.sh"); err != nil || res.StatusCode != 200 {
		t.Fatal("the installer must download without signing in", err)
	}
	c.seen["GET /install/install.sh"] = true
	c.call("GET", host, nil, 200)
	c.call("GET", "/hosts", nil, 200)
	c.call("DELETE", host, nil, 204)
	c.call("DELETE", "/hosts/"+hostA, nil, 409)

	// Catalog
	img := s(c.call("POST", "/images", obj{"reference": "example/test:1", "kind": "server"}, 201), "id")
	c.call("DELETE", "/images/"+img, nil, 204)
	c.call("DELETE", "/images/"+imgServer, nil, 409)
	c.call("GET", "/images", nil, 200)
	tpl := obj{"name": "Forge", "kind": "server", "software": "forge", "minecraft_version": "1.20.1", "image_id": imgServer, "memory_mb": 4096}
	tid := s(c.call("POST", "/templates", tpl, 201), "id")
	c.call("PUT", "/templates/"+tid, tpl, 200)
	c.call("DELETE", "/templates/"+tid, nil, 204)
	tpl["software"] = "vanilla"
	c.call("POST", "/templates", tpl, 400)
	tpl["software"], tpl["minecraft_version"] = "forge", "1.12.2"
	c.call("POST", "/templates", tpl, 409)
	c.call("GET", "/templates", nil, 200)
	fit := c.call("POST", "/placement-checks", obj{"memory_mb": 1024, "host_port": 25565}, 200)["items"].([]any)
	if fit[0].(obj)["fits"] != false || fit[1].(obj)["fits"] != true {
		t.Fatal(fit)
	}

	// Deploy: failure, direct, and joining a proxy
	d := obj{"name": "creative", "template_id": tplPaper, "host_id": hostB, "exposure": "direct", "host_port": 25570, "eula_accepted": false}
	c.call("POST", "/instances", d, 409)
	d["eula_accepted"] = true
	mock("fail-next", obj{"type": "deploy", "code": "image_pull_failed"})
	c.wait("jobs", s(c.call("POST", "/instances", d, 202), "job", "id"), "failed")
	r := c.call("POST", "/instances", d, 202)
	id := s(r, "instance", "id")
	c.wait("jobs", s(r, "job", "id"), "succeeded")
	c.call("GET", "/instances?kind=server", nil, 200)

	c.call("POST", "/instances/"+instSurv+"/kick", obj{"name": "steve", "reason": "Be nice"}, 204)
	if l := c.call("GET", "/instances/"+instSurv+"/online-players", nil, 200); l["online"] != 2.0 {
		t.Fatal(l)
	}
	if p := c.call("GET", "/instances/"+instSurv+"/player-history?limit=3&sort=time_played", nil, 200); len(p["items"].([]any)) != 3 || p["next_cursor"] == nil {
		t.Fatal(p)
	}
	if v := c.call("GET", "/instances/"+instSurv+"/player-visits?name=Alex", nil, 200)["items"].([]any); v[0].(obj)["left_at"] != nil || v[1].(obj)["left_at"] == nil {
		t.Fatal(v)
	}
	c.call("GET", "/instances/"+instProxy+"/player-history", nil, 400)
	at := "/instances/" + id
	act := func(verb string, in obj, end string) {
		t.Helper()
		c.wait("jobs", s(c.call("POST", at+"/"+verb, in, 202), "id"), end)
	}
	act("restart", obj{"warning_seconds": 10}, "succeeded")
	mock("fail-next", obj{"type": "stop", "code": "stop_timeout"})
	act("stop", obj{}, "failed")
	if st := c.call("GET", at, nil, 200)["state"]; st != "running" {
		t.Fatal("after a stop timeout:", st)
	}
	act("kill", obj{"confirm_data_loss": true}, "succeeded")
	c.call("POST", at+"/stop", obj{}, 409)
	act("start", nil, "succeeded")

	// Logs: paging, search, download and live
	set := "/log-sets/" + id
	pg := c.call("GET", set+"/lines?limit=10", nil, 200)
	older := c.call("GET", set+"/lines?limit=10&cursor="+s(pg, "next_cursor"), nil, 200)["items"].([]any)
	if first := s(pg["items"].([]any)[0], "time"); len(older) != 10 || s(older[9], "time") >= first {
		t.Fatal("pages overlap", first, older)
	}
	for _, l := range c.call("GET", set+"/lines?q=JOINED", nil, 200)["items"].([]any) {
		if !strings.Contains(s(l, "text"), "joined") {
			t.Fatal(l)
		}
	}
	for path, kind := range map[string]string{"/stream": "text/event-stream", "/download": "application/gzip"} {
		lr, err := c.http.Get(c.base + set + path)
		if err != nil || lr.StatusCode != 200 || lr.Header.Get("Content-Type") != kind {
			t.Fatal(path, lr, err)
		}
		lr.Body.Close()
		seen["GET "+set+path] = true
	}
	c.call("GET", "/retention", nil, 200)
	c.call("PUT", "/retention", obj{"log_days": 7, "metric_days": 30}, 400)
	c.call("PUT", "/retention", obj{"log_days": 60, "metric_days": 30}, 200)
	limits := obj{"cpu_percent": 80, "memory_percent": 90, "disk_percent": 90, "min_tps": 12, "minutes": 10}
	c.call("GET", "/alert-settings", nil, 200)
	c.call("PUT", "/alert-settings", limits, 200)
	if n := len(c.call("GET", "/alerts", nil, 200)["items"].([]any)); n != 2 {
		t.Fatal("alerts:", n)
	}
	phone := s(c.call("PUT", "/push-devices", obj{"name": "Pixel", "endpoint": "https://push.example/1", "p256dh": strings.Repeat("A", 87), "auth": strings.Repeat("A", 22)}, 200), "id")
	c.call("POST", "/discord-channels", obj{"name": "ops", "webhook_url": "https://discord.com/api/webhooks/1/wrong", "categories": []string{}}, 409)
	c.call("POST", "/discord-channels", obj{"name": "ops", "webhook_url": "https://discord.com/api/webhooks/1/x", "categories": []string{"offline"}}, 201)
	c.call("PUT", "/alert-channels/"+phone, obj{"name": "Pixel", "categories": []string{"offline"}}, 200)
	c.call("POST", "/alert-channels/"+phone+"/test", nil, 204)
	c.call("DELETE", "/alert-channels/"+phone, nil, 204)
	c.call("GET", "/alert-channels", nil, 200)
	c.call("GET", "/hosts/"+hostA+"/metrics", nil, 200)
	month := time.Now().AddDate(0, 0, -29).UTC().Format(time.RFC3339)
	series := c.call("GET", at+"/metrics?max_points=300&from="+month, nil, 200)
	if n := len(series["points"].([]any)); n < 250 || n > 300 {
		t.Fatal("points:", n)
	}

	// Settings: refused, applied now, applied by a later restart, rolled back
	conf := func(memory int, set obj) obj {
		return obj{"memory_mb": memory, "cpu_limit": 2, "stop_timeout_seconds": 120, "settings": set}
	}
	save := func(based int, cfg obj, restart bool, want int) obj {
		t.Helper()
		return c.call("PUT", at+"/settings", obj{"based_on": based, "config": cfg, "restart": restart}, want)
	}
	for code, cfg := range map[string]obj{
		"locked_setting":        conf(4096, obj{"properties": obj{"online-mode": "false"}}),
		"insufficient_capacity": conf(900000, obj{}),
	} {
		if e := save(1, cfg, false, 409); e["code"] != code {
			t.Fatal(e)
		}
	}
	save(1, conf(4096, obj{"properties": obj{"a": "x\nrcon.password=y"}}), false, 400)
	hard := conf(5120, obj{"difficulty": "hard", "properties": obj{"spawn-protection": "0"}})
	c.wait("jobs", s(save(1, hard, true, 202), "job", "id"), "succeeded")
	if i := c.call("GET", at, nil, 200); i["memory_mb"] != 5120.0 {
		t.Fatal(i)
	}
	if e := save(1, hard, false, 409); e["code"] != "stale_revision" {
		t.Fatal(e)
	}
	save(2, conf(4096, obj{"difficulty": "easy"}), false, 202)
	c.call("DELETE", at+"/settings", nil, 204)
	save(3, conf(4096, obj{"difficulty": "easy"}), false, 202)
	if v := c.call("GET", at+"/settings", nil, 200); v["waiting"].(obj)["number"] != 4.0 || v["active"].(obj)["number"] != 2.0 {
		t.Fatal(v)
	}
	mock("fail-next", obj{"type": "restart", "code": "config_rolled_back"})
	act("restart", obj{}, "failed")
	if v := c.call("GET", at+"/settings", nil, 200); v["waiting"].(obj)["state"] != "failed" || v["active"].(obj)["number"] != 2.0 {
		t.Fatal(v)
	}
	save(4, conf(4096, obj{"difficulty": "easy"}), false, 202)
	act("restart", obj{}, "succeeded")
	if v := c.call("GET", at+"/settings", nil, 200); v["waiting"] != nil || v["active"].(obj)["number"] != 5.0 {
		t.Fatal(v)
	}
	if l := c.call("GET", at+"/settings/revisions", nil, 200)["items"].([]any); len(l) != 5 {
		t.Fatal(l)
	}
	c.wait("jobs", s(c.call("POST", at+"/players", obj{"changes": []obj{{"action": "operator_add", "name": "Steve"}}}, 202), "id"), "succeeded")
	if l := c.call("GET", at+"/players", nil, 200); len(l["operators"].([]any)) != 1 {
		t.Fatal(l)
	}
	c.call("POST", at+"/players", obj{"changes": []obj{{"action": "ban", "name": "a; stop"}}}, 400)
	c.call("POST", "/shared-players", obj{"changes": []obj{{"action": "ban", "name": "Griefer", "reason": "tnt"}, {"action": "unban", "name": "Nobody"}}}, 200)
	for try := 0; ; try++ {
		l := c.call("GET", "/shared-players", nil, 200)
		if l["servers"].([]any)[0].(obj)["state"] == "synced" {
			break
		}
		if try == 200 {
			t.Fatal(l)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if l := c.call("GET", at+"/players", nil, 200); len(l["bans"].([]any)) != 1 {
		t.Fatal(l)
	}
	c.call("POST", at+"/players", obj{"changes": []obj{{"action": "unban", "name": "griefer"}}}, 409)
	c.call("GET", at+"/online-players", nil, 200)
	c.call("POST", at+"/kick", obj{"name": "Nobody"}, 404)
	c.call("GET", at+"/config-files", nil, 200)
	c.call("GET", at+"/config-files/content?path=server.properties", nil, 200)
	c.call("PUT", at+"/config-files/content?path=server.properties", obj{"based_on": "x", "content": "x"}, 403)
	c.call("GET", at+"/config-files/content?path=forwarding.secret", nil, 403)
	c.call("GET", at+"/config-files/content?path=world/level.dat", nil, 403)
	file := at + "/config-files/content?path=bukkit.yml"
	base := c.call("GET", file, nil, 200)["sha256"]
	c.call("PUT", file, obj{"based_on": base, "content": "x: 1"}, 200)
	c.call("PUT", file, obj{"based_on": base, "content": "x: 2"}, 409)
	c.call("DELETE", file, nil, 204)
	c.call("PUT", file, obj{"based_on": base, "content": "x: 3"}, 200)
	act("restart", obj{}, "succeeded")
	if f := c.call("GET", file, nil, 200); f["content"] != "x: 3" {
		t.Fatal(f)
	}

	// Files
	content := "text"
	send := func(method, path string, want int) string {
		t.Helper()
		req, _ := http.NewRequest(method, c.base+at+path, strings.NewReader(content))
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("X-CSRF-Token", c.csrf)
		res, err := c.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d %s", method, path, res.StatusCode, b)
		}
		seen[method+" "+at+"/files/content"] = true
		return string(b)
	}
	c.call("GET", at+"/files", nil, 200)
	send("PUT", "/files/content?path=new/a.txt", 204)
	send("PUT", "/files/content?path=new/a.txt", 409)
	c.call("POST", at+"/files", obj{"changes": []obj{{"action": "move", "path": "new", "to": "newer"}, {"action": "create_folder", "path": "new"}}}, 204)
	if got := send("GET", "/files/content?path=newer/a.txt", 200); got != "text" {
		t.Fatal(got)
	}
	if content = send("GET", "/files/content", 200); !strings.HasPrefix(content, "PK") {
		t.Fatal(content)
	}
	send("PUT", "/files/content?path=newer/all.zip", 204)
	c.call("POST", at+"/files/unzip", obj{"path": "newer/all.zip", "to": "newer/all"}, 204)
	c.call("GET", at+"/files?path=newer/all/plugins", nil, 200)
	send("GET", "/files/content?path=forwarding.secret", 403)
	c.call("POST", at+"/files/unzip", obj{"path": "newer/a.txt", "to": "x"}, 409)
	c.call("POST", at+"/files/unzip", obj{"path": "newer/none.zip", "to": "x"}, 404)
	c.call("POST", at+"/files", obj{"changes": []obj{{"action": "delete", "path": "newer"}}}, 204)
	c.call("GET", at+"/files?path=newer", nil, 404)

	// Packs
	packAt := at + "/data-packs"
	vein := func(version string) obj {
		return obj{"source": "modrinth", "project_id": "mock-veinminer", "version_id": version}
	}
	sendFile := func(method, path, content string, want int) obj {
		t.Helper()
		req, _ := http.NewRequest(method, c.base+path, strings.NewReader(content))
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("X-CSRF-Token", c.csrf)
		res, err := c.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out obj
		json.NewDecoder(res.Body).Decode(&out)
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d %v", method, path, res.StatusCode, out)
		}
		seen[method+" "+strings.Split(path, "?")[0]] = true
		return out
	}
	c.call("GET", at+"/plugins/search?content=data_pack&source=modrinth", nil, 200)
	before := len(c.call("GET", packAt, nil, 200)["items"].([]any))
	c.call("POST", packAt, vein("1.0.0"), 200)
	c.call("PATCH", packAt, obj{"file_name": "VeinMiner-1.0.0.zip", "enabled": false}, 200)
	l := c.call("POST", packAt, vein("1.1.0"), 200)["items"].([]any)
	if len(l) != before+1 {
		t.Fatal(l)
	}
	for _, p := range l {
		if p := p.(obj); p["name"] == "VeinMiner" && (p["enabled"] != false || p["version_name"] != "1.1.0") {
			t.Fatal("an update must leave a pack off", p)
		}
	}
	sendFile("PUT", packAt+"?file_name=mine.zip", "PK", 200)
	sendFile("PUT", packAt+"?file_name=mine.zip", "text", 400)
	c.call("DELETE", packAt+"?file_name=mine.zip", nil, 200)
	c.call("DELETE", packAt+"?file_name=mine.zip", nil, 404)
	offer := at + "/resource-pack"
	up := sendFile("POST", "/resource-pack-uploads?file_name=ours.zip", "PK", 201)
	mine := obj{"source": "manual", "project_id": up["project_id"], "version_id": up["version_id"]}
	c.wait("jobs", s(c.call("PUT", offer, obj{"pack": mine, "required": true, "prompt": "Please", "restart": true}, 202), "job", "id"), "succeeded")
	if p := c.call("GET", offer, nil, 200)["active"].(obj); p["name"] != "ours.zip" || p["hosted"] != true || p["prompt"] != "Please" {
		t.Fatal(p)
	}
	if p := c.call("DELETE", offer, nil, 200)["waiting"].(obj); p["pack"] != nil {
		t.Fatal(p)
	}
	c.call("GET", "/resource-packs/"+s(up, "version_id")+".zip", nil, 404)
	seen["GET /resource-packs/x"] = true
	act("restart", obj{}, "succeeded")

	// Plugins
	c.call("GET", "/plugin-sources", nil, 200)
	forge := at + "/plugins/search?q=worldedit&source=curseforge"
	if e := c.call("GET", forge, nil, 409); e["code"] != "source_key_missing" {
		t.Fatal(e)
	}
	if u := c.call("GET", at+"/plugins/search?q=worldedit", nil, 200)["unavailable"].([]any); len(u) != 1 || u[0].(obj)["reason"] != "key_missing" {
		t.Fatal(u)
	}
	if e := c.call("PUT", "/plugin-sources/curseforge", obj{"enabled": true, "api_key": mockBadKey}, 409); e["code"] != "source_key_rejected" {
		t.Fatal(e)
	}
	c.call("GET", forge, nil, 409)
	c.call("PUT", "/plugin-sources/curseforge", obj{"enabled": true, "api_key": "good-key"}, 200)
	if l := c.call("GET", forge, nil, 200)["items"].([]any); len(l) != 1 {
		t.Fatal(l)
	}
	if found := c.call("GET", at+"/plugins/search?q=via", nil, 200)["items"].([]any); len(found) != 2 {
		t.Fatal(found)
	}
	if l := c.call("GET", at+"/plugins/search", nil, 200)["items"].([]any); len(l) < 4 || l[0].(obj)["name"] != "WorldEdit" {
		t.Fatal(l)
	}
	if res, err := c.http.Get(c.base + "/plugin-pictures?address=x"); err != nil || res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/png" {
		t.Fatal(res, err)
	}
	seen["GET /plugin-pictures"] = true
	if l := c.call("GET", at+"/plugins/search?category=admin-tools&sort=updated", nil, 200)["items"].([]any); len(l) != 1 {
		t.Fatal(l)
	}
	if l := c.call("GET", "/project-categories?kind=shader", nil, 200)["items"].([]any); len(l) < 19 {
		t.Fatal(l)
	}
	c.call("GET", at+"/plugins/versions?source=hangar&project_id=ViaVersion/ViaBackwards", nil, 200)
	now := true
	change := func(want int, changes ...obj) obj {
		t.Helper()
		return c.call("POST", at+"/plugin-changes", obj{"changes": changes, "restart": now}, want)
	}
	add := func(source, id, version string) obj {
		return obj{"action": "install", "source": source, "project_id": id, "version_id": version}
	}
	for code, in := range map[string]obj{
		"missing_dependency":     add("hangar", "ViaVersion/ViaBackwards", "1.0.0"),
		"plugin_manual_download": add("curseforge", "100002", "1.0.0"),
		"plugin_incompatible":    add("modrinth", "mock-lithium", "1.0.0"),
	} {
		if got := change(409, in)["code"]; got != code {
			t.Fatal("want", code, "got", got)
		}
	}
	plugins := func() []any { t.Helper(); return c.call("GET", at+"/plugins", nil, 200)["items"].([]any) }
	both := []obj{add("hangar", "ViaVersion/ViaVersion", "1.0.0"), add("hangar", "ViaVersion/ViaBackwards", "1.1.0")}
	mock("fail-next", obj{"type": "sync_plugins", "code": "config_rolled_back"})
	c.wait("jobs", s(change(202, both...), "id"), "failed")
	if len(plugins()) != 0 {
		t.Fatal("a failed change must leave the list as it was")
	}
	c.wait("jobs", s(change(202, both...), "id"), "succeeded")
	if p := plugins(); len(p) != 2 || p[0].(obj)["update"] == nil || p[1].(obj)["update"] != nil {
		t.Fatal(p)
	}
	change(409, obj{"action": "remove", "source": "hangar", "project_id": "ViaVersion/ViaVersion"})
	c.wait("jobs", s(change(202, obj{"action": "remove", "source": "hangar", "project_id": "ViaVersion/ViaBackwards"},
		obj{"action": "update", "source": "hangar", "project_id": "ViaVersion/ViaVersion", "version_id": "1.1.0"}), "id"), "succeeded")

	// Without a restart, a change waits for the next one.
	now = false
	up1 := func(name string) obj {
		req, _ := http.NewRequest("POST", c.base+"/plugin-uploads?file_name="+name, strings.NewReader("jar"))
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("X-CSRF-Token", c.csrf)
		res, err := c.http.Do(req)
		if err != nil || res.StatusCode != 201 {
			t.Fatal(res, err)
		}
		defer res.Body.Close()
		var o obj
		json.NewDecoder(res.Body).Decode(&o)
		seen["POST /plugin-uploads"] = true
		return add("manual", s(o, "project_id"), s(o, "version_id"))
	}
	c.wait("jobs", s(change(202, up1("mine.jar")), "id"), "succeeded")
	if l := c.call("GET", at+"/plugins", nil, 200); len(l["items"].([]any)) != 1 || l["staged"].(obj)["state"] != "staged" {
		t.Fatal(l)
	}
	act("restart", obj{}, "succeeded")
	if len(plugins()) != 2 {
		t.Fatal("the restart did not apply the staged plugins")
	}
	c.wait("jobs", s(change(202, obj{"action": "disable", "source": "manual", "project_id": "mine.jar"}), "id"), "succeeded")
	c.wait("jobs", s(c.call("DELETE", at+"/plugin-changes", nil, 202), "id"), "succeeded")
	if c.call("GET", at+"/plugins", nil, 200)["staged"] != nil {
		t.Fatal("the change was not discarded")
	}
	portals := "/instances/" + instLobby + "/lobby"
	leads := c.call("GET", portals, nil, 200)["servers"].([]any)
	if len(leads) != 1 || leads[0].(obj)["alias"] != "survival" || leads[0].(obj)["hidden"] != false {
		t.Fatal(leads)
	}
	if l := c.call("PUT", portals, obj{"hidden": []any{leads[0].(obj)["backend_id"]}}, 200); l["servers"].([]any)[0].(obj)["hidden"] != true {
		t.Fatal(l)
	}
	live := "/instances/" + instSurv + "/map"
	c.call("PUT", live, obj{"enabled": true}, 409)
	c.wait("jobs", s(c.call("PUT", live, obj{"enabled": true, "eula_accepted": true, "restart": true, "warning_seconds": 0}, 202), "id"), "succeeded")
	if l := c.call("GET", live, nil, 200); l["state"] != "on" || len(l["maps"].([]any)) != 3 || len(l["players"].([]any)) != 3 {
		t.Fatal(l)
	}
	c.call("GET", live+"/tile?map=the_end&level=1&x=0&z=0", nil, 204)
	c.wait("jobs", s(c.call("PUT", live, obj{"enabled": false, "restart": true, "warning_seconds": 0}, 202), "id"), "succeeded")
	safe := "/instances/" + instLobby + "/protection"
	c.call("PUT", safe, obj{"protected": false}, 409)
	c.wait("jobs", s(c.call("PUT", safe, obj{"protected": true, "restart": true, "warning_seconds": 0}, 202), "id"), "succeeded")
	if p := c.call("GET", safe, nil, 200); p["protected"] != true || p["after_restart"] != true {
		t.Fatal(p)
	}
	c.wait("jobs", s(c.call("PUT", safe, obj{"protected": false, "restart": true, "warning_seconds": 0}, 202), "id"), "succeeded")
	fab := c.call("POST", "/instances", obj{"name": "modded", "template_id": tplFabric, "host_id": hostA, "exposure": "proxy_only", "eula_accepted": true,
		"proxy": obj{"proxy_id": instProxy, "alias": "modded", "confirm_restarts": true}}, 202)
	c.wait("batches", s(fab, "batch", "id"), "succeeded")
	fabAt := "/instances/" + s(fab, "instance", "id")
	mod := c.call("GET", fabAt+"/plugins", nil, 200)["items"].([]any)[0].(obj)
	lock := c.call("POST", fabAt+"/plugin-changes", obj{"changes": []obj{{"action": "remove", "source": mod["source"], "project_id": mod["project_id"]}}}, 409)
	if lock["code"] != "plugin_locked" {
		t.Fatal(lock)
	}
	c.wait("batches", s(c.call("DELETE", fabAt+"?confirm_name=modded&confirm_restarts=true", nil, 202), "batch", "id"), "succeeded")

	// Proxy: join, order, leave
	px := "/instances/" + instProxy + "/proxy"
	want := func(at string, backends []obj, landing []string, removed []obj) obj {
		t.Helper()
		return obj{"based_on": c.call("GET", at, nil, 200)["revision"], "backends": backends, "landing": landing,
			"forced_hosts": []obj{}, "removed": removed, "confirm_moves": false, "confirm_restarts": true}
	}
	lobby, surv, mine := obj{"server_id": instLobby, "alias": "lobby"}, obj{"server_id": instSurv, "alias": "survival"}, obj{"server_id": id, "alias": "creative"}
	all := want(px, []obj{lobby, surv, mine}, []string{"creative", "lobby"}, []obj{})
	if p := c.call("POST", px+"/preview", all, 200); len(p["problems"].([]any)) != 0 || len(p["restarts"].([]any)) != 2 {
		t.Fatal(p)
	}
	// A failure puts everything back.
	mock("fail-next", obj{"type": "configure_proxy", "code": "config_rolled_back"})
	b := c.wait("batches", s(c.call("PUT", px, all, 202), "id"), "failed")
	if b["rollback"] != "succeeded" || len(b["jobs"].([]any)) != 3 || c.call("GET", at, nil, 200)["exposure"] != "direct" {
		t.Fatal(b)
	}
	c.call("PUT", px, all, 409) // based on an old revision
	all["based_on"] = c.call("GET", px, nil, 200)["revision"]
	c.wait("batches", s(c.call("PUT", px, all, 202), "id"), "succeeded")
	c.call("PUT", at+"/exposure", obj{"exposure": "direct", "host_port": 25570, "confirm_restarts": true}, 409)
	cfg := c.call("GET", px, nil, 200)
	if cfg["revision"] != cfg["applied_revision"] || len(cfg["backends"].([]any)) != 3 {
		t.Fatal(cfg)
	}
	// Leaving needs a choice.
	c.call("PUT", px, want(px, []obj{lobby, surv}, []string{"lobby"}, []obj{}), 409)

	// Bedrock players: a failure changes nothing, and the second time works.
	bedrock := obj{"bedrock": obj{"port": 19150, "address": "play.example.com", "console_players": false}, "confirm_restart": true}
	mock("fail-next", obj{"type": "configure_instance", "code": "health_check_failed"})
	b = c.wait("batches", s(c.call("PUT", px+"/bedrock", bedrock, 202), "id"), "failed")
	if b["rollback"] != "succeeded" || c.call("GET", px, nil, 200)["bedrock"] != nil {
		t.Fatal(b)
	}
	c.wait("batches", s(c.call("PUT", px+"/bedrock", bedrock, 202), "id"), "succeeded")
	if c.call("GET", px, nil, 200)["bedrock"].(obj)["port"] != 19150.0 {
		t.Fatal(c.call("GET", px, nil, 200))
	}
	c.wait("batches", s(c.call("PUT", px+"/bedrock", obj{"bedrock": nil, "confirm_restart": true}, 202), "id"), "succeeded")

	// Bring in a proxy with its servers, then replace an entry and move a server to it.
	c.call("GET", "/hosts/"+hostA+"/import-folder", nil, 200)
	c.call("POST", "/imports", obj{"host_id": hostA, "content": "proxy"}, 400)
	bring := func(content, item string, in obj, want int) obj {
		t.Helper()
		i := "/imports/" + s(c.call("POST", "/imports", obj{"host_id": hostA, "content": content, "folder_item": item}, 201), "id")
		time.Sleep(20 * time.Millisecond)
		return c.call("POST", i+"/deploy", in, want)
	}
	pin := obj{"name": "old-proxy", "template_id": tplProxy, "exposure": "direct", "host_port": 25577, "eula_accepted": true}
	if e := bring("proxy", "old-proxy", pin, 409); e["code"] != "forwarding_change_not_confirmed" {
		t.Fatal(e)
	}
	pin["accept_forwarding_change"] = true
	old := bring("proxy", "old-proxy", pin, 202)
	c.wait("jobs", s(old, "job", "id"), "succeeded")
	ox := "/instances/" + s(old, "instance", "id") + "/proxy"
	states := func() (out []string) {
		for _, b := range c.call("GET", ox, nil, 200)["backends"].([]any) {
			out = append(out, s(b, "state"))
		}
		return
	}
	if g := states(); !slices.Equal(g, []string{"host_needed", "ready_to_import", "host_needed", "not_supported"}) {
		t.Fatal(g)
	}
	c.call("PUT", ox+"/address-host", obj{"address": "localhost", "host_id": hostA}, 200)
	if v := c.call("GET", ox, nil, 200); v["revision"] == v["applied_revision"] {
		t.Fatal("the change must wait", v)
	}
	c.wait("jobs", s(c.call("POST", strings.TrimSuffix(ox, "/proxy")+"/restart", obj{}, 202), "id"), "succeeded")
	if v := c.call("GET", ox, nil, 200); v["revision"] != v["applied_revision"] {
		t.Fatal(v)
	}
	if g := states(); g[0] != "ready_to_import" {
		t.Fatal(g)
	}
	first := c.call("GET", ox, nil, 200)["backends"].([]any)[0].(obj)
	swap := bring("server", "old-survival", obj{"name": "old-lobby", "template_id": tplPaper, "exposure": "proxy_only", "eula_accepted": true, "accept_world_upgrade": true,
		"replaces_backend": obj{"proxy_id": s(old, "instance", "id"), "backend_id": first["id"], "confirm_restarts": true}}, 202)
	c.wait("batches", s(swap, "batch", "id"), "succeeded")
	if e := c.call("GET", ox, nil, 200)["backends"].([]any)[0].(obj); e["state"] != "managed" || e["alias"] != "Old Lobby" || e["default_order"] != 1.0 {
		t.Fatal(e)
	}
	keep := []obj{{"server_id": s(swap, "instance", "id"), "alias": "Old Lobby"}, mine}
	move := want(ox, keep, []string{"Old Lobby"}, []obj{})
	if p := c.call("POST", ox+"/preview", move, 200); s(p["problems"].([]any)[0], "code") != "move_not_confirmed" || len(p["restarts"].([]any)) != 3 {
		t.Fatal(p)
	}
	move["confirm_moves"] = true
	c.wait("batches", s(c.call("PUT", ox, move, 202), "id"), "succeeded")
	if n := len(c.call("GET", px, nil, 200)["backends"].([]any)); n != 2 {
		t.Fatal("the old proxy still has the server", n)
	}
	c.wait("batches", s(c.call("PUT", ox, want(ox, keep[:1], []string{"Old Lobby"}, []obj{{"server_id": id, "exposure": "proxy_only"}}), 202), "id"), "succeeded")
	c.wait("jobs", s(c.call("PUT", at+"/exposure", obj{"exposure": "direct", "host_port": 25571, "confirm_restarts": true}, 202), "id"), "succeeded")

	// Remove, undo a deletion, deploy again on the kept volume, delete for good
	c.call("DELETE", at+"?confirm_name=wrong", nil, 409)
	c.wait("jobs", s(c.call("DELETE", at+"?confirm_name=creative", nil, 202), "job", "id"), "succeeded")
	c.call("GET", set+"/lines", nil, 200) // logs and history outlive the server
	c.call("GET", at+"/metrics", nil, 200)
	if l := c.call("GET", "/log-sets", nil, 200)["items"].([]any); len(l) < 6 {
		t.Fatal(l)
	}
	vol := s(c.call("GET", "/volumes?state=retained", nil, 200)["items"].([]any)[0], "id") // the oldest one
	c.call("DELETE", "/volumes/"+vol+"?confirm_name=creative", nil, 200)
	c.call("POST", "/volumes/"+vol+"/restore", nil, 200)
	d["volume_id"], d["exposure"] = vol, "proxy_only"
	d["proxy"] = obj{"proxy_id": instProxy, "alias": "creative", "confirm_restarts": true}
	r = c.call("POST", "/instances", d, 202)
	c.wait("batches", s(r, "batch", "id"), "succeeded")
	r = c.call("DELETE", "/instances/"+s(r, "instance", "id")+"?confirm_name=creative&confirm_restarts=true", nil, 202)
	c.wait("batches", s(r, "batch", "id"), "succeeded")
	c.call("DELETE", "/volumes/"+vol+"?confirm_name=creative&immediately=true", nil, 409)
	c.call("DELETE", "/volumes/"+vol+"?confirm_name=creative", nil, 200)
	c.call("DELETE", "/volumes/"+vol+"?confirm_name=creative&immediately=true", nil, 200)

	// Groups: success, then stop at the first failure
	g := s(c.call("POST", "/groups", obj{"name": "Two", "instance_ids": []string{instLobby, instSurv}}, 201), "id")
	c.call("PUT", "/groups/"+g, obj{"name": "Two", "instance_ids": []string{instSurv, instLobby}}, 200)
	c.call("GET", "/groups", nil, 200)
	c.wait("batches", s(c.call("POST", "/groups/"+g+"/restart", obj{}, 202), "id"), "succeeded")
	mock("fail-next", obj{"type": "restart", "code": "stop_timeout"})
	b = c.wait("batches", s(c.call("POST", "/groups/"+g+"/restart", obj{}, 202), "id"), "failed")
	if x := b["jobs"].([]any); x[0].(obj)["state"] != "failed" || x[1].(obj)["state"] != "skipped" {
		t.Fatal(x)
	}
	c.call("POST", "/batches/"+s(b, "id")+"/cancel", nil, 200)

	// Backups
	c.wait("jobs", s(c.call("POST", "/instances/"+instLobby+"/backups", obj{"note": "Before the event"}, 202), "id"), "succeeded")
	bk := c.call("GET", "/backups", nil, 200)["items"].([]any)[0].(obj)
	if bk["state"] != "ready" || bk["note"] != "Before the event" {
		t.Fatal(bk)
	}
	bkp := "/backups/" + s(bk, "id")
	c.call("GET", bkp+"/download", nil, 200)
	c.call("POST", bkp+"/restore", obj{"instance_id": instLobby, "confirm_name": "x"}, 409)
	c.call("POST", bkp+"/restore", obj{"instance_id": instProxy, "confirm_name": "main-proxy"}, 409)
	c.wait("batches", s(c.call("POST", bkp+"/restore", obj{"instance_id": instLobby, "confirm_name": "lobby"}, 202), "id"), "succeeded")
	if x := c.call("GET", "/backups", nil, 200)["items"].([]any)[0].(obj); x["origin"] != "before_restore" || x["delete_after"] == nil {
		t.Fatal(x)
	}
	// A part of it
	bukkit := "/instances/" + instLobby + "/config-files/content?path=bukkit.yml"
	had := c.call("GET", bukkit, nil, 200)
	c.call("PUT", bukkit, obj{"content": "new", "based_on": had["sha256"], "when": "now"}, 200)
	if x := c.call("GET", bkp+"/files?path=plugins/Demo", nil, 200)["items"].([]any); len(x) != 2 || x[0].(obj)["name"] != "config.yml" {
		t.Fatal(x)
	}
	c.call("GET", bkp+"/files?path=none", nil, 404)
	part := func(more obj, want int) obj {
		return c.call("POST", bkp+"/restore-files", merge(obj{"backup_first": false, "restart": false}, more), want)
	}
	c.wait("batches", s(part(obj{"paths": []string{"bukkit.yml"}}, 202), "id"), "succeeded")
	if x := c.call("GET", bukkit, nil, 200); x["content"] != had["content"] {
		t.Fatal(x)
	}
	part(obj{"paths": []string{"world/level.dat"}}, 409)
	part(obj{"paths": []string{"none"}}, 404)
	part(obj{}, 400)
	c.wait("batches", s(part(obj{"paths": []string{"world/level.dat"}, "restart": true}, 202), "id"), "succeeded")
	who := c.call("GET", bkp+"/players", nil, 200)["items"].([]any)[0].(obj)
	c.wait("batches", s(part(obj{"player": who["uuid"], "backup_first": true}, 202), "id"), "succeeded")

	c.call("DELETE", bkp, nil, 204)
	c.call("DELETE", bkp, nil, 404)

	// Storage for backups
	st := obj{"name": "Backblaze", "provider": "aws", "endpoint": "https://s3.eu-central-1.amazonaws.com", "region": "eu-central-1", "bucket": "copies", "access_key_id": "k"}
	c.call("POST", "/backup-storage", st, 409)
	st["name"] = "Amazon"
	c.call("POST", "/backup-storage", st, 400)
	st["secret_access_key"] = "wrong"
	c.call("POST", "/backup-storage", st, 409)
	st["secret_access_key"] = "secret"
	stp := "/backup-storage/" + s(c.call("POST", "/backup-storage", st, 201), "id")
	delete(st, "secret_access_key")
	to := obj{"storage_id": s(c.call("PUT", stp, st, 200), "id"), "keep_on_host": false}
	newest := func() obj { return c.call("GET", "/backups", nil, 200)["items"].([]any)[0].(obj) }
	copied := func(state string) obj {
		for range 200 {
			if b := newest(); b["state"] == "ready" && b["copy"].(obj)["state"] == state {
				return b
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("the copy did not become ", state, newest())
		return nil
	}
	mock("fail-next", obj{"type": "upload_backup", "code": "upload_failed"})
	c.wait("jobs", s(c.call("POST", "/instances/"+instLobby+"/backups", to, 202), "id"), "succeeded")
	bkp = "/backups/" + s(copied("waiting"), "id")
	c.call("POST", bkp+"/copy", to, 200)
	if x := copied("ready"); x["on_host"] != false {
		t.Fatal(x)
	}
	c.call("POST", bkp+"/copy", to, 409)
	c.wait("batches", s(c.call("POST", bkp+"/restore", obj{"instance_id": instSurv, "confirm_name": "survival", "backup_first": false}, 202), "id"), "succeeded")
	st["bucket"] = "other"
	c.call("PUT", stp, st, 409)
	c.call("DELETE", stp, nil, 409)
	c.call("DELETE", stp+"?abandon_copies=true", nil, 204)
	c.call("DELETE", bkp, nil, 404)
	if x := c.call("GET", "/backup-storage", nil, 200)["items"].([]any); len(x) != 1 || x[0].(obj)["copies"] != 2.0 {
		t.Fatal(x)
	}

	// Updates
	news := c.call("GET", "/updates", nil, 200)
	if x := news["instances"].([]any); len(x) == 0 || news["control_plane"].(obj)["latest"] == nil {
		t.Fatal(news)
	}
	if x := c.call("POST", "/updates/check", nil, 202); x["checking"] != true {
		t.Fatal(x)
	}
	at = "/instances/" + instSurv
	if x := c.call("GET", at+"/versions", nil, 200)["items"].([]any); x[0].(obj)["stable"] != false || s(x[1], "version") != "26.3" {
		t.Fatal(x)
	}
	if x := c.call("GET", at+"/version-check?minecraft_version=26.3", nil, 200); x["new_image"] != true {
		t.Fatal(x)
	}
	to263 := obj{"minecraft_version": "26.3", "warning_seconds": 0}
	c.call("PUT", at+"/version", to263, 409)
	to263["accept_world_upgrade"] = true
	mock("fail-next", obj{"type": "configure_instance", "code": "health_check_failed"})
	if x := c.wait("batches", s(c.call("PUT", at+"/version", to263, 202), "id"), "failed"); x["rollback"] != "succeeded" {
		t.Fatal(x)
	}
	if x := c.call("GET", at, nil, 200); x["minecraft_version"] != "1.21.4" || x["state"] != "running" {
		t.Fatal(x)
	}
	c.wait("batches", s(c.call("PUT", at+"/version", to263, 202), "id"), "succeeded")
	if x := c.call("GET", at, nil, 200); x["minecraft_version"] != "26.3" {
		t.Fatal(x)
	}
	c.call("PUT", at+"/version", to263, 409)
	for _, x := range c.call("GET", "/backups", nil, 200)["items"].([]any) {
		if b := x.(obj); b["origin"] == "before_version_change" {
			c.wait("batches", s(c.call("POST", "/backups/"+s(b, "id")+"/restore", obj{"instance_id": instSurv, "confirm_name": "survival", "use_backup_version": true}, 202), "id"), "succeeded")
			break
		}
	}
	if x := c.call("GET", at, nil, 200); x["minecraft_version"] != "1.21.4" {
		t.Fatal(x)
	}

	// Schedules
	sc := obj{"name": "Two nightly", "target": obj{"type": "group", "id": g}, "cron": "0 4 * * *", "timezone": "America/Chicago"}
	sid := s(c.call("POST", "/schedules", sc, 201), "id")
	mock("schedules/"+sid+"/run", nil)
	run := c.call("GET", "/schedules/"+sid+"/runs", nil, 200)["items"].([]any)[0]
	c.wait("batches", s(run, "batch_id"), "succeeded")
	sc["action"] = "backup"
	c.call("PUT", "/schedules/"+sid, sc, 400)
	sc["keep"] = 1
	c.call("PUT", "/schedules/"+sid, sc, 200)
	kept := len(c.call("GET", "/backups", nil, 200)["items"].([]any))
	for range 2 {
		mock("schedules/"+sid+"/run", nil)
		runs := c.call("GET", "/schedules/"+sid+"/runs", nil, 200)["items"].([]any)
		c.wait("batches", s(runs[len(runs)-1], "batch_id"), "succeeded")
	}
	if n := len(c.call("GET", "/backups", nil, 200)["items"].([]any)); n != kept+2 {
		t.Fatal("backups kept", n-kept)
	}
	mock("fail-next", obj{"type": "backup", "code": "command_failed"})
	mock("schedules/"+sid+"/run", nil)
	runs := c.call("GET", "/schedules/"+sid+"/runs", nil, 200)["items"].([]any)
	if x := c.wait("batches", s(runs[len(runs)-1], "batch_id"), "failed")["jobs"].([]any); x[0].(obj)["state"] != "failed" || x[1].(obj)["state"] != "succeeded" {
		t.Fatal(x)
	}
	for _, x := range [][2]string{{"stop", "succeeded"}, {"stop", ""}, {"start", "succeeded"}, {"start", ""}} {
		sc["action"] = x[0]
		c.call("PUT", "/schedules/"+sid, sc, 200)
		mock("schedules/"+sid+"/run", nil)
		runs = c.call("GET", "/schedules/"+sid+"/runs", nil, 200)["items"].([]any)
		if last := runs[len(runs)-1].(obj); x[1] == "" {
			if last["reason"] != "wrong_state" {
				t.Fatal(x, last)
			}
		} else if b := c.wait("batches", s(last, "batch_id"), x[1]); b["kind"] != "group_"+x[0] {
			t.Fatal(b)
		}
	}
	sc["action"] = "command"
	c.call("PUT", "/schedules/"+sid, sc, 400)
	sc["command"] = "list"
	c.call("PUT", "/schedules/"+sid, sc, 200)
	mock("schedules/"+sid+"/run", nil)
	runs = c.call("GET", "/schedules/"+sid+"/runs", nil, 200)["items"].([]any)
	if last := runs[len(runs)-1].(obj); last["outcome"] != "started" || last["message"] == nil {
		t.Fatal(last)
	}
	sc["enabled"] = false
	if c.call("PUT", "/schedules/"+sid, sc, 200)["next_run_at"] != nil {
		t.Fatal("a paused schedule has a next run")
	}
	sc["cron"] = "nope nope * * *"
	c.call("PUT", "/schedules/"+sid, sc, 400)
	c.call("GET", "/schedules", nil, 200)
	c.call("DELETE", "/schedules/"+sid, nil, 204)
	c.call("DELETE", "/groups/"+g, nil, 204)
	mock("hosts/"+hostB+"/status", obj{"status": "offline"})
	c.call("POST", "/instances/"+instSurv+"/restart", obj{}, 409)
	mock("hosts/"+hostB+"/status", obj{"status": "online"})
	c.call("POST", "/hosts/"+hostB+"/agent-update", nil, 202)
	c.call("POST", "/hosts/"+hostB+"/agent-update", nil, 409)

	// Import, with a resumed upload
	imp := c.call("POST", "/imports", obj{"host_id": hostA, "content": "world", "filename": "old.zip", "size_bytes": 6}, 201)
	upload := "/uploads/" + s(imp, "id")
	tus := func(method, off, data string, want int) string {
		t.Helper()
		req, _ := http.NewRequest(method, c.base+upload, strings.NewReader(data))
		req.Header.Set("Tus-Resumable", "1.0.0")
		req.Header.Set("X-CSRF-Token", c.csrf)
		if off != "" {
			req.Header.Set("Upload-Offset", off)
			req.Header.Set("Content-Type", "application/offset+octet-stream")
		}
		res, err := c.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			b, _ := io.ReadAll(res.Body)
			t.Fatalf("%s upload: %d %s", method, res.StatusCode, b)
		}
		seen[method+" "+upload] = true
		return res.Header.Get("Upload-Offset")
	}
	tus("PATCH", "0", "abc", 204)
	if off := tus("HEAD", "", "", 200); off != "3" {
		t.Fatal("offset", off)
	}
	tus("PATCH", "0", "abc", 409)
	tus("PATCH", "3", "def", 204)
	time.Sleep(20 * time.Millisecond)
	c.call("GET", "/imports/"+s(imp, "id"), nil, 200)
	c.call("GET", "/imports", nil, 200)
	in := obj{"name": "old-world", "template_id": tplPaper, "exposure": "proxy_only", "eula_accepted": true}
	c.call("POST", "/imports/"+s(imp, "id")+"/deploy", in, 409)
	in["accept_world_upgrade"] = true
	c.wait("jobs", s(c.call("POST", "/imports/"+s(imp, "id")+"/deploy", in, 202), "job", "id"), "succeeded")
	c.call("DELETE", "/imports/"+s(imp, "id"), nil, 204)

	// Worlds from CurseForge
	if l := c.call("GET", "/worlds?q=lighthouse", nil, 200)["items"].([]any); len(l) != 1 {
		t.Fatal(l)
	}
	if l := c.call("GET", "/worlds/versions?project_id=300001", nil, 200)["items"].([]any); len(l) != 3 {
		t.Fatal(l)
	}
	world := func(version string, want int) string {
		t.Helper()
		out := c.call("POST", "/imports", obj{"host_id": hostA, "content": "world", "curseforge": obj{"project_id": "300001", "version_id": version}}, want)
		id, _ := out["id"].(string)
		return id
	}
	world("1", 409)
	world("2", 409)
	fromCurse := world("3", 201)
	c.wait("imports", fromCurse, "ready")
	c.wait("jobs", s(c.call("POST", "/imports/"+fromCurse+"/deploy", obj{"name": "lighthouse", "exposure": "proxy_only", "eula_accepted": true}, 202), "job", "id"), "succeeded")
	fromCurse = world("3", 201)
	c.wait("imports", fromCurse, "ready")
	c.call("POST", "/imports/"+fromCurse+"/replace-world", obj{"instance_id": instLobby, "confirm_name": "other"}, 409)
	mock("fail-next", obj{"type": "replace_world", "code": "config_rolled_back"})
	replace := obj{"instance_id": instLobby, "confirm_name": "lobby", "warning_seconds": 0}
	c.wait("batches", s(c.call("POST", "/imports/"+fromCurse+"/replace-world", replace, 202), "id"), "failed")
	c.wait("imports", fromCurse, "ready")
	c.wait("batches", s(c.call("POST", "/imports/"+fromCurse+"/replace-world", replace, 202), "id"), "succeeded")
	c.wait("imports", fromCurse, "consumed")

	if jobs := c.call("GET", "/jobs?limit=2", nil, 200); len(jobs["items"].([]any)) != 2 || jobs["next_cursor"] == nil {
		t.Fatal(jobs)
	}
	c.call("GET", "/audit-events?action=deployInstance", nil, 200)
	if l, _ := events.ReadString('\n'); l != "\n" {
		t.Fatalf("unexpected event start %q", l)
	}
	if l, _ := events.ReadString('\n'); !strings.HasPrefix(l, "event: ") {
		t.Fatalf("no events arrived: %q", l)
	}

	// Modpacks
	if l := c.call("GET", "/modpacks?q=cobble", nil, 200)["items"].([]any); len(l) != 1 {
		t.Fatal(l)
	}
	if l := c.call("GET", "/modpacks?kind=server", nil, 200)["items"].([]any); len(l) != 2 {
		t.Errorf("servers: %v", l)
	}
	if l := c.call("GET", "/projects?kind=mod", nil, 200)["items"].([]any); len(l) != 5 {
		t.Errorf("mods: %v", l)
	}
	c.call("GET", "/projects?kind=mod&software=paper", nil, 400)
	c.call("GET", "/modpacks/versions?source=modrinth&project_id=mockpack1", nil, 200)
	c.call("GET", "/modpacks/contents?source=modrinth&project_id=mockpack1&version_id=quilt", nil, 409)
	c.call("GET", "/modpacks/contents?source=modrinth&project_id=mockpack1&version_id=2.0", nil, 200)
	packed := obj{"source": "modrinth", "project_id": "mockpack1", "version_id": "2.0", "name": "packed", "host_id": c.call("GET", "/hosts", nil, 200)["items"].([]any)[1].(obj)["id"],
		"exposure": "proxy_only", "eula_accepted": true, "memory_mb": 512}
	if e := c.call("POST", "/modpack-servers", packed, 409); e["code"] != "plugin_manual_download" {
		t.Fatal(e)
	}
	packed["leave_out"] = []obj{{"source": "manual", "project_id": "Handmade-1.0.0.jar"}}
	made := c.call("POST", "/modpack-servers", packed, 202)
	c.wait("jobs", s(made["job"].(obj), "id"), "succeeded")
	if p := c.call("GET", "/instances/"+s(made["instance"].(obj), "id")+"/plugins", nil, 200); p["modpack"] == nil || len(p["items"].([]any)) != 2 {
		t.Fatal(p)
	}

	// Another version of a modpack
	packed["version_id"], packed["name"] = "1.0", "older"
	made = c.call("POST", "/modpack-servers", packed, 202)
	c.wait("jobs", s(made["job"].(obj), "id"), "succeeded")
	updated := "/instances/" + s(made["instance"].(obj), "id")
	for range 400 { // the job ends a moment before the server is free
		if c.call("GET", updated, nil, 200)["active_job_id"] == nil {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if l := c.call("GET", updated+"/modpack-versions", nil, 200)["items"].([]any); len(l) != 2 {
		t.Error(l)
	}
	if l := c.call("GET", updated+"/modpack-update?version_id=2.0", nil, 200); len(l["removed"].([]any)) != 1 {
		t.Error(l)
	}
	c.call("GET", updated+"/modpack-update?version_id=quilt", nil, 409)
	c.call("GET", updated+"/modpack-update?version_id=1.0", nil, 409)
	c.wait("batches", s(c.call("POST", updated+"/modpack-update", obj{"version_id": "2.0"}, 202), "id"), "succeeded")
	if p := c.call("GET", updated+"/plugins", nil, 200); p["modpack"].(obj)["version_name"] != "2.0" || len(p["items"].([]any)) != 2 {
		t.Error(p)
	}

	// A server pack, with a resumed upload
	sent := c.call("POST", "/modpack-files", obj{"file_name": "Creatures.zip", "size_bytes": 6}, 201)
	upload = "/modpack-files/" + s(sent, "id")
	tus("PATCH", "0", "abc", 204)
	c.call("GET", upload, nil, 404)
	if off := tus("HEAD", "", "", 200); off != "3" {
		t.Fatal("offset", off)
	}
	tus("PATCH", "3", "def", 204)
	if f := c.call("GET", upload, nil, 200); f["complete"] != true {
		t.Fatal(f)
	}
	c.call("GET", "/modpacks/contents?source=upload&project_id=Creatures.zip&version_id="+s(sent, "id"), nil, 200)
	delete(packed, "leave_out")
	packed["source"], packed["project_id"], packed["version_id"], packed["name"] = "upload", "Creatures.zip", s(sent, "id"), "creatures"
	c.wait("jobs", s(c.call("POST", "/modpack-servers", packed, 202)["job"].(obj), "id"), "succeeded")

	// Bedrock
	pocket := obj{"name": "pocket", "template_id": tplBedrock, "host_id": hostA, "exposure": "proxy_only", "eula_accepted": true, "memory_mb": 512}
	c.call("POST", "/instances", pocket, 409)
	pocket["exposure"], pocket["host_port"] = "direct", 19132
	made = c.call("POST", "/instances", pocket, 202)
	c.wait("jobs", s(made["job"].(obj), "id"), "succeeded")
	addons := "/instances/" + s(made["instance"].(obj), "id") + "/addons"
	addPack := func(body string, want int) {
		t.Helper()
		req, _ := http.NewRequest("POST", c.base+addons+"?file_name=x.mcpack", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("X-CSRF-Token", c.csrf)
		res, err := c.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatal(res.Status)
		}
	}
	addPack("nothing", 409)
	var pack bytes.Buffer
	z := zip.NewWriter(&pack)
	w, _ := z.Create("manifest.json")
	io.WriteString(w, `{"header":{"name":"Dragons","uuid":"11111111-1111-4111-8111-111111111111","version":[1,2,0]},"modules":[{"type":"data","uuid":"22222222-2222-4222-8222-222222222222","version":[1,0,0]}]}`)
	z.Close()
	addPack(pack.String(), 200)
	seen["POST "+addons] = true
	if l := c.call("GET", "/addons?q=dragons", nil, 200)["items"].([]any); len(l) != 1 {
		t.Fatal(l)
	}
	if l := c.call("GET", "/addons/versions?project_id=400001", nil, 200)["items"].([]any); len(l) != 3 {
		t.Fatal(l)
	}
	for version, want := range map[string]int{"1": 409, "2": 409, "3": 200, "4": 404} {
		c.call("POST", strings.TrimSuffix(addons, "addons")+"addon-downloads", obj{"project_id": "400001", "version_id": version}, want)
	}
	// A new server with an add-on
	keptFile := c.call("POST", "/addon-file-downloads", obj{"project_id": "400001", "version_id": "3"}, 201)
	c.call("POST", "/addon-file-downloads", obj{"url": "https://www.curseforge.com/api/v1/mods/1/files/2/download"}, 409)
	c.call("POST", "/addon-file-downloads", obj{"url": "https://example.com/dragons.mcaddon"}, 201)
	req, _ := http.NewRequest("POST", c.base+"/addon-files?file_name=x.mcpack", bytes.NewReader(pack.Bytes()))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-CSRF-Token", c.csrf)
	res, err = c.http.Do(req)
	if err != nil || res.StatusCode != 201 {
		t.Fatal(err, res)
	}
	res.Body.Close()
	seen["POST /addon-files"] = true
	pocket["name"], pocket["host_port"], pocket["beta_apis"] = "island", 19133, true
	pocket["addons"] = []obj{{"sha256": strings.Repeat("0", 64), "file_name": "gone.mcaddon"}}
	c.call("POST", "/instances", pocket, 409)
	pocket["addons"] = []obj{{"sha256": keptFile["sha256"], "file_name": keptFile["file_name"]}}
	made = c.call("POST", "/instances", pocket, 202)
	c.wait("jobs", s(made["job"].(obj), "id"), "succeeded")
	if a := c.call("GET", "/instances/"+s(made["instance"].(obj), "id")+"/addons", nil, 200); len(a["items"].([]any)) != 1 || a["restart_needed"] != false || a["beta_apis"] != "on" {
		t.Fatal(a)
	}
	one := addons + "/11111111-1111-4111-8111-111111111111"
	c.call("PUT", one, obj{"enabled": false}, 200)
	c.call("POST", strings.TrimSuffix(addons, "addons")+"beta-apis", nil, 200)
	if a := c.call("GET", addons, nil, 200); a["restart_needed"] != true || a["beta_apis"] != "waiting" {
		t.Fatal(a)
	}
	c.call("DELETE", one, nil, 200)
	if a := c.call("POST", strings.TrimSuffix(addons, "addons")+"commands", obj{"command": "list"}, 200); a["output"] != nil {
		t.Fatal(a)
	}

	// Another host, and a copy
	away := "/instances/" + instSurv + "/move"
	c.call("POST", "/instances/"+instProxy+"/move", obj{"host_id": hostB}, 409)
	c.call("POST", away, obj{"host_id": hostB}, 409)
	c.call("POST", away, obj{"host_id": hostA}, 409) // the proxy restarts too
	mock("fail-next", obj{"type": "deploy", "code": "health_check_failed"})
	if x := c.wait("batches", s(c.call("POST", away, obj{"host_id": hostA, "confirm_restarts": true}, 202), "id"), "failed"); x["rollback"] != "succeeded" {
		t.Fatal(x)
	}
	if x := c.call("GET", "/instances/"+instSurv, nil, 200); x["host_id"] != hostB || x["state"] != "running" {
		t.Fatal(x)
	}
	c.wait("batches", s(c.call("POST", away, obj{"host_id": hostA, "confirm_restarts": true}, 202), "id"), "succeeded")
	if x := c.call("GET", "/instances/"+instSurv, nil, 200); x["host_id"] != hostA || x["state"] != "running" {
		t.Fatal(x)
	}
	twin := c.call("POST", "/instances/"+instSurv+"/copy", obj{"name": "twin", "host_id": hostB, "exposure": "direct", "host_port": 25570}, 202)
	c.wait("batches", s(twin["batch"].(obj), "id"), "succeeded")
	if x := c.call("GET", "/instances/"+s(twin["instance"].(obj), "id"), nil, 200); x["host_id"] != hostB || x["state"] != "running" || x["host_port"] != float64(25570) {
		t.Fatal(x)
	}

	// Every operation in the contract must have been called.
	k, _ := speccheck.New(contracts.API)
	for path, item := range k.Doc.Paths.Map() {
		for method, op := range item.Operations() {
			found := false
			for call := range seen {
				m, p, _ := strings.Cut(call, " ")
				found = found || m == method && samePath(path, p)
			}
			if !found {
				t.Errorf("%s was never called", op.OperationID)
			}
		}
	}
}

func samePath(pattern, path string) bool {
	a, b := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] && !strings.HasPrefix(a[i], "{") {
			return false
		}
	}
	return true
}

// A job that runs during a reset must not touch the new sample data or crash.
func TestResetDuringJob(t *testing.T) {
	url, login, _ := setup(t)
	c := login("admin")
	for range 5 {
		r := c.call("POST", "/instances", obj{"name": "extra", "template_id": tplPaper, "host_id": hostA, "exposure": "proxy_only", "eula_accepted": true,
			"proxy": obj{"proxy_id": instProxy, "alias": "extra", "confirm_restarts": true}}, 202)
		c.wait("batches", s(r, "batch", "id"), "succeeded")
		// The second job looks up a server that the sample data does not have.
		g := c.call("POST", "/groups", obj{"name": "Two", "instance_ids": []string{instLobby, s(r, "instance", "id")}}, 201)
		c.call("POST", "/groups/"+s(g, "id")+"/restart", obj{}, 202)
		res, err := http.Post(url+"/__mock/reset", "", nil)
		if err != nil || res.StatusCode != 204 {
			t.Fatal(res, err)
		}
		c = login("admin")
		time.Sleep(20 * time.Millisecond)
		if i := c.call("GET", "/instances/"+instLobby, nil, 200); i["state"] != "running" || i["active_job_id"] != nil {
			t.Fatal(i)
		}
	}
}

// Only a server can be suggested for an entry in a proxy's list, never a proxy.
func TestKnownServerIsNotAProxy(t *testing.T) {
	m := newMock(time.Millisecond)
	p := m.find("proxies", instProxy)
	port := toInt(m.find("instances", instProxy)["host_port"])
	entry := func(port int) any {
		p["backends"] = []obj{{"id": newID(), "alias": "x", "default_order": nil, "server_id": nil, "address": "localhost", "port": port, "host_id": hostA}}
		return m.proxyView(p)["backends"].([]obj)[0]["known_server_id"]
	}
	if id := entry(port); id != nil {
		t.Fatal("suggested a proxy", id)
	}
	lobby := m.find("instances", instLobby)
	lobby["host_id"], lobby["host_port"] = hostA, 25599
	if id := entry(25599); id != instLobby {
		t.Fatal("did not find the server", id)
	}
}
