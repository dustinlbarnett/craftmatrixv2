package unpack

import (
	"context"
	_ "embed"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"
)

// bedrockLevel comes from a world that Mojang's server 1.26.71.1 made.
//
//go:embed testdata/bedrock-level.dat
var bedrockLevel string

func island(prefix string, more files) files {
	out := files{prefix + "level.dat": bedrockLevel, prefix + "db/CURRENT": "MANIFEST-000001", prefix + "db/LOCK": "", prefix + "levelname.txt": "Island"}
	maps.Copy(out, more)
	return out
}

func TestBedrockWorld(t *testing.T) {
	const folder = "new/worlds/world"
	a := newAgent(t, nil)
	v := a.upload("world", "My island.mcworld", zipOf(t, island("", files{"behavior_packs/a/manifest.json": "{}"})))
	if v.State != "ready" || len(v.Inspection.Worlds) != 1 {
		t.Fatalf("%+v %+v", v, v.Error)
	}
	if w := v.Inspection.Worlds[0]; w.Path != "." || w.Edition != "bedrock" || w.Version == nil || *w.Version != "1.26.71" {
		t.Errorf("%+v", w)
	}
	got := a.unpackTo(Request{UploadID: testID, Software: "bedrock", Folder: folder})
	want := []string{"behavior_packs/a/manifest.json", "db/CURRENT", "level.dat", "levelname.txt"}
	for i := range want {
		want[i] = folder + "/" + want[i]
	}
	if names := slices.Sorted(maps.Keys(got)); !slices.Equal(names, want) || got[folder+"/level.dat"] != bedrockLevel {
		t.Errorf("got %v", names)
	}
	for name, r := range map[string]Request{"a Java server": {Software: "paper"}, "the world of a Java server": {Software: "paper", Folder: "new/world"}, "a whole Bedrock server": {Software: "bedrock"}} {
		r.UploadID = testID
		if err := a.WriteTar(context.Background(), r, io.Discard); err == nil {
			t.Errorf("%s took the Bedrock world", name)
		}
	}
}

func TestBedrockInspection(t *testing.T) {
	inspect := func(content string, in files) (view, *agent) {
		a := newAgent(t, nil)
		return a.upload(content, "a.zip", zipOf(t, in)), a
	}
	// The folder of a whole server, or a backup of one.
	v, a := inspect("world", island("bds/worlds/Our world/", files{"bds/server.properties": "level-name=Our world\n"}))
	if v.State != "ready" || len(v.Inspection.Worlds) != 1 || v.Inspection.Worlds[0].Path != "bds/worlds/Our world" {
		t.Fatalf("%+v %+v", v.Inspection, v.Error)
	}
	if got := a.unpackTo(Request{UploadID: testID, Software: "bedrock", Folder: "worlds/world"}); len(got) != 3 || got["worlds/world/db/CURRENT"] == "" {
		t.Errorf("got %v", got)
	}
	// Java worlds are found as before, and do not fit a Bedrock server.
	v, a = inspect("world", files{"w/level.dat": level("1.21.4")})
	if w := v.Inspection.Worlds[0]; w.Edition != "java" || *w.Version != "1.21.4" {
		t.Errorf("%+v", w)
	}
	if err := a.WriteTar(context.Background(), Request{UploadID: testID, Software: "bedrock", Folder: "worlds/world"}, io.Discard); err == nil {
		t.Error("a Bedrock server took a Java world")
	}
	// Some other Bedrock world does not get in the way of a Java server.
	v, _ = inspect("server", island("plugins/Convert/in/", files{"server.properties": "", "world/level.dat": level("1.21.4")}))
	if v.State != "ready" || len(v.Inspection.Worlds) != 1 || v.Inspection.Worlds[0].Edition != "java" {
		t.Errorf("%+v %+v", v.Inspection, v.Error)
	}
	// The version is missing or nonsense.
	v, _ = inspect("world", files{"level.dat": "\x08\x00\x00\x00\x04\x00\x00\x00\x0a\x00\x00\x00", "db/CURRENT": "x"})
	if v.State != "ready" || v.Inspection.Worlds[0].Edition != "bedrock" || v.Inspection.Worlds[0].Version != nil {
		t.Errorf("%+v %+v", v.Inspection, v.Error)
	}
	for what, x := range map[string]struct {
		content, reason string
		in              files
	}{
		"no db":             {"world", "incomplete", files{"level.dat": bedrockLevel, "db/000001.log": "x"}},
		"a whole server":    {"server", "A world", island("worlds/a/", files{"server.properties": ""})},
		"a file in a file":  {"world", "castle.mcworld", files{"Map/castle.mcworld": "x", "readme.txt": "x"}},
		"nothing in a file": {"world", "no folder contains", files{"readme.txt": "x"}},
	} {
		if v, _ := inspect(x.content, x.in); v.State != "rejected" || !strings.Contains(v.Error.Message, x.reason) {
			t.Errorf("%s: %+v %+v", what, v.State, v.Error)
		}
	}
}
