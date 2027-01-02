package plugins

import (
	"archive/zip"
	"cmp"
	"context"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"craftmatrix/internal/plugins/categories"
)

// TestLiveSites asks the real Hangar and Modrinth, to notice when they change.
// It only runs with CRAFTMATRIX_LIVE_SITES=1. CurseForge needs a key, so it is
// not covered.
func TestLiveSites(t *testing.T) {
	if os.Getenv("CRAFTMATRIX_LIVE_SITES") == "" {
		t.Skip("CRAFTMATRIX_LIVE_SITES is not set")
	}
	const agent = "plugin-client-test/1.0"
	files, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name    string
		from    source
		on      target
		query   string // empty to use the id
		project string // expected name
		id      string
	}{
		{"Hangar for Paper", newHangar(agent), target{"paper", "1.21.4"}, "ViaBackwards", "ViaBackwards", ""},
		{"Hangar for Velocity", newHangar(agent), target{"velocity", ""}, "ViaVersion", "ViaVersion", ""},
		{"Modrinth for Paper", newModrinth(agent), target{"paper", "1.21.4"}, "LuckPerms", "LuckPerms", ""},
		{"Modrinth for Velocity", newModrinth(agent), target{"velocity", ""}, "LuckPerms", "LuckPerms", ""},
		{"Modrinth for Fabric", newModrinth(agent), target{"fabric", "1.21.4"}, "Lithium", "Lithium", ""},
		{"Mod for Fabric", newModrinth(agent), target{"fabric", "1.21.4"}, "", "FabricProxy-Lite", forwardingMods["fabric"]},
		{"Mod for Forge", newModrinth(agent), target{"forge", "1.20.1"}, "", "Proxy Compatible Forge", forwardingMods["forge"]},
		{"Mod for NeoForge", newModrinth(agent), target{"neoforge", "1.21.1"}, "", "Proxy Compatible Forge", forwardingMods["neoforge"]},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			if c.query != "" {
				found, more, err := c.from.search(ctx, c.on, "", query{Text: c.query, Sort: byRelevance}, 0)
				if err != nil {
					t.Fatal(err)
				}
				for _, p := range found {
					if p.Name == c.project {
						c.id = p.ID
					}
				}
				t.Log(len(found), "found, more:", more)
				if c.id == "" {
					t.Fatalf("no %s in %+v", c.project, found)
				}
			}
			gameplay, ok := categories.Find(c.on.kind(), map[string]string{anyPlugin: "gameplay", anyMod: "game-mechanics"}[c.on.kind()])
			if !ok {
				t.Fatal("no category")
			}
			for _, sort := range []string{byDownloads, byUpdated} {
				found, more, err := c.from.search(ctx, c.on, "", query{Sort: sort, Category: gameplay}, 1)
				if err != nil || len(found) == 0 || more != (len(found) == pageSize) {
					t.Fatalf("browsing by %s: %d found, more %v, %v", sort, len(found), more, err)
				}
				if !slices.IsSortedFunc(found, func(a, b project) int {
					if sort == byUpdated {
						return b.Updated.Compare(a.Updated)
					}
					return cmp.Compare(b.Downloads, a.Downloads)
				}) {
					t.Errorf("not sorted by %s: %+v", sort, found)
				}
			}
			withPicture, err := c.from.projects(ctx, "", []string{c.id})
			if err != nil {
				t.Fatal(err)
			}
			q, err := url.Parse(withPicture[c.id].Picture)
			if err != nil || q.Path == "" {
				t.Fatalf("no picture: %+v, %v", withPicture, err)
			}
			if _, err := files.picture(ctx, c.from.site().pictures, q.Query().Get("address")); err != nil {
				t.Error("picture:", err)
			}
			list, err := c.from.releases(ctx, c.on, "", c.id)
			if err != nil || len(list) == 0 {
				t.Fatal("no versions", err)
			}
			t.Logf("%d versions, newest %+v", len(list), list[0])
			p, r, fits, err := c.from.release(ctx, c.on, "", c.id, list[0].ID)
			if err != nil || !fits || p.Name != c.project || p.ID != c.id {
				t.Fatalf("release: %+v fits %v, %v", p, fits, err)
			}
			got, err := files.download(ctx, c.from.site(), "", r, maxFile)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("downloaded %+v", got)
			old := item{ProjectID: c.id, VersionID: list[len(list)-1].ID}
			n, err := c.from.news(ctx, c.on, "", []item{old})
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%s from %s: %+v", c.project, old.VersionID, n[c.id].Update)
			ids := []string{c.id}
			for _, d := range r.Needs {
				if d.ProjectID != "" {
					ids = append(ids, d.ProjectID)
				}
			}
			names, err := c.from.projects(ctx, "", ids)
			if err != nil || len(names) != len(ids) {
				t.Fatalf("names of %v: %+v, %v", ids, names, err)
			}
			t.Logf("names: %+v", names)
		})
	}
}

