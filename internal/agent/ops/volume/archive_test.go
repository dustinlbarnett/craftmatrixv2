package volume

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// tree describes all files of a folder.
func tree(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		text := ""
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			text, _ = os.Readlink(p)
		case d.Type().IsRegular():
			b, _ := os.ReadFile(p)
			text = string(b)
		}
		out = append(out, info.Mode().String()+" "+strings.TrimPrefix(p, dir)+" "+text)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, "\n")
}

func TestBackup(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	file := filepath.Join(outside, "backup")
	do := func(op string) error { _, err := Perform(dir, "", Request{Op: op, File: file}); return err }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	same := func(want string) {
		t.Helper()
		if got := tree(t, dir); got != want {
			t.Fatalf("got\n%s\nwant\n%s", got, want)
		}
	}
	long := strings.Repeat("very-long-name-", 15)
	must(os.MkdirAll(dir+"/world/region", 0o750))
	must(os.Mkdir(dir+"/closed", 0o700))
	must(os.Mkdir(dir+"/closed/empty", 0o500))
	if os.Getuid() == 0 { // like the tool, which can also write to a read-only folder
		must(os.Chmod(dir+"/closed", 0o500))
	}
	must(os.WriteFile(dir+"/world/region/r.0.0.mca", []byte(strings.Repeat("chunk", 100000)), 0o640))
	must(os.WriteFile(dir+"/world/"+long, []byte("x"), 0o600))
	must(os.WriteFile(dir+"/Ünïcode \n name", []byte("y"), 0o755))
	must(os.WriteFile(dir+"/not-\xff-text", []byte("z"), 0o644))
	must(os.Symlink("/etc/passwd", dir+"/link"))
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	must(os.Chtimes(dir+"/world/"+long, old, old))
	first := tree(t, dir)

	must(os.WriteFile(file, nil, 0o600))
	out, err := Perform(dir, "", Request{Op: "archive", File: file})
	must(err)
	if out.Bytes != 500003 {
		t.Errorf("size %d", out.Bytes)
	}

	must(os.Remove(dir + "/link"))
	must(os.RemoveAll(dir + "/closed"))
	must(os.WriteFile(dir+"/world/region/r.0.0.mca", []byte("changed"), 0o640))
	must(os.WriteFile(dir+"/new.txt", []byte("new"), 0o640))
	second := tree(t, dir)

	// Undone at every point.
	must(do("unpack"))
	if !strings.HasPrefix(second[strings.Index(second, "new.txt"):], "new.txt new") {
		t.Fatal(second)
	}
	must(do("unswap"))
	same(second)
	must(do("unpack"))
	must(do("swap"))
	must(os.WriteFile(dir+"/written-by-the-server", nil, 0o640))
	must(do("unswap"))
	same(second)
	must(do("unswap")) // nothing left to do
	same(second)

	// Interrupted while the old files move away, and while they move back.
	must(do("unpack"))
	must(os.Mkdir(dir+"/"+oldDir, 0o700))
	must(os.Rename(dir+"/world", dir+"/"+oldDir+"/world"))
	must(do("unswap"))
	same(second)

	must(do("unpack"))
	must(do("swap"))
	must(do("clean"))
	same(first)
	if info, err := os.Stat(dir + "/world/" + long); err != nil || !info.ModTime().Equal(old) {
		t.Error("time:", info.ModTime(), err)
	}

	// A damaged file changes nothing.
	b, _ := os.ReadFile(file)
	for _, damaged := range [][]byte{b[:len(b)-5], append([]byte(nil), append(b[:len(b)-6], 0, 0, 0, 0, 0, 0)...), {}} {
		must(os.WriteFile(file, damaged, 0o600))
		if do("unpack") == nil {
			t.Error("a damaged backup was accepted")
		}
		must(do("unswap"))
		same(first)
	}
}

func TestBackupSkipsWhatIsNotAFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(t.TempDir(), "backup")
	if err := syscall.Mkfifo(dir+"/pipe", 0o600); err != nil {
		t.Skip(err)
	}
	os.Mkdir(dir+"/"+restoreDir, 0o700)
	os.WriteFile(file, nil, 0o600)
	if _, err := Perform(dir, "", Request{Op: "archive", File: file}); err != nil {
		t.Fatal(err)
	}
	if _, err := Perform(dir, "", Request{Op: "unpack", File: file}); err != nil {
		t.Fatal(err)
	}
	if got := tree(t, dir+"/"+newDir); got != "" {
		t.Error(got)
	}
}

