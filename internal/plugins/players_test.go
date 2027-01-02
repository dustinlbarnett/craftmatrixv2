package plugins

import (
	"context"
	"fmt"
	"os"
	"testing"
)

func TestPlayers(t *testing.T) {
	for _, c := range []struct {
		kind         string
		environments []string
		tags         []string
		want         string
	}{
		{anyMod, []string{"client_and_server"}, []string{"fabric", "neoforge", "forge"}, "required [Fabric Forge NeoForge]"},
		{anyMod, []string{"server_only", "client_and_server"}, []string{"fabric"}, "required [Fabric]"},
		{anyMod, []string{"server_only", "unknown"}, []string{"fabric"}, "nothing []"},
		{anyMod, []string{"client_or_server_prefers_both"}, []string{"fabric"}, "optional [Fabric]"},
		{anyMod, nil, []string{"forge"}, "unknown [Forge]"},
		{"modpack", []string{"dedicated_server_only"}, []string{"fabric"}, "nothing []"},
		{anyPlugin, []string{"server_only", "client_and_server"}, []string{"paper", "fabric"}, "nothing []"},
		{anyPlugin, []string{"client_and_server"}, []string{"paper", "fabric"}, "required [Fabric]"},
		{anyPlugin, nil, nil, "nothing []"},
		{dataPack, []string{"client_and_server"}, []string{"fabric"}, "nothing []"},
		{resourcePack, nil, []string{"modded"}, "optional []"},
		{shader, nil, []string{"iris", "optifine"}, "required [Iris OptiFine]"},
		{shader, nil, []string{"vanilla"}, "nothing []"},
	} {
		got := project{Players: playersOf(c.kind, c.environments, c.tags)}.players(c.kind)
		check(t, fmt.Sprint(c.kind, c.environments, c.tags), fmt.Sprint(got["needs"], " ", got["loaders"]), c.want)
	}
	// Nothing is known about mods on CurseForge, not even with a loader.
	if p := (project{}); p.matches(anyMod, needNothing) || !p.matches(anyMod, needRequired) || !p.matches(anyMod, "") || !p.matches(anyPlugin, needNothing) {
		t.Error("the usual needs do not count")
	}
}

func TestBrowseByPlayers(t *testing.T) {
	f := setup(t)
	f.key(t)
	r := f.Must(t, "GET", "/projects?kind=mod&players=nothing", nil)
	check(t, "without CurseForge", fmt.Sprint(r["unavailable"]), "[map[reason:no_players source:curseforge]]")
	r = f.Must(t, "GET", "/projects?kind=plugin&q=worldedit", nil)
	check(t, "plugins", fmt.Sprint(r["items"].([]any)[0].(obj)["players"]), "map[loaders:[] needs:nothing]")
	check(t, "a shader", fmt.Sprint(f.Must(t, "GET", "/projects?kind=shader", nil)["items"].([]any)[0].(obj)["players"]), "map[loaders:[] needs:required]")
	r = f.Must(t, "GET", "/modpacks?players=nothing", nil)
	check(t, "packs", fmt.Sprint(r["unavailable"]), "[map[reason:no_players source:curseforge]]")
	f.Fails(t, "invalid_request", "GET", "/projects?kind=mod&players=some", nil)
}

// TestLivePlayers checks that Modrinth still says what players need.
func TestLivePlayers(t *testing.T) {
	if os.Getenv("CRAFTMATRIX_LIVE_SITES") == "" {
		t.Skip("CRAFTMATRIX_LIVE_SITES is not set")
	}
	ctx, m := context.Background(), newModrinth("plugin-client-test/1.0")
	for _, wanted := range []string{needNothing, needRequired} {
		for _, kind := range []string{anyMod, "modpack"} {
			what, seen, out := query{Sort: byDownloads, Players: wanted}, map[string]int{}, 0
			for page := range 3 {
				found, more, err := m.search(ctx, target{anyMod, ""}, "", what, page*pageSize)
				if kind == "modpack" {
					found, more, err = m.searchPacks(ctx, "", "", what, page*pageSize)
				}
				if err != nil || len(found) != pageSize || !more {
					t.Fatal(kind, wanted, len(found), more, err)
				}
				for _, p := range found {
					if p.ID == "" {
						out++
						continue
					}
					seen[p.players(kind)["needs"].(string)]++
				}
			}
			t.Log(kind, wanted, seen, "left out:", out)
			if out > 20 || wanted == needNothing && seen[needRequired]+seen[needUnknown] > 0 || wanted == needRequired && seen[needRequired] < 30 {
				t.Error("wrong results")
			}
		}
	}
}
