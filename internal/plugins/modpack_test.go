package plugins

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeVersions stands in for M11.
type fakeVersions struct{}

func (fakeVersions) Has(context.Context, string, string) (bool, error) { return true, nil }
func (fakeVersions) Newest(context.Context) (string, error)            { return "1.26.71.1", nil }
func (fakeVersions) Java(context.Context, string) (int, error)         { return 21, nil }

// standInPack is a version of a modpack.
type standInPack struct {
	project, loader, minecraft string
	manual                     bool
	content                    []byte
	published                  string // by default the first day
}

func zipOf(files map[string]string) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		f, _ := z.Create(name)
		io.WriteString(f, files[name])
	}
	z.Close()
	return b.Bytes()
}

// packFile is a mod in the list of a pack from Modrinth.
func (x *standIn) packFile(project, version, server string) obj {
	b := jar(version)
	return obj{"path": "mods/" + version + ".jar", "hashes": obj{"sha1": sum("sha1", b), "sha512": sum("sha512", b)}, "env": obj{"client": "required", "server": server},
		"downloads": []string{x.URL + "/modrinth/data/" + project + "/versions/" + version + "/" + version + ".jar"}, "fileSize": len(b)}
}

func packIndex(needs obj, files ...obj) string {
	b, _ := json.Marshal(obj{"formatVersion": 1, "game": "minecraft", "versionId": "1", "name": "x", "dependencies": needs, "files": files})
	return string(b)
}

const badName = "../../etc/passwd"

// addPacks fills the stand-in with a pack for each site, and some that cannot
// be used.
func (x *standIn) addPacks() {
	entry, index := x.packFile, packIndex
	elsewhere := entry("SomeMod1", "elsewher", "required")
	elsewhere["downloads"] = []string{"https://author.example/elsewhere.jar"}
	extra := entry("DataPck1", "datapck1", "required")
	extra["path"] = "config/extra/data.zip"
	shader := entry("Shaders1", "shaders1", "required")
	shader["path"] = "shaderpacks/pretty.zip"
	fabric := obj{"minecraft": mc, "fabric-loader": "0.16.9"}
	x.packs = map[string]standInPack{
		"modrinth packv001": {project: "PackOne1", loader: "fabric", minecraft: mc, content: zipOf(map[string]string{
			"modrinth.index.json": index(fabric, entry("MainMod1", "mainmod1", "required"), entry("LibOnly1", "libonly1", "required"),
				entry("ClientOn", "clienton", "required"), entry("EnvOnly1", "envonly1", "unsupported"), entry("P7dR8mSH", "fabapi01", "required"), elsewhere, extra, shader),
			"overrides/config/main.toml":        "from = 'overrides'",
			"overrides/config/both.toml":        "client",
			"server-overrides/config/both.toml": "server",
			"client-overrides/config/c.toml":    "never",
			"overrides/mods/Bundled Mod.jar":    string(jar("bundled")),
			"overrides/options.txt":             "fov:1",
			"overrides/resourcepacks/a.zip":     "x",
			"overrides/ops.json":                "[]",
			"overrides/server.properties":       "level-type=minecraft\\:large_biomes\nonline-mode=false\nallow-flight=true\n",
		})},
		"modrinth packneo1": {project: "PackOne1", loader: "neoforge", minecraft: mc, content: zipOf(map[string]string{"modrinth.index.json": index(obj{"minecraft": mc, "neoforge": "21.4.156"})})},
		"modrinth packquil": {project: "PackOne1", loader: "fabric", minecraft: mc, content: zipOf(map[string]string{"modrinth.index.json": index(obj{"minecraft": mc, "quilt-loader": "0.2"})})},
		"modrinth packold1": {project: "PackOne1", loader: "forge", minecraft: "1.12.2", content: zipOf(map[string]string{"modrinth.index.json": index(obj{"minecraft": "1.12.2", "forge": "14.23"})})},
		"modrinth packbad1": {project: "PackOne1", loader: "fabric", minecraft: mc, content: zipOf(map[string]string{"modrinth.index.json": index(fabric), "overrides/" + badName: "x"})},
		"modrinth packtxt1": {project: "PackOne1", loader: "fabric", minecraft: mc, content: []byte("not a zip")},
		"curseforge 9001": {project: "90", loader: "Forge", minecraft: mc, content: zipOf(map[string]string{
			"manifest.json": `{"minecraft": {"version": "` + mc + `", "modLoaders": [{"id": "forge-54.1.0", "primary": true}]}, "manifestType": "minecraftModpack", "overrides": "overrides",
				"files": [{"projectID": 31, "fileID": 3101, "required": true}, {"projectID": 32, "fileID": 3201, "required": true}, {"projectID": 33, "fileID": 3301, "required": true},
					{"projectID": 34, "fileID": 3401, "required": true}, {"projectID": 35, "fileID": 3501, "required": true}]}`,
			"overrides/config/x.cfg": "x",
		})},
		"curseforge 9002": {project: "90", manual: true, loader: "Forge", minecraft: mc},
	}
}

