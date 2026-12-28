package ops

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/ops/addon"
	"craftmatrix/internal/agent/ops/engine"
)

func bedrockSpec() Spec {
	s := Spec{Name: "Island", Kind: "server", Software: "bedrock", MinecraftVersion: new("1.26.71.1"), Image: "itzg/minecraft-bedrock-server:latest", VolumeName: "v", MemoryMB: 2048}
	s.Network.Bind, s.Network.HostPort = "public", new(19140)
	return s
}

func TestBedrockSpec(t *testing.T) {
	s := bedrockSpec()
	s.Settings = Settings{MOTD: new("Our; island"), PlayerAddress: new("2001:db8::1"), WhitelistEnabled: new(true), Properties: map[string]string{"allow-cheats": "true", "texturepack-required": "false"}}
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	env := s.env()
	for _, want := range []string{"EULA=TRUE", "VERSION=1.26.71.1", "SERVER_PORT=19132", "SERVER_UDP_PORTS=19140:19132", "SERVER_PUBLIC_IP=[2001:db8::1]", "SERVER_NAME=Our, island",
		"ALLOW_LIST=true", "ALLOW_CHEATS=true", "TEXTUREPACK_REQUIRED=false", "LEVEL_NAME=world"} {
		if !slices.Contains(env, want) {
			t.Errorf("%s is not in %q", want, env)
		}
	}
	for name, change := range map[string]func(*Spec){
		"short version": func(s *Spec) { s.MinecraftVersion = new("1.26") },
		"no version":    func(s *Spec) { s.MinecraftVersion = nil },
		"proxy":         func(s *Spec) { s.ForwardingSecret = new("0123456789abcdef") },
		"not published": func(s *Spec) { s.Network.Bind = "none" },
		"pvp":           func(s *Spec) { s.Settings.PVP = new(true) },
		"spectator":     func(s *Spec) { s.Settings.Gamemode = new("spectator") },
		"distance":      func(s *Spec) { s.Settings.ViewDistance = new(3) },
		"name":          func(s *Spec) { s.Settings.PlayerAddress = new("play.example.com") },
		"port":          func(s *Spec) { s.Settings.Properties = map[string]string{"server-port": "1"} },
		"unknown":       func(s *Spec) { s.Settings.Properties = map[string]string{"spawn-protection": "1"} },
		"java address":  func(s *Spec) { s.Software, s.Settings.PlayerAddress = "paper", new("192.0.2.1") },
	} {
		s := bedrockSpec()
		if change(&s); s.validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestPingBedrock(t *testing.T) {
	answerText, status := `{"name":"x","protocol":2177,"version":"1.26.71","level":"world","players":2,"maxPlayers":10,"gameType":0}`, 200
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/join" {
			w.WriteHeader(404)
			return
		}
		w.WriteHeader(status)
		w.Write([]byte(answerText))
	}))
	defer s.Close()
	address := strings.TrimPrefix(s.URL, "http://")
	got, err := pingBedrock(context.Background(), address, time.Second)
	if want := (answer{"1.26.71", core.Players{Online: 2, Max: 10}}); err != nil || got != want {
		t.Errorf("got %+v, %v", got, err)
	}
	if status = 503; true {
		if _, err := pingBedrock(context.Background(), address, time.Second); err == nil {
			t.Error("accepted an error")
		}
	}
}

func TestSaved(t *testing.T) {
	got := saved([]string{"[2026-12-28 10:00:00:000 INFO] A previous save has not been completed.",
		"[2026-12-28 10:00:01:000 INFO] Data saved. Files are now ready to be copied.",
		"[2026-12-28 10:00:01:000 INFO] world/db/000005.ldb:1234, world/db/MANIFEST-000003:50, world/level.dat:2700, world/levelname.txt:5"})
	want := map[string]int64{"worlds/world/db/000005.ldb": 1234, "worlds/world/db/MANIFEST-000003": 50, "worlds/world/level.dat": 2700, "worlds/world/levelname.txt": 5}
	if !maps.Equal(got, want) {
		t.Errorf("got %v", got)
	}
	for _, lines := range [][]string{nil, {"world/db/1.ldb:3"}, {"Data saved. Files are now ready to be copied."}, {"Files are now ready to be copied", "world/db/1.ldb:x"}} {
		if got := saved(lines); got != nil {
			t.Errorf("%q: got %v", lines, got)
		}
	}
}

