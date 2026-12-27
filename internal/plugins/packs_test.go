package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// send uploads a file and returns the status and answer.
func (f *fixture) send(t *testing.T, method, path string, body []byte) (int, obj) {
	t.Helper()
	r, _ := http.NewRequest(method, f.API.URL+path, bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/octet-stream")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out obj
	json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

// packs shows a list as "file name", with marks for off (-) and an update (>).
func packs(list obj) string {
	out := []string{}
	for _, x := range list["items"].([]any) {
		p := x.(obj)
		s := fmt.Sprint(p["file_name"], " (", p["name"], ")")
		if p["enabled"] == false {
			s = "-" + s
		}
		if p["update"] != nil {
			s += ">" + p["update"].(obj)["version_id"].(string)
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

// inWorld lists the datapacks folder on the host.
func (f *fixture) inWorld(t *testing.T, id string) string {
	t.Helper()
	return names(f.Must(t, "GET", "/instances/"+id+"/files?path=world/datapacks", nil)["items"])
}

func version(source, project, version string) obj {
	return obj{"source": source, "project_id": project, "version_id": version}
}

func TestDataPacks(t *testing.T) {
	f := setup(t)
	id := f.deploy(t, "lobby", "paper", nil)
	at := "/instances/" + id + "/data-packs"
	search := "/instances/" + id + "/plugins/search?content=data_pack"
	check(t, "empty", fmt.Sprint(f.Must(t, "GET", at, nil)), "map[folder:world/datapacks items:[]]")

	r := f.Must(t, "GET", search, nil)
	check(t, "browse without a key", names(r["items"]), "Terralith")
	f.key(t)
	check(t, "browse", names(f.Must(t, "GET", search+"&q=e&sort=downloads", nil)["items"]), "Tree Feller Terralith")
	versions := []string{}
	for _, v := range f.list(t, "/instances/"+id+"/plugins/versions?content=data_pack&source=modrinth&project_id=Terralit") {
		versions = append(versions, v["version_id"].(string))
	}
	check(t, "versions for this server", fmt.Sprint(versions), "[terra002 terra001]")

	check(t, "installed", packs(f.Must(t, "POST", at, version("modrinth", "Terralit", "terra001"))), "Terralith-terra001-.zip (Terralith)>terra002")
	check(t, "marked as installed", fmt.Sprint(f.Must(t, "GET", search+"&source=modrinth", nil)["items"].([]any)[0].(obj)["installed"]), "true")
	f.Fails(t, "plugin_incompatible", "POST", at, version("modrinth", "Terralit", "terra003"))
	f.Fails(t, "plugin_incompatible", "POST", at, version("modrinth", "Terralit", "terramod"))
	f.sites.set(func() { f.sites.damaged["3101"] = true })
	f.Fails(t, "download_mismatch", "POST", at, version("curseforge", "31", "3101"))
	f.sites.set(func() { delete(f.sites.damaged, "3101") })

	// A pack that is off stays off when its version changes.
	name := "Terralith-terra001-.zip"
	check(t, "off", packs(f.Must(t, "PATCH", at, obj{"file_name": name, "enabled": false})), "-"+name+" (Terralith)>terra002")
	check(t, "off on the host", f.inWorld(t, id), name+".disabled")
	check(t, "updated", packs(f.Must(t, "POST", at, version("modrinth", "Terralit", "terra002"))), "-Terralith-terra002-.zip (Terralith)")
	check(t, "only the new one", f.inWorld(t, id), "Terralith-terra002-.zip.disabled")
	check(t, "on", packs(f.Must(t, "PATCH", at, obj{"file_name": "Terralith-terra002-.zip", "enabled": true})), "Terralith-terra002-.zip (Terralith)")

	// CurseForge's terms: only ids are kept.
	f.Must(t, "POST", at, version("curseforge", "31", "3101"))
	check(t, "kept from CurseForge", f.sql(t, `SELECT concat(project_name, version_name, project_url) FROM data_packs WHERE source = 'curseforge'`), "")

	good := zipped("pack.mcmeta", "{}", "data/a.json", "{}")
	for what, body := range map[string][]byte{"text": []byte("text"), "no pack": zipped("a", "b"), "in a folder": zipped("My/pack.mcmeta", "{}"), "resource pack": zipped("pack.mcmeta", "{}", "assets/a", "")} {
		if code, out := f.send(t, "PUT", at+"?file_name=mine.zip", body); code != 400 {
			t.Error(what, code, out)
		}
	}
	for _, name := range []string{"../a.zip", "a.jar"} {
		if code, _ := f.send(t, "PUT", at+"?file_name="+name, good); code != 400 {
			t.Error(name, code)
		}
	}
	code, out := f.send(t, "PUT", at+"?file_name=mine.zip", good)
	check(t, "upload", code, 200)
	check(t, "all", strings.Count(packs(out), ","), 2)
	code, _ = f.send(t, "PUT", at+"?file_name=mine.zip", zipped("pack.mcmeta", "{}", "data/b.json", "{}"))
	check(t, "upload again", code, 200)

	// What comes from elsewhere is listed too, also a changed file.
	put := func(name string, body []byte) {
		t.Helper()
		if code, out := f.send(t, "PUT", "/instances/"+id+"/files/content?replace=true&path=world/datapacks/"+name, body); code != 204 {
			t.Fatal(name, code, out)
		}
	}
	put("My%20Pack.zip", good)
	put("folder/pack.mcmeta", []byte("{}"))
	put("notes.txt", []byte("x"))
	put("mine.zip", []byte("something else"))
	list := f.Must(t, "GET", at, nil)
	check(t, "with others", packs(list), "folder (folder), mine.zip (mine.zip), My Pack.zip (My Pack.zip), Terralith-terra002-.zip (Terralith), Tree-Feller-3101-.zip (Tree Feller)")
	check(t, "changed file", fmt.Sprint(list["items"].([]any)[1].(obj)["source"]), "<nil>")
	f.Fails(t, "wrong_state", "PATCH", at, obj{"file_name": "folder", "enabled": false})
	f.Fails(t, "not_found", "PATCH", at, obj{"file_name": "../level.dat", "enabled": false})
	for _, name := range []string{"folder", "My%20Pack.zip", "mine.zip", "Tree-Feller-3101-.zip"} {
		f.Must(t, "DELETE", at+"?file_name="+name, nil)
	}
	f.Fails(t, "not_found", "DELETE", at+"?file_name=mine.zip", nil)
	check(t, "left in the world", f.inWorld(t, id), "Terralith-terra002-.zip notes.txt")
	check(t, "left in the database", f.sql(t, `SELECT string_agg(file_name, ' ') FROM data_packs`), "Terralith-terra002-.zip")

	proxy := f.deploy(t, "proxy", "velocity", obj{"exposure": "direct", "host_port": 25577})
	f.Fails(t, "wrong_state", "GET", "/instances/"+proxy+"/data-packs", nil)
	f.Fails(t, "wrong_state", "GET", "/instances/"+proxy+"/plugins/search?content=resource_pack", nil)
}

// showPack shows a resource pack as "name address required prompt".
func showPack(o any) string {
	p, ok := o.(obj)
	if !ok {
		return "none"
	}
	return fmt.Sprint(p["name"], " ", p["address"], " ", p["required"], " ", p["prompt"])
}

func TestResourcePack(t *testing.T) {
	f := setup(t)
	f.key(t)
	id := f.deploy(t, "lobby", "paper", nil)
	at := "/instances/" + id + "/resource-pack"
	check(t, "none", fmt.Sprint(f.Must(t, "GET", at, nil)), "map[active:<nil> upload_address:http://panel.example waiting:<nil>]")
	check(t, "browse", names(f.Must(t, "GET", "/instances/"+id+"/plugins/search?content=resource_pack&sort=downloads", nil)["items"]), "Faithful Fresh Animations")

	// Players get a pack from Modrinth there.
	fresh := f.sites.URL + "/modrinth/file/FreshAni/fresh001"
	out := f.Must(t, "PUT", at, obj{"pack": version("modrinth", "FreshAni", "fresh001"), "required": true, "prompt": `Use "this"` + "\n please"})
	check(t, "not applied", fmt.Sprint(out["job"]), "<nil>")
	waiting := out["resource_pack"].(obj)["waiting"].(obj)
	check(t, "waiting", showPack(waiting["pack"]), "Fresh Animations "+fresh+` true Use "this" please`)
	set := f.sql(t, `SELECT settings ->> 'properties' FROM settings_revisions WHERE state = 'pending'`)
	var props map[string]string
	json.Unmarshal([]byte(set), &props)
	var modrinth standInVersion
	for _, v := range standInVersions {
		if v.id == "fresh001" {
			modrinth = v
		}
	}
	check(t, "hash", props["resource-pack-sha1"], sum("sha1", modrinth.content()))
	check(t, "prompt", props["resource-pack-prompt"], `{"text":"Use \"this\" please"}`)

	// One change builds on another, and other settings stay.
	out = f.Must(t, "PUT", at, obj{"required": false, "prompt": nil, "restart": true})
	check(t, "job", f.job(t, out["job"]), "succeeded")
	view := f.Must(t, "GET", at, nil)
	check(t, "active", showPack(view["active"])+" "+fmt.Sprint(view["waiting"]), "Fresh Animations "+fresh+" false <nil> <nil>")
	f.state(t, id, "running")

	// CurseForge wants a key for its files, so players get them from here.
	out = f.Must(t, "PUT", at, obj{"pack": version("curseforge", "32", "3201"), "required": false, "prompt": nil})
	p := out["resource_pack"].(obj)["waiting"].(obj)["pack"].(obj)
	check(t, "name", p["name"].(string), "Faithful")
	address := p["address"].(string)
	if !strings.HasPrefix(address, "http://panel.example/api/v1/resource-packs/") || p["hosted"] != true {
		t.Error(address, p["hosted"])
	}
	local := f.API.URL + strings.TrimPrefix(address, "http://panel.example/api/v1")
	get := func(address string) (int, []byte) {
		t.Helper()
		res, err := http.Get(address)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, b
	}
	code, b := get(local)
	check(t, "download", code, 200)
	check(t, "address is the hash", strings.Contains(address, sum("sha1", b)), true)

	mine := zipped("pack.mcmeta", "{}", "assets/a.png", "x")
	if code, _ := f.send(t, "POST", "/resource-pack-uploads?file_name=mine.zip", zipped("pack.mcmeta", "{}", "data/a", "x")); code != 400 {
		t.Error("data pack:", code)
	}
	code, up := f.send(t, "POST", "/resource-pack-uploads?file_name=mine.zip", mine)
	check(t, "upload", code, 201)
	sha := sum("sha1", mine)
	check(t, "id", up["version_id"].(string), sha)
	if code, _ := get(f.API.URL + "/resource-packs/" + sha + ".zip"); code != 404 {
		t.Error("an upload that no server offers can be downloaded:", code)
	}
	f.Fails(t, "not_found", "PUT", at, obj{"pack": version("manual", "mine.zip", strings.Repeat("a", 40)), "required": false, "prompt": nil})
	out = f.Must(t, "PUT", at, obj{"pack": version("manual", "mine.zip", sha), "required": false, "prompt": nil, "restart": true})
	check(t, "job", f.job(t, out["job"]), "succeeded")
	check(t, "uploaded", showPack(f.Must(t, "GET", at, nil)["active"]), "mine.zip http://panel.example/api/v1/resource-packs/"+sha+".zip false <nil>")
	f.state(t, id, "running")

	// Only packs that no server offers are deleted, and only after a while.
	ctx := context.Background()
	if err := f.cleanResourcePacks(ctx, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if code, _ := get(local); code != 200 {
		t.Error("deleted too early:", code)
	}
	if _, err := f.Pool.Exec(ctx, `UPDATE resource_packs SET last_used_at = now() - interval '2 hours'`); err != nil {
		t.Fatal(err)
	}
	if err := f.cleanResourcePacks(ctx, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if code, _ := get(local); code != 404 {
		t.Error("kept:", code)
	}
	if code, _ := get(f.API.URL + "/resource-packs/" + sha + ".zip"); code != 200 {
		t.Error("deleted while in use:", code)
	}

	check(t, "removed", fmt.Sprint(f.Must(t, "DELETE", at, nil)["waiting"]), "map[error:<nil> pack:<nil> state:pending]")
	f.Fails(t, "wrong_state", "PUT", at, obj{"required": true, "prompt": nil})
}

func TestProperties(t *testing.T) {
	got := parseProperties("#Minecraft\n! x\nlevel-name=my\\ world\\u00e9\r\n resource-pack = https\\://a.example/b\\=c\nempty=\nkey\\:a:1\nflag\nbad=\\u12\n")
	check(t, "properties", got, map[string]string{"level-name": "my worldé", "resource-pack": "https://a.example/b=c", "empty": "", "key:a": "1", "flag": "", "bad": "12"})
	for raw, want := range map[string]string{`{"text":"Hi"}`: "Hi", `"Hi"`: "Hi", "Hi": "Hi", "": ""} {
		check(t, raw, promptText(raw), want)
	}
	check(t, "sizes", fmt.Sprint(largestPack("1.14.4")>>20, largestPack("1.17.1")>>20, largestPack("1.21.4")>>20, largestPack("26.3")>>20), "50 100 250 250")
}
