package plugins

import (
	"fmt"
	"image/png"
	"net/http"
	"testing"

	"craftmatrix/internal/worldmap"
)

func TestMapRelease(t *testing.T) {
	for name, want := range map[string]bool{"5.16-paper": true, "5.5-fabric": true, "5.31": true, "6.0-paper": true, "5.4-paper": false, "3.20-paper": false, "5": false, "": false, "v5.16": false} {
		if r, ok := mapRelease(release{Name: name, FileName: "bluemap-" + name + ".jar"}); ok != want || r.FileName != worldmap.FileName {
			t.Errorf("%q: %v %s", name, ok, r.FileName)
		}
	}
}

func TestLiveMap(t *testing.T) {
	f := setup(t)
	deploy := func(name, software string) (string, string) {
		more := obj{}
		if software == "velocity" {
			more = obj{"exposure": "direct", "host_port": 25565}
		}
		id := f.deploy(t, name, software, more)
		return id, "/instances/" + id
	}
	id, path := deploy("survival", "paper")
	state := func(path string) string {
		t.Helper()
		v := f.Must(t, "GET", path+"/map", nil)
		return fmt.Sprint(v["state"], " ", len(v["maps"].([]any)), " ", len(v["players"].([]any)))
	}
	tile := func(query string) *http.Response {
		t.Helper()
		res, err := f.HTTP.Get(f.API.URL + path + "/map/tile?" + query)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return res
	}
	on := obj{"enabled": true, "eula_accepted": true}
	off := obj{"enabled": false}

	check(t, "before", state(path), "off 0 0")
	check(t, "a tile before", tile("map=overworld&level=1&x=0&z=0").StatusCode, 204)
	f.Fails(t, "eula_not_accepted", "PUT", path+"/map", obj{"enabled": true})
	f.Fails(t, "wrong_state", "PUT", path+"/map", off)
	f.Fails(t, "wrong_state", "POST", path+"/plugin-changes", changes(change1("install", "craftmatrix", "map", "blue0516")))

	// The newest version is installed, and is in use after a restart.
	f.do(t, "succeeded", "PUT", path+"/map", on)
	check(t, "before the restart", state(path), "waiting 0 0")
	f.Fails(t, "wrong_state", "PUT", path+"/map", on)
	f.do(t, "succeeded", "POST", path+"/restart", obj{"warning_seconds": 0})
	check(t, "plugins", f.plugins(t, id), "BlueMap blue0516")
	check(t, "file", f.sql(t, `SELECT file_name || ' ' || source || ' ' || project_id FROM volume_plugins`), worldmap.FileName+" craftmatrix map")
	check(t, "on", state(path), "on 3 3")
	res := tile("map=overworld&level=1&x=0&z=-1")
	if c, err := png.DecodeConfig(res.Body); err != nil || c.Width != 501 || c.Height != 1002 || res.Header.Get("Content-Type") != "image/png" {
		t.Error(c, err, res.Header)
	}
	check(t, "nothing drawn", tile("map=the_end&level=1&x=0&z=0").StatusCode, 204)
	check(t, "a map outside the folder", tile("map=../x&level=1&x=0&z=0").StatusCode, 400)

	// An older version is offered the newest one. The one before 5.5 is not accepted.
	f.sql(t, `UPDATE volume_plugins SET version_id = 'blue0515', version_name = '5.15-paper' RETURNING version_id`)
	check(t, "update", f.plugins(t, id), "BlueMap blue0515>blue0516")
	f.Fails(t, "plugin_incompatible", "POST", path+"/plugin-changes", changes(change1("update", "craftmatrix", "map", "blue0054")))
	f.do(t, "succeeded", "POST", path+"/plugin-changes", now(changes(change1("update", "craftmatrix", "map", "blue0516"))))
	check(t, "updated", f.plugins(t, id), "BlueMap blue0516")

	// A map that was disabled as a plugin comes back.
	f.do(t, "succeeded", "POST", path+"/plugin-changes", now(changes(change1("disable", "craftmatrix", "map", ""))))
	check(t, "disabled", state(path), "off 0 0")
	f.state(t, id, "running")
	f.do(t, "succeeded", "PUT", path+"/map", obj{"enabled": true, "eula_accepted": true, "restart": true, "warning_seconds": 0})
	check(t, "enabled", state(path), "on 3 3")
	f.state(t, id, "running")
	f.do(t, "succeeded", "PUT", path+"/map", obj{"enabled": false, "restart": true, "warning_seconds": 0})
	check(t, "off", state(path), "off 0 0")
	check(t, "audit", f.sql(t, `SELECT count(*)::text FROM audit_events WHERE action = 'updateMap'`) != "0", true)

	// BlueMap that somebody installed stays as it is.
	f.state(t, id, "running")
	f.do(t, "succeeded", "POST", path+"/plugin-changes", changes(change1("install", "modrinth", "swbUV1cr", "blue0516")))
	f.Fails(t, "conflict", "PUT", path+"/map", on)

	// Fabric gets what BlueMap needs, and Forge has no version that fits.
	fabric, modded := deploy("modded", "fabric")
	f.do(t, "succeeded", "PUT", modded+"/map", obj{"enabled": true, "eula_accepted": true, "restart": true, "warning_seconds": 0})
	check(t, "mods", f.plugins(t, fabric), "BlueMap blue516f, Fabric API fabapi01")
	f.Fails(t, "missing_dependency", "POST", modded+"/plugin-changes", changes(change1("remove", "modrinth", "P7dR8mSH", "")))
	_, forge := deploy("forged", "forge")
	f.Fails(t, "plugin_incompatible", "PUT", forge+"/map", on)
	neoforge, neo := deploy("neo", "neoforge")
	f.do(t, "succeeded", "PUT", neo+"/map", obj{"enabled": true, "eula_accepted": true, "restart": true, "warning_seconds": 0})
	check(t, "for NeoForge", f.plugins(t, neoforge), "BlueMap blue516n")
	_, proxy := deploy("main", "velocity")
	check(t, "a proxy", state(proxy), "not_supported 0 0")
	f.Fails(t, "unsupported_software", "PUT", proxy+"/map", on)
}