func TestBedrockPlayerLists(t *testing.T) {
	l, err := readBedrockLists(map[string]string{allowlistFile: `[{"ignoresPlayerLimit":true,"name":"Big Alex","xuid":"100","new":1}]`, permissionsFile: `[{"permission":"member","xuid":"100"},{"permission":"operator","xuid":"300"}]`})
	if err != nil {
		t.Fatal(err)
	}
	seen := func() map[string]string {
		return joined([]engine.Line{{Text: "[INFO] Player connected: Steve, xuid: 200, pfid: abc"}})
	}
	for _, x := range []struct {
		action, name string
		ok           bool
	}{
		{"whitelist_add", "Kai", true},
		{"whitelist_add", "kai", true}, // already there
		{"whitelist_remove", "Nobody", false},
		{"operator_add", "big alex", true},
		{"operator_add", "steve", true},
		{"operator_add", "Kai", false}, // never joined
		{"operator_remove", "300", true},
		{"operator_remove", "300", false},
		{"ban", "Kai", false},
	} {
		if err := l.change(playerChange{Action: x.action, Name: x.name}, seen); (err == nil) != x.ok {
			t.Errorf("%s %s: %v", x.action, x.name, err)
		}
	}
	edits, err := l.edits(true, true)
	if err != nil || len(edits) != 3 {
		t.Fatalf("got %v, %v", edits, err)
	}
	var allow, perms []map[string]any
	json.Unmarshal([]byte(*edits[0].Text), &allow)
	json.Unmarshal([]byte(*edits[1].Text), &perms)
	if len(allow) != 2 || allow[0]["new"] != 1.0 || allow[1]["name"] != "Kai" {
		t.Errorf("allowlist: %v", allow)
	}
	if len(perms) != 2 || perms[0]["xuid"] != "100" || perms[0]["permission"] != "operator" || perms[1]["xuid"] != "200" {
		t.Errorf("permissions: %v", perms)
	}
}

func TestWorldAddons(t *testing.T) {
	id := func(n string) string { return strings.Repeat(n, 8) + "-0000-0000-0000-000000000000" }
	text := func(n, kind, version, more string) string {
		return `{"header":{"uuid":"` + id(n) + `","name":"Pack ` + n + `","version":` + version + `},"modules":[{"type":"` + kind + `"}]` + more + `}`
	}
	files := map[string]string{
		"behavior_packs/old/manifest.json":  text("a", "data", "[1,0,0]", `,"dependencies":[{"uuid":"`+id("b")+`"},{"uuid":"`+id("d")+`"}]`),
		"resource_packs/old/manifest.json":  text("b", "resources", "[1,0,0]", ""),
		"behavior_packs/hand/manifest.json": text("c", "script", "[1,0,0]", ""),
		"resource_packs/hand/manifest.json": text("c", "data", "[1,0,0]", ""), // in the wrong folder
		"world_behavior_packs.json":         `[{"pack_id":"` + id("e") + `","version":[1,0,0]},{"pack_id":"` + id("a") + `","version":[1,0,0]}]`,
		"world_resource_packs.json":         `[{"pack_id":"` + id("b") + `","version":[1,0,0]}]`,
		addonsFile:                          `{"addons":[{"id":"` + id("a") + `","file_name":"trees.mcaddon","packs":["` + id("a") + `","` + id("b") + `"]}]}`,
	}
	w, err := parseWorld(files, false)
	if err != nil {
		t.Fatal(err)
	}
	items := w.items()
	if len(items) != 2 || *items[0].FileName != "trees.mcaddon" || !items[0].Enabled || items[0].Missing != 1 || len(items[0].Packs) != 2 || items[1].FileName != nil || items[1].Enabled {
		t.Fatalf("got %+v", items)
	}

	// A new version of one of the two packs, while the add-on is off.
	for _, p := range []string{"a", "b"} {
		w.turn(w.pack(id(p)), false)
	}
	var up addon.Addon
	m, err := addon.ReadManifest([]byte(text("a", "data", "[2,0,0]", "")), "")
	if err != nil {
		t.Fatal(err)
	}
	up.Packs = []addon.Pack{{Manifest: m}}
	place, _ := w.add(&up, "trees2.mcpack", time.UnixMilli(1000))
	if at := place(up.Packs[0]); at != "worlds/world/behavior_packs/aaaaaaaa-3e8" {
		t.Errorf("the pack goes to %s", at)
	}
	items = w.items()
	if len(items) != 3 || items[0].Version != "2.0.0" || items[0].Enabled || !slices.Equal(w.record.Unused, []string{"behavior_packs/old"}) {
		t.Errorf("got %+v, unused %v", items, w.record.Unused)
	}
	w.turn(w.pack(id("a")), true)
	edits, err := w.edits(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var list []packEntry
	json.Unmarshal([]byte(*edits[0].Text), &list)
	if len(list) != 2 || list[0].ID != id("e") || strings.Join(strings.Fields(string(list[1].Version)), "") != "[2,0,0]" {
		t.Errorf("the list is %s", *edits[0].Text)
	}

	for p, ok := range map[string]bool{"behavior_packs/a": true, "resource_packs/a b": true, "db": false, "behavior_packs": false, "behavior_packs/": false, "behavior_packs/../db": false, "behavior_packs/a/b": false} {
		if ownPack(p) != ok {
			t.Errorf("ownPack(%q) is %v", p, !ok)
		}
	}
}
