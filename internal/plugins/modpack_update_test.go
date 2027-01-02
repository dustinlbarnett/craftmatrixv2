package plugins

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"craftmatrix/internal/lifecycle"
)

// packVersions adds versions of PackOne1 that came out one after the other.
func (f *fixture) packVersions(t *testing.T) {
	t.Helper()
	f.packs(t)
	f.sites.set(func() {
		mod := f.sites.packFile
		hand := func(version string) obj {
			m := mod("SomeMod1", version, "required")
			m["downloads"] = []string{"https://author.example/" + version + ".jar"}
			return m
		}
		add := func(id, loader, minecraft, published string, files map[string]string, mods ...obj) {
			version := "0.17"
			if loader == "neoforge" {
				version = "21.4." + strings.TrimPrefix(id, "update")
			}
			files["modrinth.index.json"] = packIndex(obj{"minecraft": minecraft, loader: version}, mods...)
			f.sites.packs["modrinth "+id] = standInPack{project: "PackOne1", loader: strings.TrimSuffix(loader, "-loader"), minecraft: minecraft, published: published, content: zipOf(files)}
		}
		add("update01", "fabric-loader", mc, "2026-03-01T00:00:00Z", map[string]string{"overrides/config/a.toml": "1", "overrides/mods/Bundled-1.0.jar": string(jar("bundled 1"))},
			mod("MainMod1", "mainmod1", "required"), mod("LibOnly1", "libonly1", "required"), mod("ClientOn", "clienton", "required"), mod("P7dR8mSH", "fabapi01", "required"),
			mod("GoneMod1", "gonemod1", "required"), mod("Unwanted", "unwanted", "required"), hand("byhand-1.0"))
		add("update02", "fabric-loader", mc, "2026-03-02T00:00:00Z", map[string]string{"overrides/config/a.toml": "2", "overrides/mods/Bundled-1.1.jar": string(jar("bundled 2"))},
			mod("MainMod1", "mainmod2", "required"), mod("LibOnly1", "libonly1", "required"), mod("ClientOn", "clienton", "required"), mod("P7dR8mSH", "fabapi01", "required"),
			mod("FreshMod", "freshmod", "required"), mod("Unwanted", "unwante2", "required"), mod("Terralit", "terramod", "required"), hand("byhand-1.0"))
		add("update03", "fabric-loader", "1.21.5", "2026-03-03T00:00:00Z", map[string]string{"overrides/config/b.toml": "3"}, mod("MainMod1", "mainmod3", "required"), hand("byhand-2.0"))
		add("update50", "neoforge", mc, "2026-02-01T00:00:00Z", map[string]string{"overrides/mods/Bundled-1.0.jar": string(jar("bundled 1"))})
		add("update56", "neoforge", mc, "2026-03-04T00:00:00Z", map[string]string{"overrides/mods/Bundled-1.1.jar": string(jar("bundled 2"))})
		add("updateGo", "fabric-loader", "1.20.1", "2026-03-05T00:00:00Z", map[string]string{}, mod("MainMod1", "mainmod1", "required"))
	})
}

