package plugins

import (
	"archive/zip"
	"cmp"
	"context"
	"net/url"
	"os"
	"slices"
	"testing"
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
			for _, sort := range []string{byDownloads, byUpdated} {
				found, more, err := c.from.search(ctx, c.on, "", query{Sort: sort, Category: "world"}, 1)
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
	}{{newHangar(agent), target{anyPlugin, ""}}, {newHangar(agent), target{"paper", "1.21.4"}}, {m, target{anyPlugin, ""}}, {m, target{anyMod, ""}}, {m, target{anyMod, "1.21.4"}}, {m, target{dataPack, ""}}, {m, target{resourcePack, ""}}} {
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
		{"5FFgwNNP", "YQpPe5Iu", "fabric 1.21.1 0.20.1"}, // Cobblemon
		{"l9m9tuPN", "M8j2mfGj", "forge 1.20.1 47.4.10"}, // Zombie Invade 100 Days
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