// curseTestMods are in the pack of CurseForge. 32 may not be downloaded, 33 is
// a resource pack, 34 is only for the game and 35 is gone.
var curseTestMods = map[int]string{31: "JEI", 32: "Handmade", 33: "Textures", 34: "Minimap"}

// pack answers what only modpacks need. It reports false for the rest.
func (x *standIn) pack(w http.ResponseWriter, r *http.Request, source string, parts []string) bool {
	if x.packs == nil {
		return false
	}
	send := func(v any) bool { json.NewEncoder(w).Encode(v); return true }
	q := r.URL.Query()
	mod := func(id string, server string) obj {
		return obj{"id": id, "project_id": id, "title": "Name of " + id, "description": "About it", "server_side": server, "downloads": 5, "updated": day(""), "date_modified": day("")}
	}
	version := func(id string) obj {
		p := x.packs["modrinth "+id]
		return obj{"id": id, "project_id": p.project, "version_number": "1.0-" + id, "version_type": "release", "date_published": cmp.Or(p.published, day("")), "loaders": []string{p.loader}, "game_versions": []string{p.minecraft},
			"files": []obj{{"hashes": obj{"sha512": sum("sha512", p.content)}, "url": x.URL + "/modrinth/pack/" + id, "filename": "pack.mrpack", "primary": true, "size": len(p.content)}}}
	}
	switch source + " " + parts[0] {
	case "modrinth pack", "curseforge pack":
		w.Write(x.packs[source+" "+parts[1]].content)
		return true
	case "modrinth data":
		b := jar(parts[3])
		if x.damaged[parts[3]] {
			b[len(b)-30] ^= 1
		}
		w.Write(b)
		return true
	case "modrinth v3": // v3/search, for servers
		server := func(id, name, kind, pack string) obj {
			return obj{"project_id": id, "name": name, "summary": "Join us", "downloads": 5, "date_modified": day(""), "minecraft_java_server": obj{"content": obj{"kind": kind, "project_id": pack}}}
		}
		return send(obj{"hits": []obj{server("Server01", "Pebble Bay", "modpack", "PackOne1"), server("Server02", "No Mods", "vanilla", "")}, "total_hits": 2})
	case "modrinth search":
		if !strings.Contains(q.Get("facets"), "project_type:modpack") {
			return false
		}
		return send(obj{"hits": []obj{mod("PackOne1", "required")}, "total_hits": 1})
	case "modrinth project":
		if parts[1] != "PackOne1" {
			return false
		}
		list := []obj{}
		for _, k := range slices.Sorted(maps.Keys(x.packs)) {
			if id, ok := strings.CutPrefix(k, "modrinth "); ok {
				list = append(list, version(id))
			}
		}
		return send(list)
	case "modrinth version":
		if _, ok := x.packs["modrinth "+parts[1]]; !ok {
			return false
		}
		return send(version(parts[1]))
	case "modrinth versions":
		var ids []string
		json.Unmarshal([]byte(q.Get("ids")), &ids)
		list := []obj{}
		for _, id := range ids {
			v := obj{"id": id, "version_number": "v-" + id}
			if id == "mainmod1" {
				v["dependencies"] = []obj{{"project_id": "LibOnly1", "dependency_type": "required"}}
			}
			list = append(list, v)
		}
		return send(list)
	case "modrinth projects":
		var ids []string
		json.Unmarshal([]byte(q.Get("ids")), &ids)
		if !slices.Contains(ids, "PackOne1") && !slices.Contains(ids, "ClientOn") {
			return false
		}
		list := []obj{}
		for _, id := range ids {
			list = append(list, mod(id, map[bool]string{true: "unsupported", false: "required"}[id == "ClientOn" || id == "LibOnly1"]))
		}
		return send(list)
	case "modrinth version_files":
		var in struct {
			Hashes []string `json:"hashes"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		out := obj{}
		if s := sum("sha1", jar("3401")); slices.Contains(in.Hashes, s) {
			out[s] = obj{"id": "x", "project_id": "ClientOn"}
		}
		return send(out)
	case "curseforge data":
		w.Write(jar(parts[1]))
		return true
	}
	if source != "curseforge" || r.Header.Get("x-api-key") != x.key {
		return false
	}
	curseMod := func(id int, class int) obj {
		if class == curseWorlds {
			return obj{"id": id, "name": "Castle", "summary": "A map", "downloadCount": 9, "dateModified": day(""), "classId": class, "links": obj{"websiteUrl": fmt.Sprint("https://www.curseforge.com/", id)}}
		}
		return obj{"id": id, "name": strings.TrimSpace(curseTestMods[id] + strings.Repeat(" Pack", (class-6)/(cursePacks-6))), "classId": class, "links": obj{"websiteUrl": fmt.Sprint("https://www.curseforge.com/", id)}}
	}
	file := func(mod, id int) obj {
		b := jar(strconv.Itoa(id))
		f := obj{"id": id, "modId": mod, "isAvailable": true, "displayName": fmt.Sprint("File ", id), "fileName": fmt.Sprint(curseTestMods[mod], ".jar"), "releaseType": 1, "fileDate": day(""), "fileLength": len(b),
			"downloadUrl": fmt.Sprint(x.URL, "/curseforge/data/", id), "gameVersions": []string{mc, "Forge"}, "hashes": []obj{{"value": sum("sha1", b), "algo": 1}}}
		if mod == 32 {
			f["downloadUrl"] = nil
		}
		return f
	}
	pack := func(id string) obj {
		p := x.packs["curseforge "+id]
		n, _ := strconv.Atoi(id)
		f := obj{"id": n, "modId": 90, "isAvailable": true, "displayName": "Pack " + id, "fileName": "pack.zip", "releaseType": 1, "fileDate": day(""), "fileLength": len(p.content),
			"downloadUrl": x.URL + "/curseforge/pack/" + id, "gameVersions": []string{p.minecraft, p.loader}, "hashes": []obj{{"value": sum("sha1", p.content), "algo": 1}}}
		if p.manual {
			f["downloadUrl"] = nil
		}
		return f
	}
	switch path := strings.Join(parts, "/"); {
	case path == "mods/search" && q.Get("classId") == strconv.Itoa(curseWorlds):
		if q.Get("index") != "0" {
			return send(obj{"data": []obj{curseMod(80, curseWorlds)}, "pagination": obj{"totalCount": 2}})
		}
		return send(obj{"data": []obj{curseMod(81, curseWorlds)}, "pagination": obj{"totalCount": 2}})
	case path == "mods/search" && q.Get("classId") == strconv.Itoa(curseAddons):
		if q.Get("gameId") != curseBedrock || q.Has("searchFilter") && q.Get("searchFilter") == "" {
			return send(obj{"data": []obj{}, "pagination": obj{"totalCount": 0}})
		}
		return send(obj{"data": []obj{curseMod(70, curseAddons)}, "pagination": obj{"totalCount": 1}})
	case path == "mods/70/files":
		return send(obj{"data": []obj{x.addon(7001), x.addon(7002), x.addon(7003), x.addon(7004), x.addon(7005)}})
	case strings.HasPrefix(path, "mods/70/files/"):
		id, _ := strconv.Atoi(parts[3])
		return send(obj{"data": x.addon(id)})
	case path == "mods/80/files":
		return send(obj{"data": []obj{x.world(8001), x.world(8002), x.world(8003), x.world(8004)}})
	case strings.HasPrefix(path, "mods/80/files/"):
		id, _ := strconv.Atoi(parts[3])
		return send(obj{"data": x.world(id)})
	case path == "mods/search" && q.Get("classId") == strconv.Itoa(cursePacks):
		other := curseMod(91, cursePacks)
		other["latestFilesIndexes"] = []obj{{"gameVersion": mc, "modLoader": 5}}
		return send(obj{"data": []obj{other, curseMod(90, cursePacks)}, "pagination": obj{"totalCount": 2}})
	case path == "mods/90/files":
		return send(obj{"data": []obj{pack("9001"), pack("9002")}})
	case strings.HasPrefix(path, "mods/90/files/"):
		return send(obj{"data": pack(parts[3])})
	case path == "mods" || path == "mods/files":
		var in struct {
			Mods  []int `json:"modIds"`
			Files []int `json:"fileIds"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		list := []obj{}
		for _, id := range in.Mods {
			if id == 70 {
				list = append(list, curseMod(70, curseAddons))
			} else if id == 80 {
				list = append(list, curseMod(80, curseWorlds))
			} else if id == 90 {
				list = append(list, curseMod(90, cursePacks))
			} else if curseTestMods[id] != "" {
				list = append(list, curseMod(id, map[bool]int{true: 12, false: 6}[id == 33]))
			}
		}
		for _, id := range in.Files {
			if curseTestMods[id/100] != "" {
				list = append(list, file(id/100, id))
			}
		}
		return send(obj{"data": list})
	}
	return false
}

func (f *fixture) packs(t *testing.T) {
	t.Helper()
	f.key(t)
	f.sites.set(f.sites.addPacks)
}

// packFilesLeft names the files that were not deleted, except for modpacks from
// Modrinth, which may be kept.
func (f *fixture) packFilesLeft(t *testing.T) string {
	all, err := os.ReadDir(f.Dir)
	if err != nil {
		t.Fatal(err)
	}
	left := []string{}
	for _, x := range all {
		if n := x.Name(); strings.HasPrefix(n, "new-") || strings.HasPrefix(n, "pack-") && !strings.HasPrefix(n, "pack-modrinth-") {
			left = append(left, x.Name())
		}
	}
	return strings.Join(left, ", ")
}

// contents shows the mods of a pack, with - for those that are left out and !
// for those that have to be uploaded.
func contents(o obj) string {
	out := []string{}
	for _, x := range o["mods"].([]any) {
		m := x.(obj)
		s := m["name"].(string)
		if m["install"] == false {
			s = "-" + s
		}
		if m["manual_url"] != nil {
			s = "!" + s
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

func packBody(f *fixture, name, source, project, version string, more obj) obj {
	b := obj{"source": source, "project_id": project, "version_id": version, "name": name, "host_id": f.host, "exposure": "proxy_only", "eula_accepted": true, "memory_mb": 1024}
	maps.Copy(b, more)
	return b
}

func TestBrowseModpacks(t *testing.T) {
	f := setup(t)
	f.sites.set(f.sites.addPacks)
	out := f.Must(t, "GET", "/modpacks", nil)
	check(t, "without a key", fmt.Sprint(out["unavailable"]), "[map[reason:key_missing source:curseforge]]")
	f.key(t)
	out = f.Must(t, "GET", "/modpacks?q=pack&minecraft_version="+mc, nil)
	found := []string{}
	for _, x := range out["items"].([]any) {
		found = append(found, x.(obj)["source"].(string)+" "+x.(obj)["project_id"].(string))
	}
	check(t, "packs", strings.Join(found, ", "), "modrinth PackOne1, curseforge 90")

	out = f.Must(t, "GET", "/modpacks?category=kitchen-sink", nil)
	check(t, "without the category", fmt.Sprint(out["unavailable"]), "[map[reason:no_category source:curseforge]]")
	f.Fails(t, "invalid_request", "GET", "/modpacks?category=anarchy", nil) // only servers have it

	out = f.Must(t, "GET", "/modpacks?kind=server", nil)
	servers := out["items"].([]any)
	check(t, "servers with a pack", len(servers), 1)
	one := servers[0].(obj)
	check(t, "server", fmt.Sprint(one["name"], " ", one["project_id"], " ", one["url"], " ", out["unavailable"]), "Pebble Bay PackOne1 https://modrinth.com/project/Server01 []")

	found = nil
	for _, v := range f.list(t, "/modpacks/versions?source=modrinth&project_id=PackOne1") {
		found = append(found, fmt.Sprint(v["version_id"], " ", v["loader"], " ", v["problem"]))
	}
	check(t, "versions", strings.Join(found, ", "), "packbad1 Fabric <nil>, packneo1 NeoForge <nil>, packold1 Forge too_old, packquil Fabric <nil>, packtxt1 Fabric <nil>, packv001 Fabric <nil>")
	check(t, "versions on CurseForge", fmt.Sprint(len(f.list(t, "/modpacks/versions?source=curseforge&project_id=90"))), "2")

	path := "/modpacks/contents?source=modrinth&project_id=PackOne1&version_id="
	for version, code := range map[string]string{"packquil": "unsupported_software", "packold1": "unsupported_software", "packbad1": "archive_invalid",
		"packtxt1": "archive_invalid", "unknown1": "not_found"} {
		f.Fails(t, code, "GET", path+version, nil)
	}
	f.Fails(t, "plugin_manual_download", "GET", "/modpacks/contents?source=curseforge&project_id=90&version_id=9002", nil)
	out = f.Must(t, "GET", path+"packneo1", nil)
	check(t, "for NeoForge", fmt.Sprint(out["software"], " ", out["minecraft_version"], " ", out["loader_version"]), "neoforge 1.21.4 21.4.156")
	out = f.Must(t, "GET", path+"packv001", nil)
	check(t, "contents", contents(out), "Bundled-Mod.jar, !elsewher.jar, -Name of ClientOn, -Name of EnvOnly1, Name of LibOnly1, Name of MainMod1, Name of P7dR8mSH")
	check(t, "made for", fmt.Sprint(out["software"], " ", out["minecraft_version"], " ", out["loader_version"], " ", out["image"], " ", out["new_image"]),
		"fabric 1.21.4 0.16.9 docker.io/itzg/minecraft-server:java21 true")
	out = f.Must(t, "GET", "/modpacks/contents?source=curseforge&project_id=90&version_id=9001", nil)
	check(t, "contents on CurseForge", contents(out), "!Handmade, JEI, -Minimap, !Project 35")
	check(t, "kept files", f.packFilesLeft(t), "")
	f.sites.set(func() {
		p := f.sites.packs["curseforge 9001"]
		p.content = []byte("no archive")
		f.sites.packs["curseforge 9001"] = p
	})
	f.Fails(t, "archive_invalid", "GET", "/modpacks/contents?source=curseforge&project_id=90&version_id=9001", nil)
	check(t, "kept files after a damaged pack", f.packFilesLeft(t), "")
}

func TestDeployModpack(t *testing.T) {
	f := setup(t)
	f.packs(t)
	manual := func(id string) obj { return obj{"source": "manual", "project_id": id} }
	body := func(name string, more obj) obj {
		return packBody(f, name, "modrinth", "PackOne1", "packv001", more)
	}
	f.Fails(t, "eula_not_accepted", "POST", "/modpack-servers", body("bad", obj{"eula_accepted": false}))
	f.Fails(t, "plugin_manual_download", "POST", "/modpack-servers", body("bad", nil))
	f.Fails(t, "invalid_request", "POST", "/modpack-servers", body("bad", obj{"leave_out": []obj{manual("other.jar")}}))
	_, up := f.upload(t, "any.jar", jar("wrong"))
	uploads := func(sha any) []obj {
		return []obj{{"mod": manual("elsewher.jar"), "file_name": "any.jar", "sha256": sha}}
	}
	f.Fails(t, "download_mismatch", "POST", "/modpack-servers", body("bad", obj{"uploads": uploads(up["version_id"])}))
	_, up = f.upload(t, "any.jar", jar("elsewher"))

	proxy := f.deploy(t, "proxy", "velocity", obj{"exposure": "direct", "host_port": 25565})
	out := f.Must(t, "POST", "/modpack-servers", body("packed", obj{"uploads": uploads(up["version_id"]), "add": []obj{{"source": "modrinth", "project_id": "EnvOnly1"}},
		"proxy": obj{"proxy_id": proxy, "alias": "packed", "confirm_restarts": true}, "settings": obj{"properties": obj{"allow-flight": "false"}}}))
	id := out["instance"].(obj)["id"].(string)
	check(t, "deployed", f.batch(t, out["batch"]), "succeeded")

	list := f.Must(t, "GET", "/instances/"+id+"/plugins", nil)
	check(t, "the pack", fmt.Sprint(list["modpack"].(obj)["name"], " ", list["modpack"].(obj)["version_name"], " ", list["modpack"].(obj)["loader_version"]), "Name of PackOne1 1.0-packv001 0.16.9")
	got := []string{}
	for _, x := range list["items"].([]any) {
		m := x.(obj)
		s := m["name"].(string)
		if m["from_modpack"] == true {
			s += " (pack)"
		}
		if m["locked"] == true {
			s += " (locked)"
		}
		got = append(got, s)
	}
	check(t, "mods", strings.Join(got, ", "), "Bundled-Mod.jar (pack), elsewher.jar (pack), FabricProxy-Lite (locked), Name of EnvOnly1 (pack), Name of LibOnly1 (pack), Name of MainMod1 (pack), Name of P7dR8mSH (pack)")
	check(t, "settings", f.sql(t, `SELECT settings ->> 'properties' FROM settings_revisions WHERE instance_id = $1`, id), `{"level-type": "minecraft:large_biomes", "allow-flight": "false"}`)
	check(t, "steps", f.sql(t, `SELECT string_agg(s.name || ' ' || s.state, ', ' ORDER BY position) FROM job_steps s JOIN jobs j ON j.id = s.job_id WHERE j.type = 'deploy' AND j.instance_id = $1`, id),
		"get_files succeeded, pull_image succeeded, create_volume succeeded, unpack succeeded, write_config succeeded, create_container succeeded, start succeeded, health_check succeeded")
	check(t, "progress", f.sql(t, `SELECT s.message FROM job_steps s JOIN jobs j ON j.id = s.job_id WHERE s.name = 'get_files' AND j.instance_id = $1`, id), "6 of 6 mods")
	check(t, "image", f.sql(t, `SELECT string_agg(reference, ' ') FROM approved_images WHERE reference LIKE '%java21'`), "docker.io/itzg/minecraft-server:java21")
	check(t, "templates", fmt.Sprint(len(f.list(t, "/templates"))), "7")
	f.Fails(t, "wrong_state", "PUT", "/instances/"+id+"/version", obj{"minecraft_version": "1.21.5", "accept_world_upgrade": true, "warning_seconds": 0})

	// One for NeoForge gets the mod that its server needs behind a proxy.
	out = f.Must(t, "POST", "/modpack-servers", packBody(f, "gears", "modrinth", "PackOne1", "packneo1", obj{"proxy": obj{"proxy_id": proxy, "alias": "gears", "confirm_restarts": true}}))
	gears := out["instance"].(obj)["id"].(string)
	check(t, "deployed for NeoForge", f.batch(t, out["batch"]), "succeeded")
	check(t, "software", out["instance"].(obj)["software"].(string), "neoforge")
	check(t, "mods for NeoForge", f.plugins(t, gears), "Proxy Compatible Forge pcfneo01!")

	// The mods are managed like any other.
	f.state(t, id, "running")
	f.do(t, "succeeded", "POST", "/instances/"+id+"/plugin-changes", obj{"changes": []obj{change1("disable", "modrinth", "MainMod1", "")}, "restart": true, "warning_seconds": 0})

	// A damaged download fails the job, and nothing stays.
	f.sites.set(func() { f.sites.damaged["mainmod1"] = true })
	out = f.Must(t, "POST", "/modpack-servers", body("broken", obj{"leave_out": []obj{manual("elsewher.jar")}}))
	check(t, "damaged", f.job(t, out["job"]), "failed download_mismatch")
	check(t, "removed", f.sql(t, `SELECT string_agg(i.name, ' ') FROM instances i JOIN volumes v ON v.id = i.volume_id JOIN volume_modpacks p ON p.volume_id = v.id WHERE v.state <> 'deleted'`), "packed gears")
}

func TestDeployCurseForgePack(t *testing.T) {
	f := setup(t)
	f.packs(t)
	_, up := f.upload(t, "Handmade.jar", jar("3201"))
	hand := obj{"source": "curseforge", "project_id": "32"}
	out := f.Must(t, "POST", "/modpack-servers", packBody(f, "cursed", "curseforge", "90", "9001", obj{"leave_out": []obj{{"source": "curseforge", "project_id": "35"}},
		"uploads": []obj{{"mod": hand, "file_name": "Handmade.jar", "sha256": up["version_id"]}}}))
	id := out["instance"].(obj)["id"].(string)
	check(t, "deployed", f.job(t, out["job"]), "succeeded")
	check(t, "mods", f.sql(t, `SELECT string_agg(concat_ws(' ', project_id, project_name, file_name), ', ' ORDER BY project_id) FROM volume_plugins`), "31 JEI.jar, 32 Handmade.jar")
	check(t, "nothing of their data is kept", f.sql(t, `SELECT concat_ws(' ', project_id, project_name, version_name) FROM volume_modpacks`), "90")
	check(t, "kept files", f.packFilesLeft(t), "")
	if p := f.Must(t, "GET", "/instances/"+id+"/plugins", nil)["modpack"].(obj); p["version_name"] != "Pack 9001" {
		t.Error(p)
	}
	if f.sites.leaked {
		t.Error("the key went elsewhere")
	}
}

func TestPackBundle(t *testing.T) {
	x := newStandIn(t)
	x.addPacks()
	s := &Service{Config: Config{}, hangar: newHangar("t"), modrinth: newModrinth("t"), curseforge: newCurseForge("t"), geysermc: newGeyserMC("t", nil), ourOwn: newOurOwn("t", newModrinth("t")), packFiles: newPackFiles("t")}
	x.use(s)
	s.files, _ = openStore(t.TempDir())
	content := x.packs["modrinth packv001"].content
	z, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil {
		t.Fatal(err)
	}
	p := &pack{path: s.files.pack("modrinth", "packv001")}
	if err := os.WriteFile(p.path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := p.readModrinth(z, s.packFiles["modrinth"]); err != nil {
		t.Fatal(err)
	}
	check(t, "to download", strings.Join(slices.Sorted(maps.Keys(p.extra)), " "), "config/extra/data.zip")
	data := t.TempDir() + "/data"
	os.WriteFile(data, []byte("data"), 0o600)
	got, err := p.bundle(s.files, map[string]string{"config/extra/data.zip": data})
	if err != nil {
		t.Fatal(err)
	}
	f, _ := os.Open(got.path)
	defer f.Close()
	g, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var list []string
	for r := tar.NewReader(g); ; {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r)
		list = append(list, h.Name+"="+string(b))
	}
	check(t, "bundle", strings.Join(list, ", "), "config/both.toml=server, config/main.toml=from = 'overrides', config/extra/data.zip=data")
}

func TestNotForServer(t *testing.T) {
	for name, want := range map[string]bool{"config/a.toml": false, "kubejs/server_scripts/x.js": false, "world/level.dat": false, "mods/readme.txt": false, "resourcepacks/a.zip": true, "options.txt": true,
		"OptionsOF.txt": true, "servers.dat_old": true, "eula.txt": true, "forge-installer.jar": true, "libraries/x.jar": true, ".fabric-manifest.json": true, ".craftmatrix/x": true, "server.properties": true, "config/server.properties": false} {
		if notForServer(name) != want {
			t.Error(name)
		}
	}
}

func init() { retryAfter = time.Millisecond }

// The files of a backup decide which modpack a server has.
func TestRestoreModpack(t *testing.T) {
	f := setup(t)
	f.packs(t)
	out := f.Must(t, "POST", "/modpack-servers", packBody(f, "packed", "modrinth", "PackOne1", "packv001", obj{"leave_out": []obj{{"source": "manual", "project_id": "elsewher.jar"}}}))
	packed := out["instance"].(obj)["id"].(string)
	check(t, "deployed", f.job(t, out["job"]), "succeeded")
	plain := f.deploy(t, "plain", "fabric", nil)
	version := f.Must(t, "GET", "/instances/"+packed, nil)["minecraft_version"]
	if _, err := f.Pool.Exec(t.Context(), `UPDATE instances SET minecraft_version = $2 WHERE id = $1`, plain, version); err != nil {
		t.Fatal(err)
	}
	f.state(t, packed, "running")
	f.state(t, plain, "running")
	backups := map[string]string{}
	for _, id := range []string{packed, plain} {
		f.do(t, "succeeded", "POST", "/instances/"+id+"/backups", obj{})
	}
	for _, b := range f.list(t, "/backups") {
		backups[b["name"].(string)] = b["id"].(string)
	}
	loader := func(id string) string {
		return f.sql(t, `SELECT coalesce((SELECT concat_ws(' ', p.project_id, p.loader_version, u.username) FROM volume_modpacks p
			JOIN instances i ON i.volume_id = p.volume_id JOIN users u ON u.id = p.installed_by WHERE i.id = $1), 'none')`, id)
	}
	restore := func(name, id, to string) string {
		f.state(t, id, "running")
		batch := f.Must(t, "POST", "/backups/"+backups[name]+"/restore", obj{"instance_id": id, "confirm_name": to, "backup_first": false})
		check(t, "restore "+name+" to "+to, f.batch(t, batch), "succeeded")
		return f.sql(t, `SELECT string_agg(type, ' ' ORDER BY batch_position) FROM jobs WHERE batch_id = $1`, batch["id"])
	}
	before := loader(packed)
	// Another loader needs a new container, so the settings are applied as well.
	check(t, "jobs", restore("packed", plain, "plain"), "stop backup restore_backup configure_instance")
	check(t, "with the pack", loader(plain), before)
	check(t, "jobs", restore("plain", packed, "packed"), "stop backup restore_backup configure_instance")
	check(t, "without the pack", loader(packed), "none")
	check(t, "jobs", restore("plain", packed, "packed"), "restore_backup")
}

func TestDamagedPackFile(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, err := z.CreateHeader(&zip.FileHeader{Name: "overrides/config/a.toml", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(w, "hello = 1")
	z.Close()
	for text, fine := range map[string]bool{"hello": true, "jello": false} {
		raw := bytes.Replace(b.Bytes(), []byte("hello"), []byte(text), 1)
		r, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if err != nil {
			t.Fatal(err)
		}
		p := &pack{inside: map[string]string{"config/a.toml": "overrides/config/a.toml"}}
		if err := p.writeBundle(io.Discard, r, nil); (err == nil) != fine {
			t.Errorf("%s: %v", text, err)
		}
	}
}
