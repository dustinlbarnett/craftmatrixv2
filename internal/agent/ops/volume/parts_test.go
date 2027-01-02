package volume

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestParts(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the tool gives files to another user, so this needs root")
	}
	dir, file := t.TempDir(), filepath.Join(t.TempDir(), "backup")
	do := func(in Request) (Response, error) { in.File = file; return Perform(dir, "", in) }
	must := func(_ Response, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	write := func(files map[string]string) {
		t.Helper()
		for p, text := range files {
			p = filepath.Join(dir, p)
			if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o640)); err != nil {
				t.Fatal(err)
			}
		}
	}
	// The files of the server, without folders.
	files := func() map[string]string {
		out := map[string]string{}
		for _, line := range strings.Split(tree(t, dir), "\n") {
			if f := strings.SplitN(line, " ", 3); strings.HasPrefix(line, "-rw") {
				out[f[1][1:]] = f[2]
			}
		}
		return out
	}
	write(map[string]string{
		"world/level.dat": "1", "world/playerdata/a.dat": "a1", "world/playerdata/b.dat": "b1",
		"plugins/Ours.jar": "1", "plugins/Was.jar": "1", "plugins/Shop/config.yml": "c1", "plugins/Shop/lost.yml": "l1", "deep/er/only": "1",
		"usercache.json": `[{"name":"Alex","uuid":"AA-1","expiresOn":"x"}]`, "ops.json": `[{"uuid":"aa-1","name":"Older"},{"uuid":"bb-2","name":"Sam"}]`, "whitelist.json": "damaged", "server.properties": "#level-name=no\nlevel-name = worlds/one \nmotd=x\n",
	})
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := do(Request{Op: "archive"})
	must(out, err)

	// The list is the same whether it is made with the backup or from it.
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	x, err := ReadIndex(f)
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range []*Index{out.Index, x} {
		var names []string
		for _, e := range i.Files {
			names = append(names, e.Type+" "+e.Path)
			if e.Path == "world/playerdata/a.dat" && (e.Size != 2 || e.Modified.IsZero()) {
				t.Error(e)
			}
		}
		for _, want := range []string{"folder world/playerdata", "file world/playerdata/a.dat", "file ops.json"} {
			if !slices.Contains(names, want) {
				t.Errorf("no %s in %v", want, names)
			}
		}
		if want := []PlayerName{{"aa-1", "Alex"}, {"bb-2", "Sam"}}; !reflect.DeepEqual(i.Names, want) {
			t.Error("names", i.Names)
		}
		if i.Level != "worlds/one" {
			t.Error("the world is", i.Level)
		}
	}

	for _, p := range []string{"plugins/Shop/lost.yml", "plugins/Was.jar", "deep"} {
		if err := os.RemoveAll(filepath.Join(dir, p)); err != nil {
			t.Fatal(err)
		}
	}
	write(map[string]string{"world/level.dat": "2", "world/playerdata/a.dat": "a2", "world/playerdata/b.dat": "b2",
		"plugins/Ours.jar": "2", "plugins/Shop/config.yml": "c2", "plugins/Shop/later.yml": "2", "plugins/Own.jar": "2"})
	before, all := files(), tree(t, dir)
	same := func(after string) {
		t.Helper()
		if got := files(); !reflect.DeepEqual(got, before) {
			t.Fatalf("after %s: %v\nwant %v", after, got, before)
		}
	}
	takes := []Take{{"world/playerdata/a.dat", "world/players/data/a.dat"}, {"world/playerdata/b.dat", "world/playerdata/b.dat"}, {"plugins", "plugins"}, {"deep/er/only", "deep/er/only"}}
	swap := Request{Op: "swap_parts", Skip: []string{"plugins/Ours.jar", "plugins/Was.jar", "plugins/squaremap/", "server.properties"}}
	for _, x := range takes {
		swap.Paths = append(swap.Paths, x.To)
	}

	must(do(Request{Op: "unpack", Take: takes}))
	must(do(Request{Op: "unswap_parts"}))
	same("unpacking")
	if got := tree(t, dir); got != all {
		t.Error("unpacking left something:", got)
	}
	must(do(Request{Op: "unpack", Take: takes}))
	must(do(swap))
	must(do(Request{Op: "unswap_parts"}))
	same("undoing")
	must(do(Request{Op: "unswap_parts"}))
	same("undoing twice")

	// It was interrupted after each of the moves.
	for n := range 6 {
		must(do(Request{Op: "unpack", Take: takes}))
		must(do(swap))
		b, _ := os.ReadFile(filepath.Join(dir, partsFile))
		for _, undo := range strings.Split(strings.Trim(string(b), "[{}]"), "},{")[n:] {
			p := strings.Split(undo, `"`)[3]
			old, new := filepath.Join(dir, oldDir, p), filepath.Join(dir, newDir, p)
			if strings.Contains(undo, `"has":true`) {
				os.MkdirAll(filepath.Dir(new), 0o700)
				if err := os.Rename(filepath.Join(dir, p), new); err != nil {
					t.Fatal(err)
				}
			}
			if strings.Contains(undo, `"had":true`) && n%2 == 0 {
				if err := os.Rename(old, filepath.Join(dir, p)); err != nil {
					t.Fatal(err)
				}
			}
		}
		must(do(Request{Op: "unswap_parts"}))
		same("an interruption")
	}

	must(do(Request{Op: "unpack", Take: takes}))
	must(do(swap))
	must(do(Request{Op: "clean"}))
	want := before
	for p, text := range map[string]string{"world/players/data/a.dat": "a1", "world/playerdata/b.dat": "b1", "plugins/Shop/config.yml": "c1", "plugins/Shop/lost.yml": "l1", "deep/er/only": "1"} {
		want[p] = text
	}
	delete(want, "plugins/Shop/later.yml")
	delete(want, "plugins/Own.jar")
	same("the restore")

	// What cannot work changes nothing.
	if _, err := do(Request{Op: "unpack", Take: []Take{{"world", "world"}, {"none", "none"}}}); !strings.Contains(err.Error(), "no none in") {
		t.Error(err)
	}
	must(do(Request{Op: "unswap_parts"}))
	same("a missing file")
	os.Remove(filepath.Join(dir, "deep/er/only"))
	os.Remove(filepath.Join(dir, "deep/er"))
	if err := os.Symlink("../world", filepath.Join(dir, "deep/er")); err != nil {
		t.Fatal(err)
	}
	must(do(Request{Op: "unpack", Take: []Take{{"deep/er/only", "deep/er/only"}}}))
	if _, err := do(Request{Op: "swap_parts", Paths: []string{"deep/er/only"}}); err == nil {
		t.Error("it followed a link")
	}
	must(do(Request{Op: "unswap_parts"}))
	if _, err := os.Stat(filepath.Join(dir, "world/only")); err == nil {
		t.Error("the file went through the link")
	}
}
