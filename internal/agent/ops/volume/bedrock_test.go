package volume

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// level is a level.dat with every type of value that the format has.
func level(experiments ...byte) []byte {
	b := []byte{tagCompound, 0, 0}
	b = append(entry(b, 3, "Difficulty"), 2, 0, 0, 0)
	b = append(entry(b, 8, "LevelName"), 5, 0, 'w', 'o', 'r', 'l', 'd')
	b = append(entry(b, tagList, "version"), 3, 2, 0, 0, 0, 1, 0, 0, 0, 26, 0, 0, 0)
	b = append(entry(b, tagList, "none"), 0, 0, 0, 0, 0)
	b = append(entry(b, 12, "longs"), 1, 0, 0, 0, 1, 2, 3, 4, 5, 6, 7, 8)
	b = append(entry(b, tagCompound, "abilities"), append(entry(nil, 5, "speed"), 0, 0, 0, 0, 0)...)
	b = append(b, experiments...)
	b = append(append(entry(b, 4, "Time"), 1, 2, 3, 4, 5, 6, 7, 8), tagEnd)
	head := binary.LittleEndian.AppendUint32([]byte{10, 0, 0, 0}, uint32(len(b)))
	return append(head, b...)
}

func TestSetExperiments(t *testing.T) {
	flags := func(names ...string) []byte {
		b := entry(nil, tagCompound, "experiments")
		for _, n := range names {
			b = append(entry(b, tagByte, n), 1)
		}
		return append(b, tagEnd)
	}
	for name, x := range map[string]struct {
		in   []byte
		want []string
	}{
		"no compound": {level(), []string{"gametest"}},
		"empty":       {level(flags()...), []string{"gametest"}},
		"another":     {level(flags("jigsaw", "experiments_ever_used")...), []string{"gametest", "jigsaw"}},
		"off":         {level(append(append(entry(entry(nil, tagCompound, "experiments"), tagByte, "gametest"), 0), tagEnd)...), []string{"gametest"}},
	} {
		out, _, err := setExperiments(x.in, []string{"gametest"})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		again, names, err := setExperiments(out, []string{"gametest"})
		slices.Sort(names)
		if err != nil || !bytes.Equal(again, out) || !slices.Equal(names, x.want) {
			t.Errorf("%s: got %v, %v", name, names, err)
		}
		if !bytes.Contains(out, []byte("experiments_ever_used\x01")) || !bytes.Contains(out, append(entry(nil, 4, "Time"), 1, 2, 3, 4, 5, 6, 7, 8)) {
			t.Errorf("%s: something is missing", name)
		}
	}
	good := level(flags("jigsaw")...)
	for n := range good {
		if _, _, err := setExperiments(good[:n], []string{"gametest"}); err == nil {
			t.Errorf("accepted the first %d bytes", n)
		}
	}
	if _, _, err := setExperiments(append([]byte{0x1f, 0x8b}, good...), nil); err == nil {
		t.Error("accepted another format")
	}
}

func TestPacksAndOnly(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, b []byte) {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("worlds/world/level.dat", level())
	put("worlds/world/world_behavior_packs.json", []byte("[]"))
	put("worlds/world/behavior_packs/a/manifest.json", []byte("{}"))
	put("worlds/world/behavior_packs/readme.txt", []byte("x"))
	put("worlds/world/db/1.ldb", []byte("12345"))
	put("worlds/world/db/2.ldb", []byte("new"))
	if _, err := Perform(dir, "", Request{Op: "experiments", File: "worlds/world/level.dat", Names: []string{"gametest"}}); err != nil {
		t.Fatal(err)
	}
	res, err := Perform(dir, "", Request{Op: "packs", Dir: "worlds/world", Paths: []string{"world_behavior_packs.json", "none.json"}, Names: []string{"manifest.json", "texts/en_US.lang"},
		Folders: []string{"behavior_packs", "resource_packs"}, File: "level.dat"})
	if err != nil || len(res.Files) != 2 || !slices.Equal(res.Names, []string{"gametest"}) {
		t.Errorf("got %+v, %v", res, err)
	}

	file := filepath.Join(t.TempDir(), "backup")
	put2 := func() (int64, error) {
		os.WriteFile(file, nil, 0o600)
		out, err := Perform(dir, "", Request{Op: "archive", File: file, Only: &Only{Dir: "worlds/world/db", Sizes: map[string]int64{"worlds/world/db/1.ldb": 3}}})
		return out.Bytes, err
	}
	n, err := put2()
	info, _ := os.Stat(filepath.Join(dir, "worlds/world/level.dat"))
	if want := info.Size() + 2 + 2 + 1 + 3; err != nil || n != want {
		t.Errorf("the backup has %d bytes, and not %d: %v", n, want, err)
	}
	put("worlds/world/db/1.ldb", []byte("1"))
	if _, err := put2(); err == nil {
		t.Error("a file that is shorter than the server said was accepted")
	}
}
