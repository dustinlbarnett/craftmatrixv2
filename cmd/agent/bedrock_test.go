package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"craftmatrix/internal/agent/ops/engine"
)

// addonFile is a .mcaddon file with a behavior pack and a resource pack that belong
// together.
func addonFile(t *testing.T, version string) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, text := range map[string]string{
		"BP/manifest.json": `{"header":{"name":"Trees","description":"More trees","uuid":"` + packA + `","version":[` + version + `]},"modules":[{"type":"script"}],
			"dependencies":[{"uuid":"` + packB + `","version":[1,0,0]},{"module_name":"@minecraft/server","version":"2.0.0-beta"}]}`,
		"BP/scripts/main.js": "// " + version,
		"RP/manifest.json":   `{"header":{"name":"Trees RP","uuid":"` + packB + `","version":[` + version + `]},"modules":[{"type":"resources"}]}`,
	} {
		w, err := z.Create(name)
		must(t, err)
		io.WriteString(w, text)
	}
	must(t, z.Close())
	return b.Bytes()
}

const (
	packA = "aaaaaaaa-0000-4000-8000-000000000001"
	packB = "bbbbbbbb-0000-4000-8000-000000000002"
)

func TestBedrock(t *testing.T) {
	a := start(t)
	id := newID(90)
	defer wipe(t, id)
	s := with(spec(id, a.port+1), func(o obj) {
		o["software"], o["minecraft_version"], o["image"] = "bedrock", "1.26.71.1", "localhost/cm-test-bedrock"
		o["settings"] = obj{"motd": "Our island", "max_players": 7, "whitelist_enabled": true, "player_address": "192.0.2.7", "properties": obj{"allow-cheats": "true"}}
	})
	a.call(400, "PUT", "/operations/00000000-0000-4000-8000-999999999999", deploy(id, with(s, func(o obj) { o["settings"] = obj{"pvp": true} })))
	d := deploy(id, s)
	d["initial_whitelist"] = []string{"Big Alex 77"}
	a.ok(d)
	want(t, "server.properties", file(t, id, "/data/server.properties"), "server-name=Our island\n", "max-players=7\n", "allow-list=true\n", "allow-cheats=true\n",
		"server-public-ip=192.0.2.7", "level-name=world\n")
	if p := a.exec(id, "sh", "-c", "stat -c %u /data /data/worlds/world/level.dat"); p != "1000\n1000" {
		t.Errorf("the files belong to %q", p)
	}
	eventually(t, 15*time.Second, func() error {
		_, err := a.try("GET", "/status", nil)
		return err
	})
	a.wantState(id, "running", "running")

	// Players.
	players := func() obj { return a.call(200, "GET", "/instances/"+id+"/players", nil) }
	change := func(action, name string) obj {
		return obj{"action": "manage_players", "instance_id": id, "changes": []obj{{"action": action, "name": name}}}
	}
	if w := players()["whitelist"].([]any); len(w) != 1 || w[0] != "Big Alex 77" {
		t.Errorf("the allowlist is %v", w)
	}
	a.ok(change("operator_add", "steve")) // known from the log
	a.fails("command_failed", change("operator_add", "Big Alex 77"))
	if o := players()["operators"].([]any); len(o) != 1 || o[0] != "steve" {
		t.Errorf("the operators are %v", o)
	}
	want(t, "permissions.json", file(t, id, "/data/permissions.json"), `"xuid": "2535400000000001"`)
	want(t, "the log", a.logs(id), "Command: allowlist reload", "Command: permission reload")

	// Add-ons.
	path := "/instances/" + id + "/addons"
	send := func(status int, content []byte) obj {
		t.Helper()
		return a.call(status, "POST", path+"?file_name=trees.mcaddon&size_bytes="+strconv.Itoa(len(content)), content)
	}
	if e := send(400, []byte("hello")); e["code"] != "archive_invalid" {
		t.Errorf("got %v", e)
	}
	only := func(list obj) obj {
		t.Helper()
		items := list["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("got %v", list)
		}
		return items[0].(obj)
	}
	list := send(200, addonFile(t, "1,0,0"))
	if x := only(list); x["name"] != "Trees" || x["enabled"] != true || x["needs_beta_apis"] != true || x["missing_packs"] != 0.0 || list["restart_needed"] != true || list["beta_apis"] != "off" {
		t.Errorf("got %v", list)
	}
	if list = a.call(200, "POST", "/instances/"+id+"/beta-apis", nil); list["beta_apis"] != "waiting" {
		t.Errorf("got %v", list)
	}
	a.ok(obj{"action": "restart", "instance_id": id, "warning_seconds": 0})
	want(t, "the log", a.logs(id), "Quit correctly", "Pack "+packA+" of type behavior", "Pack "+packB+" of type resource", "Experiment gametest")
	if list = a.call(200, "GET", path, nil); list["beta_apis"] != "on" || list["restart_needed"] != false {
		t.Errorf("got %v", list)
	}

	// A backup while it runs has the files as the server listed them.
	const backup = "33333333-3333-4333-8333-333333333390"
	a.wantSteps(a.ok(obj{"action": "backup", "instance_id": id, "backup_id": backup}), "pause_saving copy_files resume_saving")
	if db := file(t, id, "/data/worlds/world/db/000001.log"); !strings.HasSuffix(db, "later") {
		t.Errorf("the world is %q", db)
	}

	// A new version, and then off.
	if x := only(send(200, addonFile(t, "2,0,0"))); x["version"] != "2.0.0" || x["enabled"] != true {
		t.Errorf("got %v", x)
	}
	if x := only(a.call(200, "PUT", path+"/"+packA, obj{"enabled": false})); x["enabled"] != false {
		t.Errorf("got %v", x)
	}
	folders := func() string { return a.exec(id, "sh", "-c", "ls /data/worlds/world/behavior_packs | wc -l") }
	if n := folders(); n != "2" { // the server may still use the old version
		t.Errorf("%s folders", n)
	}
	o := a.ok(obj{"action": "configure_instance", "instance_id": id, "spec": with(s, func(o obj) { o["minecraft_version"] = "1.26.72.1" }), "start": true, "warning_seconds": 0})
	a.wantSteps(o, "warn_players (save_world) stop write_config create_container start health_check")
	if n := folders(); n != "1" {
		t.Errorf("%s folders", n)
	}
	if log := a.logs(id); strings.Contains(log, "Pack ") || !strings.Contains(log, "Version: 1.26.72.1") {
		t.Errorf("the log is\n%s", log)
	}

	// A version that does not start is undone.
	a.fails("config_rolled_back", obj{"action": "configure_instance", "instance_id": id, "spec": with(s, func(o obj) { o["minecraft_version"] = "1.26.72.666" }), "start": true, "warning_seconds": 0})
	want(t, "the log", a.logs(id), "Version: 1.26.72.1")

	// The backup brings the first version of the add-on back, and it is on.
	a.ok(obj{"action": "restore_backup", "instance_id": id, "backup_id": backup, "warning_seconds": 0, "revision": 1})
	if x := only(a.call(200, "GET", path, nil)); x["version"] != "1.0.0" || x["enabled"] != true {
		t.Errorf("got %v", x)
	}
	if db := file(t, id, "/data/worlds/world/db/000001.log"); strings.Contains(db, "later") || a.exec(id, "ls", "/data/worlds/world/db") != "000001.log" {
		t.Errorf("the backup has what the server wrote after it was ready: %q", db)
	}

	if list = a.call(200, "DELETE", path+"/"+packA, nil); len(list["items"].([]any)) != 0 {
		t.Errorf("got %v", list)
	}
	a.call(404, "DELETE", path+"/"+packA, nil)
	a.wantSteps(a.ok(obj{"action": "stop", "instance_id": id, "warning_seconds": 0}), "warn_players (save_world) stop")
	a.wantState(id, "stopped", "stopped")
}