// TestLiveCategories tells which categories of the sites are missing in ours,
// and that a search with each of ours finds something. CurseForge needs a key.
func TestLiveCategories(t *testing.T) {
	if os.Getenv("CRAFTMATRIX_LIVE_SITES") == "" {
		t.Skip("CRAFTMATRIX_LIVE_SITES is not set")
	}
	ctx := context.Background()
	h, m := newHangar("plugin-client-test/1.0"), newModrinth("plugin-client-test/1.0")
	ours := func(kind, source string) (all []string) {
		for _, c := range categories.Of(kind) {
			all = append(all, c.Slugs(source)...)
		}
		return all
	}
	var tags []struct {
		Name string `json:"name"`
		Type string `json:"project_type"`
	}
	if err := m.call(ctx, m.base+"/tag/category", "", nil, &tags); err != nil || len(tags) < 50 {
		t.Fatal(len(tags), err)
	}
	theirs := map[string][]string{}
	for _, x := range tags {
		theirs[x.Type] = append(theirs[x.Type], x.Name)
	}
	for kind, name := range map[string]string{"plugin": "mod", "mod": "mod", "data_pack": "mod", "modpack": "modpack", "resource_pack": "resourcepack", "shader": "shader", "server": "minecraft_java_server"} {
		have := ours(kind, "modrinth")
		for _, x := range theirs[name] {
			if !slices.Contains(have, x) {
				t.Errorf("%s: %s is missing", kind, x)
			}
		}
		if len(have) != len(theirs[name]) {
			t.Errorf("%s: %d here and %d on Modrinth", kind, len(have), len(theirs[name]))
		}
	}
	for _, c := range categories.Of("plugin") {
		if len(c.Slugs("hangar")) == 0 {
			continue
		}
		if found, _, err := h.search(ctx, target{anyPlugin, ""}, "", query{Sort: byDownloads, Category: c}, 0); err != nil || len(found) == 0 {
			t.Errorf("%s on Hangar: %d found, %v", c.Name, len(found), err)
		}
	}
	for _, kind := range []string{"resource_pack", "shader"} {
		for _, c := range categories.Of(kind) {
			if len(c.Slugs("modrinth")) == 0 {
				continue
			}
			if found, _, err := m.search(ctx, target{kind, ""}, "", query{Sort: byDownloads, Category: c}, 0); err != nil || len(found) == 0 {
				t.Errorf("%s, %s on Modrinth: %d found, %v", kind, c.Name, len(found), err)
			}
		}
	}
	for _, c := range categories.Of("server") {
		if found, _, err := m.searchServers(ctx, "", query{Sort: byDownloads, Category: c}, 0); err != nil || len(found) == 0 {
			t.Errorf("servers, %s: %d found, %v", c.Name, len(found), err)
		}
	}
	for _, c := range categories.Of("modpack") {
		if len(c.Slugs("modrinth")) == 0 {
			continue
		}
		if found, _, err := m.searchPacks(ctx, "", "", query{Sort: byDownloads, Category: c}, 0); err != nil || len(found) == 0 {
			t.Errorf("modpacks, %s: %d found, %v", c.Name, len(found), err)
		}
	}
}

