package categories

import (
	"regexp"
	"testing"
)

func TestLists(t *testing.T) {
	id := regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,59}$`) // as in the contract
	for name, k := range kinds {
		seen := map[string]bool{}
		if len(k.all) < 2 {
			t.Error(name, "has too few")
		}
		for _, c := range k.all {
			if !id.MatchString(c.ID) || seen[c.ID] {
				t.Errorf("%s: the id %q is wrong or not the only one", name, c.ID)
			}
			seen[c.ID] = true
			if len(c.Sources()) == 0 {
				t.Errorf("%s: no site has %s", name, c.Name)
			}
		}
	}
	c, ok := Find("addon", "vanilla")
	if at := c.CurseForgeURL("addon"); !ok || at != "https://www.curseforge.com/minecraft-bedrock/search?categories=vanilla&class=addons" {
		t.Error(ok, at)
	}
	if c, _ := Find("server", "anarchy"); c.CurseForgeURL("server") != "" {
		t.Error("CurseForge has no servers")
	}
}