// TestBedrockOnLAN looks for servers the way a game in the local network does.
func TestBedrockOnLAN(t *testing.T) {
	a := start(t)
	made := func(n int, name string, lan bool) (string, obj) {
		id := newID(94 + n)
		s := with(spec(id, a.port+n), func(o obj) {
			o["software"], o["minecraft_version"], o["image"] = "bedrock", "1.26.71.1", "localhost/cm-test-bedrock"
			o["settings"] = obj{"motd": name, "lan_visible": lan}
		})
		t.Cleanup(func() { wipe(t, id) })
		a.ok(deploy(id, s))
		return id, s
	}
	c, err := net.Dial("udp4", "127.0.0.1:7551")
	must(t, err)
	defer c.Close()
	found := func(want string) {
		t.Helper()
		eventually(t, 20*time.Second, func() error {
			var names []string
			c.Write([]byte("anyone here?"))
			b := make([]byte, 100)
			for {
				c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
				n, err := c.Read(b)
				if err != nil {
					break
				}
				names = append(names, string(b[:n]))
			}
			slices.Sort(names)
			if got := strings.Join(names, " "); got != want {
				return fmt.Errorf("found %q and not %q", got, want)
			}
			return nil
		})
	}
	made(1, "hidden", false)
	one, _ := made(2, "one", true)
	two, s := made(3, "two", true)
	found("one two")
	a.ok(obj{"action": "stop", "instance_id": one, "warning_seconds": 0})
	found("two")
	a.ok(obj{"action": "configure_instance", "instance_id": two, "spec": with(s, func(o obj) { o["settings"] = obj{"motd": "two"} }), "start": true, "warning_seconds": 0})
	a.ok(obj{"action": "start", "instance_id": one})
	found("one")
}