// TestLiveBrowse looks for things without a server.
func TestLiveBrowse(t *testing.T) {
	if os.Getenv("CRAFTMATRIX_LIVE_SITES") == "" {
		t.Skip("CRAFTMATRIX_LIVE_SITES is not set")
	}
	const agent = "plugin-client-test/1.0"
	ctx, m := context.Background(), newModrinth(agent)
	what := query{Sort: byDownloads}
	for _, c := range []struct {
		from source
		on   target
	}{{newHangar(agent), target{anyPlugin, ""}}, {newHangar(agent), target{"paper", "1.21.4"}}, {m, target{anyPlugin, ""}}, {m, target{anyMod, ""}}, {m, target{anyMod, "1.21.4"}}, {m, target{dataPack, ""}}, {m, target{resourcePack, ""}}, {m, target{shader, ""}}} {
		found, more, err := c.from.search(ctx, c.on, "", what, 0)
		if err != nil || len(found) != pageSize || !more {
			t.Fatalf("%s %+v: %d found, more %v, %v", c.from.site().name, c.on, len(found), more, err)
		}
		t.Log(c.from.site().name, c.on, found[0].Name, found[1].Name)
	}
	servers, more, err := m.searchServers(ctx, "1.21.1", what, 0)
	if err != nil || !more {
		t.Fatal("servers:", len(servers), more, err)
	}
	packs := 0
	for _, p := range servers {
		if p.ID == "" {
			continue
		}
		if packs++; packs > 3 {
			break
		}
		list, err := m.packReleases(ctx, "", p.ID)
		if err != nil || len(list) == 0 {
			t.Errorf("%s has no pack: %v", p.Name, err)
			continue
		}
		t.Log(p.Name, p.URL, list[0].Name, list[0].Loader, list[0].Minecraft)
	}
	if packs == 0 {
		t.Error("no server has a pack")
	}
}