// An upload can be on its way while the server is backed up or restored.
func TestUploadDuringRestore(t *testing.T) {
	dir, file := t.TempDir(), filepath.Join(t.TempDir(), "backup")
	do := func(in Request) Response {
		t.Helper()
		in.File = file
		out, err := Perform(dir, "", in)
		if err != nil {
			t.Fatal(in.Op, err)
		}
		return out
	}
	upload := Incoming + "1"
	for p, text := range map[string]string{dir + "/a.txt": "a", dir + "/" + upload: "half", file: ""} {
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if out := do(Request{Op: "archive"}); out.Bytes != 1 {
		t.Errorf("the backup has %d bytes, and not only a.txt", out.Bytes)
	}
	for _, last := range []string{"unswap", "clean"} {
		do(Request{Op: "unpack"})
		do(Request{Op: "swap"})
		if out := do(Request{Op: "list"}); len(out.Files) != 1 || out.Files[0].Path != "a.txt" {
			t.Error("the file manager shows", out.Files)
		}
		do(Request{Op: last})
		if b, err := os.ReadFile(dir + "/" + upload); err != nil || string(b) != "half" {
			t.Errorf("the upload after %s: %q %v", last, b, err)
		}
	}
}

// The world of a Bedrock server is one folder deeper, next to other worlds.
func TestSwapDeeper(t *testing.T) {
	dir := t.TempDir()
	do := func(op string, paths ...string) error {
		_, err := Perform(dir, "", Request{Op: op, Paths: paths})
		return err
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	put := func(name, text string) {
		t.Helper()
		must(os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755))
		must(os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644))
	}
	const fresh = newDir + "/world/level.dat"
	put("worlds/world/level.dat", "old")
	put("worlds/other/level.dat", "keep")
	put("world/file", "keep")
	before := tree(t, dir)
	same := func(what string) {
		t.Helper()
		if got := tree(t, dir); got != before {
			t.Errorf("%s: got\n%s\nwant\n%s", what, got, before)
		}
	}

	put(fresh, "new")
	must(do("swap", "worlds/world"))
	if b, _ := os.ReadFile(dir + "/worlds/world/level.dat"); string(b) != "new" {
		t.Errorf("the world is %q", b)
	}
	put("worlds/world/db/1", "written meanwhile")
	must(do("unswap"))
	same("undone")

	// Interrupted after the old world was moved aside.
	put(fresh, "new")
	put(swapPlace, "worlds")
	must(os.Mkdir(dir+"/"+oldDir, 0o700))
	must(os.Rename(dir+"/worlds/world", dir+"/"+oldDir+"/world"))
	must(do("unswap"))
	same("interrupted")

	if put(fresh, "new"); do("swap", "worlds/world", "world") == nil {
		t.Error("folders in two places were replaced")
	}
	must(do("unswap"))
	same("refused")

	put(fresh, "new")
	must(do("swap", "worlds/world"))
	must(do("clean"))
	for name, want := range map[string]string{"worlds/world/level.dat": "new", "worlds/other/level.dat": "keep", "world/file": "keep"} {
		if b, _ := os.ReadFile(filepath.Join(dir, name)); string(b) != want {
			t.Errorf("%s has %q", name, b)
		}
	}

	// A server that never ran has no folder for worlds yet.
	if os.Geteuid() != 0 {
		return // the tool gives the folder that it makes to another user, so this needs root
	}
	must(os.RemoveAll(dir + "/worlds"))
	put(fresh, "new")
	must(do("swap", "worlds/world"))
	must(do("unswap"))
	if _, err := os.Stat(dir + "/worlds/world"); err == nil {
		t.Error("the new world is still there")
	}
}

// A new world replaces only its own folders.
func TestSwapFolders(t *testing.T) {
	dir := t.TempDir()
	do := func(op string) error {
		_, err := Perform(dir, "", Request{Op: op, Paths: map[string][]string{"swap": {"world", "world_nether"}}[op]})
		return err
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	put := func(name, text string) {
		t.Helper()
		must(os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755))
		must(os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644))
	}
	put("world/level.dat", "old")
	put("world_nether/level.dat", "old")
	put("world_other/level.dat", "keep")
	put("plugins/a.jar", "keep")
	before := tree(t, dir)

	put(newDir+"/world/level.dat", "new")
	must(do("swap"))
	put("plugins/b.jar", "written meanwhile")
	put("world/region", "written meanwhile")
	must(do("unswap"))
	must(os.Remove(dir + "/plugins/b.jar"))
	if got := tree(t, dir); got != before {
		t.Errorf("got\n%s\nwant\n%s", got, before)
	}

	// Interrupted after only one of the folders was moved aside.
	put(newDir+"/world/level.dat", "new")
	must(os.Mkdir(dir+"/"+oldDir, 0o700))
	must(os.Rename(dir+"/world", dir+"/"+oldDir+"/world"))
	must(do("unswap"))
	if got := tree(t, dir); got != before {
		t.Errorf("got\n%s\nwant\n%s", got, before)
	}

	put(newDir+"/plugins/bad.jar", "not a world")
	if do("swap") == nil {
		t.Error("files outside the world were replaced")
	}
	must(do("unswap"))

	put(newDir+"/world/level.dat", "new")
	must(do("swap"))
	must(do("clean"))
	if _, err := os.Stat(dir + "/world_nether"); err == nil {
		t.Error("the Nether of the old world is still there")
	}
	for name, want := range map[string]string{"world/level.dat": "new", "world_other/level.dat": "keep", "plugins/a.jar": "keep"} {
		if b, _ := os.ReadFile(filepath.Join(dir, name)); string(b) != want {
			t.Errorf("%s has %q", name, b)
		}
	}
}
