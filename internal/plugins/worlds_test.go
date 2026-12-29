package plugins

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
)

// world is a file of the world 80. Of these, only 8001 can be used.
func (x *standIn) world(id int) obj {
	b := jar(fmt.Sprint(id))
	f := obj{"id": id, "modId": 80, "isAvailable": true, "displayName": fmt.Sprint("Castle ", id), "fileName": "Castle.ZIP", "releaseType": 1, "fileDate": day(""), "fileLength": len(b),
		"downloadUrl": fmt.Sprint(x.URL, "/curseforge/data/", id), "gameVersions": []string{"1.20.4", "1.21.4", "Client"}, "hashes": []obj{{"value": sum("sha1", b), "algo": 1}}}
	switch id {
	case 8002:
		f["downloadUrl"] = nil
	case 8003:
		f["fileName"] = "Castle.rar"
	case 8004:
		f["hashes"] = []obj{{"value": sum("sha1", []byte("another file")), "algo": 1}}
	}
	return f
}

func TestWorlds(t *testing.T) {
	f := setup(t)
	f.sites.set(f.sites.addPacks)
	f.Fails(t, "source_key_missing", "GET", "/worlds", nil)
	f.key(t)
	first := f.Must(t, "GET", "/worlds?q=castle&minecraft_version=1.21.4", nil)
	if n := len(first["items"].([]any)); n != 1 || first["next_cursor"] == nil {
		t.Fatal(first)
	}
	second := f.Must(t, "GET", "/worlds?q=castle&cursor="+first["next_cursor"].(string), nil)
	check(t, "second page", fmt.Sprint(second["items"].([]any)[0].(obj)["project_id"], " ", second["next_cursor"]), "80 <nil>")
	f.Fails(t, "invalid_request", "GET", "/worlds?cursor=%21", nil)
	f.Fails(t, "invalid_request", "GET", "/worlds?category=nonsense", nil)

	found := []string{}
	for _, v := range f.list(t, "/worlds/versions?project_id=80") {
		found = append(found, fmt.Sprintf("%v%v%v%v", v["version_id"], v["minecraft_versions"], v["problem"], v["manual_url"]))
	}
	check(t, "versions", strings.Join(found, " "), "8001[1.21.4 1.20.4]<nil><nil> 8002[1.21.4 1.20.4]<nil>https://www.curseforge.com/80/files/8002 8003[1.21.4 1.20.4]not_an_archive<nil> 8004[1.21.4 1.20.4]<nil><nil>")
	f.Fails(t, "not_found", "GET", "/worlds/versions?project_id=90", nil) // a modpack

	ctx := context.Background()
	name, size, err := f.FindWorld(ctx, "80", "8001")
	if err != nil || name != "Castle.zip" || size != int64(len(jar("8001"))) {
		t.Fatal(name, size, err)
	}
	path, err := f.FetchWorld(ctx, "80", "8001")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)
	if b, _ := os.ReadFile(path); string(b) != string(jar("8001")) {
		t.Error("another file arrived")
	}
	for version, want := range map[string]string{"8002": "only allows downloads on CurseForge", "8003": "neither a .zip nor", "x": "No such"} {
		if _, _, err := f.FindWorld(ctx, "80", version); err == nil || version != "x" && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", version, err)
		}
	}
	if _, err := f.FetchWorld(ctx, "80", "8004"); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Error("a damaged file was accepted:", err)
	}
}
