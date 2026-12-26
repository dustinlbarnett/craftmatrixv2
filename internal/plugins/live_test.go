package plugins

import (
	"context"
	"os"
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
	files := &store{t.TempDir()}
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
				found, more, err := c.from.search(ctx, c.on, "", c.query, 0)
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
			list, err := c.from.releases(ctx, c.on, "", c.id)
			if err != nil || len(list) == 0 {
				t.Fatal("no versions", err)
			}
			t.Logf("%d versions, newest %+v", len(list), list[0])
			p, r, fits, err := c.from.release(ctx, c.on, "", c.id, list[0].ID)
			if err != nil || !fits || p.Name != c.project || p.ID != c.id {
				t.Fatalf("release: %+v fits %v, %v", p, fits, err)
			}
			got, err := files.download(ctx, c.from.site(), "", r)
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
