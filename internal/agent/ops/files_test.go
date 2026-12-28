package ops

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"craftmatrix/internal/agent/ops/volume"
)

func filesFixture(t *testing.T) (*Ops, Record) {
	t.Helper()
	s, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := Record{ID: "i", Spec: Spec{Kind: "server", Software: "paper", VolumeName: "cm-v", ForwardingSecret: ptr(testSecret)}}
	if err := s.setPlugins("cm-v", PluginState{Files: []PluginFile{{FileName: "a.jar", Enabled: true}, {FileName: "b.jar"}}}); err != nil {
		t.Fatal(err)
	}
	return &Ops{store: s}, r
}

func TestFileRules(t *testing.T) {
	o, r := filesFixture(t)
	allowed, err := o.rules(r)
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{
		"bukkit.yml": accessFull, "world/level.dat": accessFull, "plugins/c.jar": accessFull, "plugins/.hidden/a": accessFull, "plugins/b.jar": accessFull,
		"plugins/a.jar": accessRead, "plugins/b.jar.disabled": accessRead, "server.properties": accessRead, "ops.json": accessRead, ".fabric/x": accessRead,
		"config/paper-global.yml": accessEdit, "forwarding.secret": accessNone, ".rcon-cli.env": accessNone, ".craftmatrix-restore/old/a.yml": accessNone,
	} {
		if got := allowed.of(p).access; got != want {
			t.Errorf("%s: %s, want %s", p, got, want)
		}
	}
	there := map[string]bool{"plugins/a.jar": true}
	for p, want := range map[string]bool{"world": true, "plugins/c": true, "plugins": false, "plugins/a.jar": false, "config/paper-global.yml": false, "config": true, "../x": false, "": false} {
		if err := allowed.movable(p, there); (err == nil) != want {
			t.Errorf("moving %q: %v", p, err)
		}
	}
	there["config/paper-global.yml"] = true
	if allowed.movable("config", there) == nil {
		t.Error("the forwarding settings could be deleted with their folder")
	}
	r.Spec.ForwardingSecret = nil
	if allowed, _ = o.rules(r); allowed.of("config/paper-global.yml").access != accessFull {
		t.Error("a server without a proxy has no forwarding settings to protect")
	}
}

func TestTextsFollowFiles(t *testing.T) {
	o, _ := filesFixture(t)
	if err := o.store.setTexts("i", map[string]texts{"a/x.yml": {Waiting: ptr("1")}, "ab.yml": {Previous: ptr("2")}, "c.yml": {Failed: ptr("3")}}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []volume.Change{{Action: "move", Path: "a", To: "b/c"}, {Action: "move", Path: "ab.yml", To: "d.yml"}, {Action: "delete", Path: "c.yml"}} {
		if err := o.follow("i", c); err != nil {
			t.Fatal(err)
		}
	}
	kept, err := o.store.texts("i")
	if err != nil || len(kept) != 2 || kept["b/c/x.yml"].Waiting == nil || kept["d.yml"].Previous == nil {
		t.Error(kept, err)
	}
}

func TestDownloadsHideSecrets(t *testing.T) {
	o, r := filesFixture(t)
	allowed, err := o.rules(r)
	if err != nil {
		t.Fatal(err)
	}
	var in, out bytes.Buffer
	tw := tar.NewWriter(&in)
	add := func(name string, kind byte, text string) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: kind, Size: int64(len(text)), Mode: 0o644, Linkname: map[bool]string{true: "/etc/passwd"}[kind == tar.TypeSymlink]}); err != nil {
			t.Fatal(err)
		}
		io.WriteString(tw, text)
	}
	add("data/", tar.TypeDir, "")
	add("data/server.properties", tar.TypeReg, "motd=x\nrcon.password=hunter2\nrcon.port=1\n")
	add("data/forwarding.secret", tar.TypeReg, testSecret)
	add("data/"+volume.Incoming+"1", tar.TypeReg, "half")
	add("data/link", tar.TypeSymlink, "")
	add("data/config/", tar.TypeDir, "")
	add("data/config/paper-global.yml", tar.TypeReg, "secret: "+testSecret)
	add("data/world/big.mca", tar.TypeReg, strings.Repeat("x", volume.MaxText+1))
	tw.Close()
	if err := writeZip(&out, tar.NewReader(&in), r, allowed, ""); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range z.File {
		b, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		text, _ := io.ReadAll(b)
		got[f.Name] = string(text)
	}
	if len(got) != 4 || got["server.properties"] != "motd=x\nrcon.password="+secretMarker+"\nrcon.port=1\n" || got["config/paper-global.yml"] != "secret: "+secretMarker || len(got["world/big.mca"]) != volume.MaxText+1 {
		delete(got, "world/big.mca")
		t.Errorf("%q", got)
	}
}

func TestFilesWaitForOperations(t *testing.T) {
	o, r := filesFixture(t)
	try := func(want bool, when string) {
		t.Helper()
		unlock, err := o.lockFiles(t.Context(), r)
		if (err == nil) != want {
			t.Errorf("%s: %v", when, err)
		}
		if err == nil {
			unlock()
		}
	}
	try(true, "idle")
	unlock, _ := o.lock(t.Context(), r.Spec.VolumeName, 0)
	try(false, "during a backup or restore")
	unlock()
	o.recovering.Store(r.ID, true)
	try(false, "before the agent has checked the instance")
	o.recovering.Delete(r.ID)
	if err := os.MkdirAll(filepath.Join(o.store.dir, "instances"), 0o700); err != nil {
		t.Fatal(err)
	}
	r.Trial = &Trial{Restore: &Restore{}}
	if err := o.store.put(r); err != nil {
		t.Fatal(err)
	}
	try(false, "before a restore is undone")
	r.Trial = &Trial{World: true}
	if err := o.store.put(r); err != nil {
		t.Fatal(err)
	}
	try(false, "before a new world is undone")
	r.Trial = nil
	if err := o.store.put(r); err != nil {
		t.Fatal(err)
	}
	try(true, "after it")
}

// An extension of Geyser is in another folder, but managed in the same way.
func TestExtensions(t *testing.T) {
	o, r := filesFixture(t)
	r.Spec = Spec{Kind: "proxy", Software: "velocity", VolumeName: "cm-v"}
	list := []PluginFile{{FileName: "a.jar", Enabled: true}, {FileName: "a.jar", Enabled: true, Folder: geyserExtensions}, {FileName: "b.jar", Folder: geyserExtensions}}
	if err := checkPluginList(r.Spec, list); err != nil {
		t.Error(err)
	}
	if checkPluginList(r.Spec, []PluginFile{{FileName: "a.jar", Folder: "../x"}}) == nil || checkPluginList(Spec{Kind: "server", Software: "paper"}, list) == nil {
		t.Error("a folder was accepted that is not for this")
	}
	if err := o.store.setPlugins("cm-v", PluginState{Files: list}); err != nil {
		t.Fatal(err)
	}
	allowed, err := o.rules(r)
	if err != nil {
		t.Fatal(err)
	}
	const dir = "plugins/Geyser-Velocity/extensions/"
	for p, want := range map[string]string{"plugins/a.jar": accessRead, dir + "a.jar": accessRead, dir + "b.jar.disabled": accessRead, dir + "c.jar": accessFull} {
		if got := allowed.of(p).access; got != want {
			t.Errorf("%s: %s, want %s", p, got, want)
		}
	}
	if editable(dir+"mcxboxbroadcast/cache.json") || !editable(dir+"mcxboxbroadcast/config.yml") {
		t.Error("the list of settings files is wrong")
	}
}
