package plugins

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"craftmatrix/internal/lifecycle"
)

// addon is a file of the add-on 70. Of these, only 7001 can be used.
func (x *standIn) addon(id int) obj {
	f := x.world(id)
	f["modId"], f["fileName"], f["gameVersions"] = 70, "Dragons.mcaddon", []string{"1.21.132", "26.70"}
	switch id {
	case 7002:
		f["downloadUrl"] = nil
	case 7003:
		f["fileName"] = "Dragons.rar"
	case 7004:
		f["hashes"] = []obj{{"value": sum("sha1", []byte("another file")), "algo": 1}}
	case 7005:
		f["fileLength"] = lifecycle.MaxAddon + 1
	}
	return f
}

func TestAddons(t *testing.T) {
	f := setup(t)
	f.sites.set(f.sites.addPacks)
	f.Fails(t, "source_key_missing", "GET", "/addons", nil)
	f.Fails(t, "source_key_missing", "GET", "/addons/versions?project_id=70", nil)
	f.key(t)
	for _, path := range []string{"/addons", "/addons?q=dragons&sort=updated"} {
		out := f.Must(t, "GET", path, nil)
		if items := out["items"].([]any); len(items) != 1 || items[0].(obj)["project_id"] != "70" || out["next_cursor"] != nil {
			t.Fatal(path, out)
		}
	}

	found := []string{}
	for _, v := range f.list(t, "/addons/versions?project_id=70") {
		found = append(found, fmt.Sprintf("%v%v%v%v", v["version_id"], v["minecraft_versions"], v["problem"], v["manual_url"]))
	}
	const games = "[26.70 1.21.132]"
	check(t, "versions", strings.Join(found, " "), "7001"+games+"<nil><nil> 7002"+games+"<nil>https://www.curseforge.com/70/files/7002 7003"+games+
		"not_an_addon<nil> 7004"+games+"<nil><nil> 7005"+games+"too_large<nil>")
	f.Fails(t, "not_found", "GET", "/addons/versions?project_id=80", nil) // a world

	ctx := context.Background()
	path, name, err := f.FetchAddon(ctx, "70", "7001")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)
	if b, _ := os.ReadFile(path); name != "Dragons.mcaddon" || string(b) != string(jar("7001")) {
		t.Error("another file arrived:", name)
	}
	for version, want := range map[string]string{"7002": "only allows downloads on CurseForge", "7003": "neither a .mcaddon", "7004": "checksum", "7005": "over 250 MB"} {
		if _, _, err := f.FetchAddon(ctx, "70", version); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", version, err)
		}
	}
	if _, _, err := f.FetchAddon(ctx, "80", "8001"); err == nil {
		t.Error("a world was taken for an add-on")
	}
}