// TestNewBedrockWithAddons makes a server whose world has add-ons from the
// first start on.
func TestNewBedrockWithAddons(t *testing.T) {
	a := start(t)
	id := newID(92)
	defer wipe(t, id)
	s := with(spec(id, a.port+2), func(o obj) {
		o["software"], o["minecraft_version"], o["image"] = "bedrock", "1.26.71.1", "localhost/cm-test-bedrock"
		o["settings"] = obj{"motd": "Our island"}
	})
	with := func(files ...obj) obj {
		o := deploy(id, s)
		o["addons"], o["beta_apis"] = files, true
		return o
	}
	a.fails("plugin_file_missing", with(obj{"file_name": "gone.mcaddon", "sha256": strings.Repeat("0", 64)}))
	a.fails("archive_invalid", with(a.storeAddon("bad.mcaddon", []byte("hello"))))
	o := a.ok(with(a.storeAddon("trees.mcaddon", addonFile(t, "1,0,0")), a.storeAddon("trees2.mcaddon", addonFile(t, "2,0,0"))))
	a.wantSteps(o, "pull_image create_volume unpack write_config create_container start health_check turn_on_beta_apis")
	want(t, "the log", a.logs(id), "Quit correctly", "Pack "+packA+" of type behavior", "Pack "+packB+" of type resource", "Experiment gametest")
	list := a.call(200, "GET", "/instances/"+id+"/addons", nil)
	items := list["items"].([]any)
	if len(items) != 1 || items[0].(obj)["version"] != "2.0.0" || items[0].(obj)["file_name"] != "trees2.mcaddon" || list["beta_apis"] != "on" || list["restart_needed"] != false {
		t.Errorf("got %v", list)
	}
	if n := a.exec(id, "sh", "-c", "ls /data/worlds/world/behavior_packs | wc -l; stat -c %u /data/worlds /data/worlds/world/behavior_packs"); n != "1\n1000\n1000" {
		t.Errorf("the folders are %q", n)
	}
	a.wantState(id, "running", "running")
}

// storeAddon sends an add-on for a new server and returns how the deploy names it.
func (a *agent) storeAddon(name string, content []byte) obj {
	a.t.Helper()
	sum := fmt.Sprintf("%x", sha256.Sum256(content))
	a.call(204, "PUT", "/addon-files/"+sum, content)
	return obj{"file_name": name, "sha256": sum}
}

