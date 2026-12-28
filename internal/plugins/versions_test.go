package plugins

import (
	"context"
	"fmt"
	"testing"
)

// anyVersion stands in for M11.
type anyVersion struct{}

func (anyVersion) Has(context.Context, string, string) (bool, error) { return true, nil }
func (anyVersion) Newest(context.Context) (string, error)            { return "1.26.71.1", nil }
func (anyVersion) Java(context.Context, string) (int, error)         { return 21, nil }

// A Bedrock server has add-ons, which this module does not know.
func TestBedrock(t *testing.T) {
	f := setup(t)
	f.servers.Versions = anyVersion{}
	id := f.deploy(t, "pocket", "bedrock", obj{"exposure": "direct", "host_port": 19132})
	for _, path := range []string{"/plugins", "/data-packs", "/resource-pack"} {
		f.Fails(t, "wrong_state", "GET", "/instances/"+id+path, nil)
	}
	v := f.Must(t, "GET", "/instances/"+id+"/version-check?minecraft_version=1.26.80.1", nil)
	check(t, "plugins", fmt.Sprint(v["plugins"], v["new_image"]), "[] false")
}

func TestChangeVersion(t *testing.T) {
	f := setup(t)
	f.servers.Versions = anyVersion{}
	fits := func(id string) (out string) {
		t.Helper()
		for _, x := range f.Must(t, "GET", "/instances/"+id+"/version-check?minecraft_version=26.3", nil)["plugins"].([]any) {
			p := x.(obj)
			out += fmt.Sprint(p["name"], " ", p["fit"])
			if u, ok := p["update"].(obj); ok {
				out += fmt.Sprint(" ", u["version_id"])
			}
			out += ", "
		}
		return out
	}
	id := f.deploy(t, "lobby", "paper", nil)
	path := "/instances/" + id
	f.do(t, "succeeded", "POST", path+"/plugin-changes", now(changes(change1("install", "modrinth", "LuckPerm", "luck0002"), change1("install", "hangar", "11", "5.1"))))
	f.state(t, id, "running")
	check(t, "check", fits(id), "LuckPerms update luck0003, ViaVersion missing, ")
	f.sites.set(func() { f.sites.down["hangar"] = 500 })
	f.forgetSites()
	check(t, "without Hangar", fits(id), "LuckPerms update luck0003, ViaVersion unknown, ")
	f.sites.set(func() { clear(f.sites.down) })
	f.forgetSites()

	body := obj{"minecraft_version": "26.3", "accept_world_upgrade": true, "warning_seconds": 0}
	with := func(list ...obj) obj { body["plugin_changes"] = append([]obj{}, list...); return body }
	f.Fails(t, "plugin_incompatible", "PUT", path+"/version", with(change1("update", "modrinth", "LuckPerm", "luck0001")))
	check(t, "untouched", f.sql(t, `SELECT count(*)::text FROM backups`), "0")
	f.agent.Control(t, "fail-next", obj{"action": "configure_instance", "code": "health_check_failed"})
	next := with(change1("update", "modrinth", "LuckPerm", "luck0003"), change1("disable", "hangar", "11", ""))
	check(t, "failed", f.batch(t, f.Must(t, "PUT", path+"/version", next)), "failed succeeded")
	check(t, "plugins after a failure", f.plugins(t, id), "LuckPerms luck0002, ViaVersion 5.1")
	check(t, "changed", f.batch(t, f.Must(t, "PUT", path+"/version", next)), "succeeded")
	check(t, "plugins", f.plugins(t, id), "-ViaVersion 5.1, LuckPerms luck0003")

	// The mod that lets players in has to be there for the new version.
	proxy := f.deploy(t, "proxy", "velocity", obj{"exposure": "direct", "host_port": 25565})
	modded := f.deploy(t, "modded", "fabric", obj{"proxy": obj{"proxy_id": proxy, "alias": "modded", "landing": true, "confirm_restarts": true}})
	check(t, "check", fits(modded), "Fabric API missing, FabricProxy-Lite missing, ")
	f.Fails(t, "missing_dependency", "PUT", "/instances/"+modded+"/version", with())
	f.sites.set(func() {
		f.sites.extra = append(f.sites.extra, standInVersion{source: "modrinth", project: "8dI2tmqs", id: "fabprox2", version: "3.0", software: []string{"fabric"}, minecraft: []string{"26.3"}})
	})
	f.forgetSites()
	check(t, "changed", f.batch(t, f.Must(t, "PUT", "/instances/"+modded+"/version", with(change1("update", "modrinth", "8dI2tmqs", "fabprox2")))), "succeeded")
	check(t, "mods", f.plugins(t, modded), "Fabric API fabapi01, FabricProxy-Lite fabprox2!")
}

func (f *fixture) forgetSites() {
	for _, w := range []*web{f.hangar.web, f.modrinth.web, f.curseforge.web} {
		w.mu.Lock()
		clear(w.saved)
		w.mu.Unlock()
	}
}