// mods shows what came with the pack like text, and what did not with a plus.
func (f *fixture) mods(t *testing.T, id string) string {
	t.Helper()
	out := []string{}
	for _, x := range f.Must(t, "GET", "/instances/"+id+"/plugins", nil)["items"].([]any) {
		p := x.(obj)
		s := strings.TrimPrefix(fmt.Sprint(p["file_name"]), "craftmatrix-")
		if p["from_modpack"] == false {
			s = "+" + s
		}
		if p["enabled"] == false {
			s = "-" + s
		}
		if p["locked"] == true {
			s += "!"
		}
		out = append(out, strings.TrimSuffix(s, ".jar"))
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}

// changed shows a check as "change name", with the marks of contents.
func changed(o obj) string {
	out := []string{}
	for _, x := range o["mods"].([]any) {
		m := x.(obj)
		s := fmt.Sprint(m["change"], " ", m["file_name"])
		if m["install"] == false {
			s = "-" + s + fmt.Sprint(" ", m["reason"])
		}
		if m["manual_url"] != nil {
			s = "!" + s
		}
		out = append(out, s)
	}
	slices.Sort(out)
	for _, kind := range []string{"removed", "replaced"} {
		for _, x := range o[kind].([]any) {
			out = append(out, fmt.Sprint(kind, " ", x.(obj)["name"]))
		}
	}
	for _, x := range o["plugins"].([]any) {
		out = append(out, fmt.Sprint(x.(obj)["fit"], " ", x.(obj)["name"]))
	}
	return strings.Join(out, ", ")
}

func TestUpdateModpack(t *testing.T) {
	f := setup(t)
	f.servers.Versions = fakeVersions{}
	f.packVersions(t)
	byHand := func(version string) []obj {
		_, up := f.upload(t, "x.jar", jar(version))
		return []obj{{"mod": obj{"source": "manual", "project_id": version + ".jar"}, "file_name": "x.jar", "sha256": up["version_id"]}}
	}
	proxy := f.deploy(t, "proxy", "velocity", obj{"exposure": "direct", "host_port": 25565})
	out := f.Must(t, "POST", "/modpack-servers", packBody(f, "packed", "modrinth", "PackOne1", "update01", obj{"uploads": byHand("byhand-1.0"),
		"leave_out": []obj{{"source": "modrinth", "project_id": "Unwanted"}}, "proxy": obj{"proxy_id": proxy, "alias": "packed", "confirm_restarts": true}}))
	id := out["instance"].(obj)["id"].(string)
	check(t, "deployed", f.batch(t, out["batch"]), "succeeded")
	path := "/instances/" + id
	f.state(t, id, "running")
	f.do(t, "succeeded", "POST", path+"/plugin-changes", now(changes(change1("disable", "manual", "Bundled-1.0.jar", ""),
		change1("install", "modrinth", "LuckPerm", "luck0002"), change1("install", "modrinth", "Terralit", "terramod"))))
	f.state(t, id, "running")
	before := f.mods(t, id)

	versions := []string{}
	for _, v := range f.list(t, path+"/modpack-versions") {
		versions = append(versions, fmt.Sprint(v["version_id"], " ", v["problem"]))
	}
	check(t, "newer versions", strings.Join(versions, ", "), "update56 loader, update03 <nil>, update02 <nil>")
	newest := func() string {
		u, silent, err := f.ModpackUpdate(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if u == nil {
			u = &lifecycle.PluginUpdate{}
		}
		return u.VersionID + silent
	}
	check(t, "newest", newest(), "update03")
	f.sites.set(func() { f.sites.down["modrinth"] = 500 })
	f.forgetSites()
	check(t, "without Modrinth", newest(), "Modrinth")
	f.sites.set(func() { clear(f.sites.down) })
	f.forgetSites()

	look := f.Must(t, "GET", path+"/modpack-update?version_id=update02", nil)
	check(t, "check", changed(look), "-new clienton.jar client_only, -new unwante2.jar left_out, new freshmod.jar, new terramod.jar, same byhand-1.0.jar, same fabapi01.jar, same libonly1.jar, "+
		"updated Bundled-1.1.jar, updated mainmod2.jar, removed Name of GoneMod1, replaced Terralith, fits FabricProxy-Lite, fits LuckPerms")
	check(t, "image", fmt.Sprint(look["upgrades_world"], look["new_image"], look["loader_version"]), "false false0.17")
	body := func(version string, more ...any) obj {
		b := obj{"version_id": version, "warning_seconds": 0}
		for n := 0; n < len(more); n += 2 {
			b[more[n].(string)] = more[n+1]
		}
		return b
	}
	for version, code := range map[string]string{"update01": "wrong_state", "packv001": "wrong_state", "update56": "unsupported_software", "updateGo": "world_downgrade", "nothing1": "not_found"} {
		t.Log(version)
		f.Fails(t, code, "POST", path+"/modpack-update", body(version))
	}
	f.Fails(t, "world_upgrade_not_confirmed", "POST", path+"/modpack-update", body("update03"))
	f.Fails(t, "plugin_manual_download", "POST", path+"/modpack-update", body("update03", "accept_world_upgrade", true))
	f.Fails(t, "wrong_state", "POST", "/instances/"+proxy+"/modpack-update", body("update02"))
	jobsOf := func(b obj) string {
		return f.sql(t, `SELECT string_agg(type || ' ' || state, ', ' ORDER BY batch_position) FROM jobs WHERE batch_id = $1`, b["id"])
	}
	stored := func() string {
		return f.sql(t, `SELECT concat_ws(' ', p.version_id, p.version_name, p.loader_version, p.choices ->> 'left_out') FROM volume_modpacks p JOIN instances i ON i.volume_id = p.volume_id WHERE i.id = $1`, id)
	}

	// A download that fails leaves the server alone.
	f.sites.set(func() { f.sites.damaged["mainmod2"] = true })
	b := f.Must(t, "POST", path+"/modpack-update", body("update02"))
	check(t, "damaged", f.batch(t, b), "failed")
	check(t, "jobs", jobsOf(b), "stop failed, backup skipped, sync_plugins skipped, configure_instance skipped")
	check(t, "still there", fmt.Sprint(f.mods(t, id), " ", f.Must(t, "GET", path, nil)["state"]), before+" running")
	f.sites.set(func() { clear(f.sites.damaged) })

	// A server that does not come up gets everything back.
	f.agent.Control(t, "fail-next", obj{"action": "configure_instance", "code": "health_check_failed"})
	check(t, "failed", f.batch(t, f.Must(t, "POST", path+"/modpack-update", body("update02"))), "failed succeeded")
	check(t, "mods after a failure", f.mods(t, id), before)
	check(t, "version after a failure", stored(), `update01 1.0-update01 0.17 ["modrinth:Unwanted"]`)
	f.state(t, id, "running")

	b = f.Must(t, "POST", path+"/modpack-update", body("update02"))
	check(t, "updated", f.batch(t, b), "succeeded")
	check(t, "jobs", jobsOf(b), "stop succeeded, backup succeeded, sync_plugins succeeded, configure_instance succeeded")
	check(t, "steps", f.sql(t, `SELECT string_agg(s.name, ', ' ORDER BY batch_position, position) FROM job_steps s JOIN jobs j ON j.id = s.job_id WHERE j.batch_id = $1 AND s.name IN ('get_files', 'update_files', 'write_plugins')`, b["id"]),
		"get_files, write_plugins, update_files")
	check(t, "both bundles", f.sql(t, `SELECT (params -> 'pack' ->> 'files' <> params -> 'pack' ->> 'old')::text FROM jobs WHERE batch_id = $1 AND type = 'configure_instance'`, b["id"]), "true")
	const after = "+LuckPerms-luck0002-, -Bundled-1.1, byhand-1.0, fabapi01, freshmod, libonly1, mainmod2, terramod"
	check(t, "mods", strings.Replace(f.mods(t, id), "+FabricProxy-Lite-fabprox1-.jar!, ", "", 1), after)
	check(t, "version", stored(), `update02 1.0-update02 0.17 ["modrinth:Unwanted"]`)
	check(t, "newest", newest(), "update03")
	check(t, "audit", f.sql(t, `SELECT concat_ws(' ', details ->> 'modpack_from', details ->> 'modpack_to') FROM audit_events WHERE action = 'updateModpack' ORDER BY id DESC LIMIT 1`), "update01 update02")

	// A newer Minecraft, from a stopped server.
	f.state(t, id, "running")
	f.do(t, "succeeded", "POST", path+"/stop", obj{"warning_seconds": 0})
	f.state(t, id, "stopped")
	check(t, "check", changed(f.Must(t, "GET", path+"/modpack-update?version_id=update03", nil)), "!updated byhand-2.0.jar, updated mainmod3.jar, "+
		"removed Bundled-1.1.jar, removed Name of FreshMod, removed Name of LibOnly1, removed Name of P7dR8mSH, removed Name of Terralit, missing FabricProxy-Lite, missing LuckPerms")
}

func TestUpdateNeoForgePack(t *testing.T) {
	f := setup(t)
	f.servers.Versions = fakeVersions{}
	f.packVersions(t)
	out := f.Must(t, "POST", "/modpack-servers", packBody(f, "gears", "modrinth", "PackOne1", "update50", nil))
	check(t, "deployed", f.job(t, out["job"]), "succeeded")
	id := out["instance"].(obj)["id"].(string)
	path := "/instances/" + id
	f.state(t, id, "running")
	u, _, err := f.ModpackUpdate(t.Context(), id)
	if err != nil || u == nil || u.VersionID != "update56" {
		t.Fatalf("the newest version is %+v, %v", u, err)
	}
	f.Fails(t, "unsupported_software", "POST", path+"/modpack-update", obj{"version_id": "update02", "warning_seconds": 0}) // for Fabric
	check(t, "updated", f.batch(t, f.Must(t, "POST", path+"/modpack-update", obj{"version_id": "update56", "warning_seconds": 0})), "succeeded")
	pack := f.Must(t, "GET", path+"/plugins", nil)["modpack"].(obj)
	check(t, "the pack", fmt.Sprint(pack["version_id"], " ", pack["loader_version"], " ", f.mods(t, id)), "update56 21.4.56 Bundled-1.1")
}

func TestUpdateServerPack(t *testing.T) {
	f := setup(t) // without a key
	variables := "MINECRAFT_VERSION=" + mc + "\nMODLOADER=Fabric\nMODLOADER_VERSION="
	first := f.sendPack(t, "Better 1.zip", zipOf(map[string]string{"variables.txt": variables + "0.16.9", "config/a.toml": "1", "mods/one-1.0.jar": string(jar("one")), "mods/two-1.0.jar": string(jar("two")), "mods/three.jar": string(jar("three"))}))
	out := f.Must(t, "POST", "/modpack-servers", packBody(f, "better", "upload", "Better 1.zip", first, nil))
	check(t, "deployed", f.job(t, out["job"]), "succeeded")
	id := out["instance"].(obj)["id"].(string)
	path := "/instances/" + id
	f.state(t, id, "running")
	check(t, "versions", fmt.Sprint(len(f.list(t, path+"/modpack-versions"))), "0")
	second := f.sendPack(t, "Better 2.zip", zipOf(map[string]string{"variables.txt": variables + "0.17.0", "config/a.toml": "2", "mods/one-1.1.jar": string(jar("one more")), "mods/two-1.0.jar": string(jar("two"))}))
	look := f.Must(t, "GET", path+"/modpack-update?project_id=Better%202.zip&version_id="+second, nil)
	check(t, "check", changed(look), "same two-1.0.jar, updated one-1.1.jar, removed three.jar")
	// The file of the first one is not needed any more.
	os.Remove(f.files.pack(uploaded, first))
	check(t, "updated", f.batch(t, f.Must(t, "POST", path+"/modpack-update", obj{"version_id": second, "project_id": "Better 2.zip", "warning_seconds": 0})), "succeeded")
	pack := f.Must(t, "GET", path+"/plugins", nil)["modpack"].(obj)
	check(t, "the pack", fmt.Sprint(pack["name"], " ", pack["loader_version"], " ", f.mods(t, id)), "Better 2 0.17.0 one-1.1, two-1.0")
}