// TestRealBedrock runs the server from Mojang with an add-on whose script needs
// Beta APIs. The stand-in of TestBedrock cannot show that the server really
// loads what the agent puts into the world. Minecraft's online services are off.
func TestRealBedrock(t *testing.T) {
	const image = "localhost/cm-test-realbedrock"
	a := start(t)
	id := newID(91)
	if engineCall(t, "GET", "/images/"+image+"/json", nil) != 200 {
		t.Skip("the image " + image + " was not built")
	}
	defer wipe(t, id)
	a.ok(deploy(id, with(spec(id, a.port+1), func(o obj) {
		o["software"], o["minecraft_version"], o["image"], o["memory_mb"] = "bedrock", "1.26.71.1", image, 2048
		o["settings"] = obj{"motd": "Our island", "max_players": 7, "player_address": "192.0.2.7"}
	})))
	eventually(t, 30*time.Second, func() error {
		_, err := a.try("GET", "/status", nil)
		return err
	})
	a.wantState(id, "running", "running")

	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, text := range map[string]string{
		"BP/manifest.json": `{"format_version":2,"header":{"name":"Hello","description":"Says hello","uuid":"` + packA + `","version":[1,0,0],"min_engine_version":[1,21,0]},
			"modules":[{"type":"script","language":"javascript","entry":"scripts/main.js","uuid":"aaaaaaaa-0000-4000-8000-000000000003","version":[1,0,0]}],
			"dependencies":[{"uuid":"` + packB + `","version":[1,0,0]},{"module_name":"@minecraft/server","version":"beta"}]}`,
		"BP/scripts/main.js": `import { system } from "@minecraft/server"; system.run(() => console.warn("hello from the add-on"));`,
		"RP/manifest.json": `{"format_version":2,"header":{"name":"Hello RP","description":"Nothing","uuid":"` + packB + `","version":[1,0,0],"min_engine_version":[1,21,0]},
			"modules":[{"type":"resources","uuid":"bbbbbbbb-0000-4000-8000-000000000003","version":[1,0,0]}]}`,
	} {
		w, err := z.Create(name)
		must(t, err)
		io.WriteString(w, text)
	}
	must(t, z.Close())
	path := "/instances/" + id + "/addons"
	list := a.call(200, "POST", path+"?file_name=hello.mcaddon&size_bytes="+strconv.Itoa(b.Len()), b.Bytes())
	if x := list["items"].([]any)[0].(obj); x["needs_beta_apis"] != true || x["enabled"] != true {
		t.Errorf("got %v", list)
	}
	a.call(200, "POST", "/instances/"+id+"/beta-apis", nil)
	a.ok(obj{"action": "restart", "instance_id": id, "warning_seconds": 0})
	eventually(t, 30*time.Second, func() error {
		if log := a.logs(id); !strings.Contains(log, "hello from the add-on") {
			return errors.New("the script did not run:\n" + log)
		}
		return nil
	})
	if list = a.call(200, "GET", path, nil); list["beta_apis"] != "on" || list["restart_needed"] != false {
		t.Errorf("got %v", list)
	}

	const backup = "33333333-3333-4333-8333-333333333391"
	a.wantSteps(a.ok(obj{"action": "backup", "instance_id": id, "backup_id": backup}), "pause_saving copy_files resume_saving")
	a.ok(obj{"action": "manage_players", "instance_id": id, "changes": []obj{{"action": "whitelist_add", "name": "Big Alex 77"}}})
	a.ok(obj{"action": "restore_backup", "instance_id": id, "backup_id": backup, "warning_seconds": 0, "revision": 1})
	a.wantState(id, "running", "running")
	eventually(t, 30*time.Second, func() error {
		if log := a.logs(id); !strings.Contains(log, "hello from the add-on") {
			return errors.New("the script did not run after the backup was restored:\n" + log)
		}
		return nil
	})
	a.ok(obj{"action": "stop", "instance_id": id, "warning_seconds": 0})

	// A new server runs the add-on from the start.
	second := newID(93)
	defer wipe(t, second)
	made := deploy(second, with(spec(second, a.port+3), func(o obj) {
		o["software"], o["minecraft_version"], o["image"], o["memory_mb"] = "bedrock", "1.26.71.1", image, 2048
		o["settings"] = obj{"motd": "Another island"}
	}))
	made["addons"], made["beta_apis"] = []obj{a.storeAddon("hello.mcaddon", b.Bytes())}, true
	a.ok(made)
	eventually(t, 30*time.Second, func() error {
		if log := a.logs(second); !strings.Contains(log, "hello from the add-on") {
			return errors.New("the script did not run on the new server:\n" + log)
		}
		return nil
	})
	if list = a.call(200, "GET", "/instances/"+second+"/addons", nil); list["beta_apis"] != "on" || list["restart_needed"] != false {
		t.Errorf("got %v", list)
	}
}

