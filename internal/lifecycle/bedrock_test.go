package lifecycle

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/apitest"
	"craftmatrix/internal/platform/httpapi"
)

func addonFile(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, err := z.Create("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(w, `{"format_version":2,"header":{"name":"Dragons","description":"More dragons","uuid":"11111111-1111-4111-8111-111111111111","version":[1,2,0]},
		"modules":[{"type":"data","uuid":"22222222-2222-4222-8222-222222222222","version":[1,0,0]}]}`)
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// fakeAddons stands in for CurseForge.
type fakeAddons struct {
	t      *testing.T
	path   string
	err    error
	agents jobs.Agents
}

func (a *fakeAddons) FetchAddon(_ context.Context, from AddonDownload) (string, string, error) {
	if a.err != nil {
		return "", "", a.err
	}
	if from != (AddonDownload{ProjectID: "70", VersionID: "7001"}) && from != (AddonDownload{URL: "https://example.com/x?key=secret"}) {
		a.t.Error("asked for", from)
	}
	a.path = filepath.Join(a.t.TempDir(), "file")
	return a.path, "dragons.mcaddon", os.WriteFile(a.path, addonFile(a.t), 0o600)
}

func (a *fakeAddons) CheckAddons([]AddonFile) error { return a.err }

// SendAddons does what M9 does with files that it keeps.
func (a *fakeAddons) SendAddons(ctx context.Context, hostID string, files []AddonFile) error {
	c, err := a.agents.Client(ctx, hostID)
	if err != nil {
		return err
	}
	res, err := c.Send(ctx, "PUT", "/addon-files/"+files[0].SHA256, bytes.NewReader(addonFile(a.t)), http.Header{"Content-Type": {"application/octet-stream"}})
	if err == nil {
		res.Body.Close()
	}
	return err
}

func TestNewBedrockWithAddons(t *testing.T) {
	f := setup(t)
	f.Versions = &fakeVersions{}
	host, _ := f.host(t, "one", "10.0.0.1")
	hash := sha256.Sum256(addonFile(t))
	with := func(template string, more obj) obj {
		b := f.body("pocket", template, host, direct(19132))
		b["addons"] = []obj{{"sha256": hex.EncodeToString(hash[:]), "file_name": "dragons.mcaddon"}}
		for k, v := range more {
			b[k] = v
		}
		return b
	}
	f.Fails(t, "source_unavailable", "POST", "/instances", with(f.bedrock, nil))
	files := &fakeAddons{t: t, agents: f.Agents}
	f.Addons = files
	f.Fails(t, "unsupported_software", "POST", "/instances", with(f.paper, nil))
	f.Fails(t, "invalid_request", "POST", "/instances", with(f.bedrock, obj{"addons": []obj{}, "beta_apis": true}))
	f.Fails(t, "invalid_request", "POST", "/instances", with(f.bedrock, obj{"volume_id": host}))
	files.err = httpapi.Conflict("wrong_state", "It is gone")
	f.Fails(t, "wrong_state", "POST", "/instances", with(f.bedrock, nil))
	files.err = nil
	out := f.Must(t, "POST", "/instances", with(f.bedrock, obj{"beta_apis": true}))
	equal(t, "job", f.job(t, out["job"]), "succeeded")
	id := out["instance"].(obj)["id"].(string)
	f.waitState(t, id, "running")
	list := f.Must(t, "GET", "/instances/"+id+"/addons", nil)
	item := list["items"].([]any)[0].(obj)
	equal(t, "add-ons", fmt.Sprint(item["name"], item["enabled"], item["file_name"], list["beta_apis"], list["restart_needed"]), "Dragonstruedragons.mcaddononfalse")
}

func TestBedrock(t *testing.T) {
	f := setup(t)
	versions := &fakeVersions{silent: true}
	f.Versions = versions
	host, _ := f.host(t, "one", "10.0.0.1")
	proxy := f.deploy(t, "proxy", f.velocity, host, direct(25565))
	body := func(more obj) obj {
		b := f.body("pocket", f.bedrock, host, direct(19132))
		for k, v := range more {
			b[k] = v
		}
		return b
	}
	f.Fails(t, "source_unavailable", "POST", "/instances", body(nil))
	versions.silent = false
	f.Fails(t, "unsupported_software", "POST", "/instances", body(obj{"exposure": "proxy_only", "proxy": obj{"proxy_id": proxy, "alias": "pocket", "confirm_restarts": true}}))
	f.Fails(t, "unsupported_software", "POST", "/instances", body(obj{"exposure": "proxy_only"}))
	f.Fails(t, "invalid_request", "POST", "/instances", body(obj{"initial_operators": []string{"Steve"}}))
	f.Fails(t, "invalid_request", "POST", "/instances", f.body("java", f.paper, host, obj{"initial_whitelist": []string{"Two Words"}}))
	for _, s := range []obj{{"pvp": true}, {"gamemode": "spectator"}, {"view_distance": 4}, {"player_address": "play.example.com"}} {
		f.Fails(t, "invalid_request", "POST", "/instances", body(obj{"settings": s}))
	}
	f.Fails(t, "locked_setting", "POST", "/instances", body(obj{"settings": obj{"properties": obj{"transport-layer": "raknet"}}}))
	f.Fails(t, "invalid_request", "POST", "/instances", f.body("java", f.paper, host, obj{"settings": obj{"player_address": "203.0.113.7"}}))
	f.AgentOutdated = func(*string) bool { return true }
	f.Fails(t, "agent_outdated", "POST", "/instances", body(nil))
	f.AgentOutdated = nil

	images := map[string]any{}
	for _, x := range f.list(t, "/images") {
		images[x["reference"].(string)] = x["id"]
	}
	for software, image := range map[string]string{"bedrock": "docker.io/itzg/minecraft-server:java25", "paper": bedrockImage} {
		f.Fails(t, "invalid_request", "POST", "/templates", obj{"name": "x", "kind": "server", "software": software, "minecraft_version": "1.26.71.1", "image_id": images[image], "memory_mb": 1024})
	}
	f.Fails(t, "invalid_request", "POST", "/templates", obj{"name": "x", "kind": "server", "software": "bedrock", "minecraft_version": "1.26", "image_id": images[bedrockImage], "memory_mb": 1024})

	id := f.deploy(t, "pocket", f.bedrock, host, obj{"exposure": "direct", "host_port": 19132, "initial_whitelist": []string{"Two Words"}, "settings": obj{"player_address": "203.0.113.7"}})
	path := "/instances/" + id
	equal(t, "version", f.get(t, id)["minecraft_version"], any("1.26.71.1"))
	equal(t, "ports", f.sql(t, `SELECT string_agg(concat_ws(' ', protocol, container_port, host_port), ', ' ORDER BY protocol::text) FROM instance_ports WHERE instance_id = $1`, id), "tcp 19132 19132, udp 19132 19132")
	f.Fails(t, "port_unavailable", "POST", "/instances", f.body("java", f.paper, host, direct(19132)))

	// What only Java servers have.
	f.Fails(t, "unsupported_software", "PUT", path+"/exposure", obj{"exposure": "proxy_only", "confirm_restarts": true})
	f.Fails(t, "unsupported_software", "POST", path+"/players", obj{"changes": []obj{{"action": "ban", "name": "Steve"}}})
	f.do(t, "succeeded", "POST", path+"/players", obj{"changes": []obj{{"action": "whitelist_add", "name": "Name With 1"}}})
	f.Must(t, "POST", "/shared-players", obj{"changes": []obj{{"action": "ban", "name": "Griefer"}}})
	equal(t, "servers with the shared lists", len(f.Must(t, "GET", "/shared-players", nil)["servers"].([]any)), 0)
	list := f.assignment(t, proxy, []obj{{"alias": "pocket", "server_id": id}}, []string{"pocket"}, nil)
	equal(t, "proxy", codes(f.Must(t, "POST", "/instances/"+proxy+"/proxy/preview", list)), []string{"not_a_server"})

	// Add-ons.
	send := func(method, to string, content []byte) (int, obj) {
		t.Helper()
		return sendBytes(t, f.Client, method, to, content)
	}
	status, out := send("POST", path+"/addons?file_name=dragons.mcaddon", addonFile(t))
	if status != http.StatusOK {
		t.Fatal(status, out)
	}
	item := out["items"].([]any)[0].(obj)
	equal(t, "add-on", fmt.Sprint(item["name"], item["version"], item["enabled"], out["restart_needed"]), "Dragons1.2.0true true")
	files := &fakeAddons{t: t}
	f.Addons = files
	pick := obj{"project_id": "70", "version_id": "7001"}
	equal(t, "from CurseForge", len(f.Must(t, "POST", path+"/addon-downloads", pick)["items"].([]any)), 1)
	f.Must(t, "POST", path+"/addon-downloads", obj{"url": "https://example.com/x?key=secret"})
	equal(t, "link in the audit log", f.sql(t, `SELECT details ->> 'source' FROM audit_events WHERE action = 'installAddon' AND details::text NOT LIKE '%secret%' ORDER BY id DESC LIMIT 1`), "example.com")
	f.Fails(t, "invalid_request", "POST", path+"/addon-downloads", obj{"url": "https://example.com/", "project_id": "70"})
	files.err = httpapi.Conflict("plugin_manual_download", "Get it there")
	f.Fails(t, "plugin_manual_download", "POST", path+"/addon-downloads", pick)
	f.Fails(t, "wrong_state", "POST", "/instances/"+proxy+"/addon-downloads", pick)
	if _, err := os.Stat(files.path); !os.IsNotExist(err) {
		t.Error("the downloaded file is still there")
	}
	status, out = send("POST", path+"/addons?file_name=x.zip", []byte("not a zip"))
	equal(t, "damaged file", fmt.Sprint(status, " ", out["code"]), "409 archive_invalid")
	equal(t, "off", f.Must(t, "PUT", path+"/addons/"+item["id"].(string), obj{"enabled": false})["items"].([]any)[0].(obj)["enabled"], any(false))
	equal(t, "beta", f.Must(t, "POST", path+"/beta-apis", nil)["beta_apis"], any("waiting"))
	f.do(t, "succeeded", "POST", path+"/restart", obj{"warning_seconds": 0})
	f.waitState(t, id, "running")
	out = f.Must(t, "GET", path+"/addons", nil)
	equal(t, "after the restart", fmt.Sprint(out["beta_apis"], out["restart_needed"]), "onfalse")
	equal(t, "removed", len(f.Must(t, "DELETE", path+"/addons/"+item["id"].(string), nil)["items"].([]any)), 0)
	f.Fails(t, "wrong_state", "GET", "/instances/"+proxy+"/addons", nil)
	equal(t, "audit", f.sql(t, `SELECT string_agg(action, ' ' ORDER BY id) FROM audit_events WHERE action ILIKE '%addon%' OR action = 'turnOnBetaApis'`), "uploadAddon installAddon installAddon updateAddon turnOnBetaApis removeAddon")

	// A new version, for a server that was made with an older one.
	f.exec(t, `UPDATE instances SET minecraft_version = '1.26.60.3' WHERE id = $1`, id)
	f.exec(t, `UPDATE volumes SET minecraft_version = '1.26.60.3' WHERE id = (SELECT volume_id FROM instances WHERE id = $1)`, id)
	if s, done := f.batch(t, f.Must(t, "PUT", path+"/version", obj{"minecraft_version": "1.26.71.1", "accept_world_upgrade": true, "warning_seconds": 0})); s != "succeeded" {
		t.Error(s, done)
	}
	equal(t, "new version", f.runs(t, id), "1.26.71.1 1.26.71.1 latest running")

	// The volume can only be used for the same game.
	f.do(t, "succeeded", "POST", path+"/stop", obj{})
	f.waitState(t, id, "stopped")
	volume := f.get(t, id)["volume_id"]
	equal(t, "remove", f.job(t, f.Must(t, "DELETE", path+"?confirm_name=pocket", nil)["job"]), "succeeded")
	f.Fails(t, "unsupported_software", "POST", "/instances", f.body("java", f.paper, host, obj{"volume_id": volume, "accept_world_upgrade": true}))
	f.deploy(t, "again", f.bedrock, host, obj{"exposure": "direct", "host_port": 19132, "volume_id": volume})
}

func TestPlayerAddress(t *testing.T) {
	f := setup(t)
	f.Versions = &fakeVersions{}
	host, _ := f.host(t, "one", "10.0.0.1")
	id := f.deploy(t, "pocket", f.bedrock, host, direct(19132))
	address := func() string {
		t.Helper()
		x, err := f.spec(t.Context(), f.Pool, id, 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		if x.Settings.PlayerAddress == nil {
			return ""
		}
		return *x.Settings.PlayerAddress
	}
	for in, want := range map[string]string{"127.0.0.1": "", "panel.example.com": "", "203.0.113.9": "203.0.113.9"} {
		f.exec(t, `UPDATE hosts SET agent_address = $1`, in)
		equal(t, in, address(), want)
	}
}

func TestLANVisible(t *testing.T) {
	f := setup(t)
	f.Versions = &fakeVersions{}
	host, _ := f.host(t, "one", "10.0.0.1")
	f.Fails(t, "invalid_request", "POST", "/instances", f.body("java", f.paper, host, obj{"settings": obj{"lan_visible": true}}))
	id := f.deploy(t, "pocket", f.bedrock, host, direct(19132))
	path := "/instances/" + id + "/settings"
	save := func(on bool) obj {
		view := f.Must(t, "GET", path, nil)
		config := view["active"].(obj)["config"].(obj)
		config["settings"] = obj{"lan_visible": on}
		return obj{"based_on": view["latest"], "config": config, "restart": true, "warning_seconds": 0}
	}
	sent := func() any {
		t.Helper()
		x, err := f.spec(t.Context(), f.Pool, id, 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		if x.Settings.LANVisible == nil {
			return nil
		}
		return *x.Settings.LANVisible
	}
	f.AgentOutdated = func(*string) bool { return true }
	f.Fails(t, "agent_outdated", "PUT", path, save(true))
	f.AgentOutdated = nil
	equal(t, "job", f.job(t, f.Must(t, "PUT", path, save(true))["job"]), "succeeded")
	equal(t, "on", sent(), any(true))
	equal(t, "job", f.job(t, f.Must(t, "PUT", path, save(false))["job"]), "succeeded")
	equal(t, "off, as older agents need it", sent(), nil)
}

func TestFriendVisible(t *testing.T) {
	f := setup(t)
	f.Versions = &fakeVersions{}
	host, _ := f.host(t, "one", "10.0.0.1")
	f.Fails(t, "invalid_request", "POST", "/instances", f.body("java", f.paper, host, obj{"settings": obj{"friend_visible": true}}))
	java := f.deploy(t, "java", f.paper, host, direct(25565))
	f.Fails(t, "wrong_state", "GET", "/instances/"+java+"/friend-account", nil)
	id := f.deploy(t, "pocket", f.bedrock, host, direct(19132))
	path := "/instances/" + id
	state := func(want string) {
		t.Helper()
		equal(t, "state", f.Must(t, "GET", path+"/friend-account", nil)["state"], any(want))
	}
	save := func(on bool) obj {
		view := f.Must(t, "GET", path+"/settings", nil)
		config := view["active"].(obj)["config"].(obj)
		config["settings"] = obj{"friend_visible": on}
		return obj{"based_on": view["latest"], "config": config, "restart": true, "warning_seconds": 0}
	}
	state("off")
	f.AgentOutdated = func(*string) bool { return true }
	f.Fails(t, "agent_outdated", "PUT", path+"/settings", save(true))
	f.AgentOutdated = nil
	equal(t, "job", f.job(t, f.Must(t, "PUT", path+"/settings", save(true))["job"]), "succeeded")
	state("code")
	state("signed_in")
	equal(t, "another account", f.Must(t, "POST", path+"/friend-account", obj{"forget": true})["state"], any("code"))
	equal(t, "audit", f.sql(t, `SELECT count(*)::text FROM audit_events WHERE action = 'renewFriendAccount'`), "1")
	equal(t, "job", f.job(t, f.Must(t, "PUT", path+"/settings", save(false))["job"]), "succeeded")
	x, err := f.spec(t.Context(), f.Pool, id, 0, nil)
	if err != nil || x.Settings.FriendVisible != nil {
		t.Errorf("older agents would refuse %v (%v)", x.Settings.FriendVisible, err)
	}
	state("off")
}

func sendBytes(t *testing.T, c *apitest.Client, method, path string, content []byte) (int, obj) {
	t.Helper()
	r, err := http.NewRequest(method, c.API.URL+path, bytes.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/octet-stream")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out obj
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, out
}