// TestLiveModpacks reads real packs, without downloading their mods.
func TestLiveModpacks(t *testing.T) {
	if os.Getenv("CRAFTMATRIX_LIVE_SITES") == "" {
		t.Skip("CRAFTMATRIX_LIVE_SITES is not set")
	}
	const agent = "plugin-client-test/1.0"
	ctx, m := context.Background(), newModrinth(agent)
	files, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	found, _, err := m.searchPacks(ctx, "", "1.21.1", query{Text: "Cobblemon", Sort: byRelevance}, 0)
	if err != nil || !slices.ContainsFunc(found, func(p project) bool { return p.ID == "5FFgwNNP" }) {
		t.Fatalf("searching: %+v, %v", found, err)
	}
	list, err := m.packReleases(ctx, "", "5FFgwNNP")
	if err != nil || len(list) == 0 {
		t.Fatal(list, err)
	}
	for _, c := range []struct{ project, version, on string }{
		{"5FFgwNNP", "YQpPe5Iu", "fabric 1.21.1 0.20.1"},     // Cobblemon
		{"l9m9tuPN", "M8j2mfGj", "forge 1.20.1 47.4.10"},     // Zombie Invade 100 Days
		{"mHMxXbIu", "fF4SbfGc", "neoforge 1.21.1 21.1.264"}, // Cobblemon for NeoForge
	} {
		t.Run(c.project, func(t *testing.T) {
			p := &pack{path: files.pack("modrinth", c.version)}
			if p.project, p.release, err = m.packRelease(ctx, "", c.project, c.version); err != nil {
				t.Fatal(err)
			}
			w := newPackFiles(agent)["modrinth"]
			got, err := files.download(ctx, w, "", p.release.release, maxPack)
			if err != nil {
				t.Fatal(err)
			}
			p.path = got.path
			z, err := zip.OpenReader(p.path)
			if err != nil {
				t.Fatal(err)
			}
			defer z.Close()
			if err := p.readModrinth(&z.Reader, w); err != nil {
				t.Fatal(err)
			}
			if err := m.describePack(ctx, "", p); err != nil {
				t.Fatal(err)
			}
			p.finish()
			if on := p.Software + " " + p.Minecraft + " " + p.Loader; on != c.on {
				t.Error("made for", on)
			}
			for _, x := range p.mods {
				t.Log(map[bool]string{true: "left out ", false: "installed"}[x.clientOnly], x.Source, x.label(), x.from.ManualURL)
			}
			b, err := p.bundle(files, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%d mods, %d MB of memory, %d MB of disk, %d other files in %d bytes, settings %v, to download %v", len(p.mods), p.memoryMB(), p.diskMB(), len(p.inside), b.size, p.properties, p.extra)
		})
	}
}

// Moves a server from a real modpack to the newest version of the pack. Only the
// host is a stand-in.
func TestLiveModpackUpdate(t *testing.T) {
	if os.Getenv("CRAFTMATRIX_LIVE_SITES") == "" {
		t.Skip("CRAFTMATRIX_LIVE_SITES is not set")
	}
	const agent = "plugin-client-test/1.0"
	f := setup(t)
	m := newModrinth(agent)
	f.modrinth.base, f.modrinth.plain, f.modrinth.files = m.base, m.plain, m.files
	f.packFiles["modrinth"] = newPackFiles(agent)["modrinth"]
	const project = "5FFgwNNP" // Cobblemon
	list, err := m.packReleases(t.Context(), "", project)
	if err != nil {
		t.Fatal(err)
	}
	list = slices.DeleteFunc(list, func(r packRelease) bool { return !strings.EqualFold(r.Loader, "fabric") || r.Channel != "release" })
	if len(list) < 2 {
		t.Fatal(list)
	}
	to, from := list[0], list[1]
	t.Log("from", from.Name, from.Minecraft, "to", to.Name, to.Minecraft)
	byHand := func(from obj) (out []obj) {
		for _, x := range from["mods"].([]any) {
			if m := x.(obj); m["manual_url"] != nil {
				out = append(out, obj{"source": m["source"], "project_id": m["project_id"]})
			}
		}
		return append([]obj{}, out...)
	}
	look := f.Must(t, "GET", "/modpacks/contents?source=modrinth&project_id="+project+"&version_id="+from.ID, nil)
	out := f.Must(t, "POST", "/modpack-servers", packBody(f, "real", "modrinth", project, from.ID, obj{"leave_out": byHand(look), "memory_mb": 4096}))
	// Downloads take longer than the tests with stand-ins wait.
	ended := func(table string, id any) {
		t.Helper()
		for end := time.Now().Add(3 * time.Minute); time.Now().Before(end); time.Sleep(time.Second) {
			if f.sql(t, `SELECT (finished_at IS NOT NULL)::text FROM `+table+` WHERE id = $1`, id) == "true" {
				break
			}
		}
	}
	ended("jobs", out["job"].(obj)["id"])
	if s := f.job(t, out["job"]); s != "succeeded" {
		t.Fatal(s)
	}
	id := out["instance"].(obj)["id"].(string)
	f.state(t, id, "running")
	if u, _, err := f.ModpackUpdate(t.Context(), id); err != nil || u == nil || u.VersionID != to.ID {
		t.Error("newest version", u, err)
	}
	look = f.Must(t, "GET", "/instances/"+id+"/modpack-update?version_id="+to.ID, nil)
	t.Log(changed(look))
	batch := f.Must(t, "POST", "/instances/"+id+"/modpack-update", obj{"version_id": to.ID, "accept_world_upgrade": true, "leave_out": byHand(look), "warning_seconds": 0})
	ended("job_batches", batch["id"])
	if s := f.batch(t, batch); s != "succeeded" {
		t.Fatal(s, f.sql(t, `SELECT string_agg(concat_ws(' ', type, state, error_message), ', ') FROM jobs WHERE batch_id = $1`, batch["id"]))
	}
	t.Log(f.mods(t, id))
}