// TestBedrockFriends runs the real MCXboxBroadcast beside a server. It cannot
// sign in, so this is about when it runs and what it can reach.
func TestBedrockFriends(t *testing.T) {
	a := start(t)
	id := newID(98)
	helper := "cm-" + id + "-friends"
	drop := func() {
		engineCall(t, "DELETE", "/containers/"+helper+"?force=true", nil)
		engineCall(t, "DELETE", "/volumes/"+helper, nil)
	}
	drop()
	t.Cleanup(drop)
	defer wipe(t, id)
	s := with(spec(id, a.port+1), func(o obj) {
		o["software"], o["minecraft_version"], o["image"] = "bedrock", "1.26.71.1", "localhost/cm-test-bedrock"
		o["settings"] = obj{"motd": "Our island", "friend_visible": true}
	})
	exists := func(path string, want bool) {
		t.Helper()
		eventually(t, 90*time.Second, func() error {
			if status := engineCall(t, "GET", path, nil); (status == 200) != want {
				return fmt.Errorf("%s: status %d", path, status)
			}
			return nil
		})
	}
	container, volume := "/containers/"+helper+"/json", "/volumes/"+helper
	account := func() string {
		return a.call(200, "GET", "/instances/"+id+"/friend-account", nil)["state"].(string)
	}
	reaches := func() {
		t.Helper()
		exists(container, true)
		eventually(t, 30*time.Second, func() error {
			lines, err := engine.New(os.Getenv("CM_TEST_SOCKET")).Logs(t.Context(), helper, 1000)
			if err != nil {
				return err // it is just being replaced
			}
			log := strings.Join(lines, "\n")
			if strings.Contains(log, "Failed to ping server") {
				t.Fatalf("it does not find the server:\n%s", log)
			}
			if !strings.Contains(log, "Starting SessionManager") {
				return errors.New("it has not started yet")
			}
			return nil
		})
	}
	a.ok(deploy(id, s))
	reaches()
	if got := account(); got == "off" || got == "stopped" || got == "failed" {
		t.Errorf("the state is %s", got)
	}

	// It belongs to one run of the server, and the sign-in to the server.
	a.ok(obj{"action": "restart", "instance_id": id, "warning_seconds": 0})
	reaches()
	a.ok(obj{"action": "stop", "instance_id": id, "warning_seconds": 0})
	exists(container, false)
	exists(volume, true)
	if got := account(); got != "stopped" {
		t.Errorf("the state is %s", got)
	}
	a.ok(obj{"action": "start", "instance_id": id})
	reaches()
	a.call(200, "POST", "/instances/"+id+"/friend-account", obj{"forget": true})
	reaches()

	off := with(s, func(o obj) { o["settings"] = obj{"motd": "Our island"} })
	a.ok(obj{"action": "configure_instance", "instance_id": id, "spec": off, "start": true, "warning_seconds": 0})
	exists(container, false)
	exists(volume, false)
	if got := account(); got != "off" {
		t.Errorf("the state is %s", got)
	}

	a.ok(obj{"action": "configure_instance", "instance_id": id, "spec": s, "start": true, "warning_seconds": 0})
	reaches()
	a.ok(obj{"action": "remove", "instance_id": id, "warning_seconds": 0})
	exists(container, false)
	exists(volume, false)
}
