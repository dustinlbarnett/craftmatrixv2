package volume

import (
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

func TestUpdatePack(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the tool gives files to another user, so this needs root")
	}
	old := map[string]string{"config/same": "1", "config/new": "1", "config/edited": "1", "config/mine": "1", "config/gone": "1", "config/gone-edited": "1", "config/deleted": "1",
		"world/level.dat": "1", "world/datapacks/a.zip": "1"}
	next := map[string]string{"config/same": "1", "config/new": "2", "config/edited": "2", "config/mine": "1", "config/added": "2", "config/deleted": "1", "world/level.dat": "2", "world/datapacks/a.zip": "2"}
	// What is in the volume before the update.
	before := maps.Clone(old)
	maps.Copy(before, map[string]string{"config/edited": "me", "config/mine": "me", "config/gone-edited": "me", "world/level.dat": "played", "other": "x"})
	delete(before, "config/deleted")

	read := func(dir string) map[string]string {
		out := map[string]string{}
		filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				t.Fatal(err)
			}
			if name, _ := filepath.Rel(dir, p); !d.IsDir() && name != PackList {
				b, _ := os.ReadFile(p)
				out[name] = string(b)
			}
			return nil
		})
		return out
	}
	write := func(dir string, files map[string]string) {
		for name, text := range files {
			os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	// volume makes one in which the new version waits, and known is what the old one brought.
	known := func() map[string]string {
		dir, out := t.TempDir(), map[string]string{}
		write(dir, old)
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		for name := range old {
			out[name], _ = sum(root, name)
		}
		return out
	}()
	volume := func(listed bool) string {
		dir := t.TempDir()
		write(dir, before)
		write(filepath.Join(dir, newDir), next)
		if listed {
			b, _ := json.Marshal(known)
			write(dir, map[string]string{PackList: string(b)})
		}
		return dir
	}
	do := func(dir, op string) Response {
		t.Helper()
		out, err := Perform(dir, "", Request{Op: op, Dir: "kept/1", File: "world", Known: known})
		if err != nil {
			t.Fatal(op, err)
		}
		return out
	}
	after := map[string]string{"config/same": "1", "config/new": "2", "config/edited": "2", "config/mine": "me", "config/added": "2", "world/level.dat": "played", "world/datapacks/a.zip": "2", "other": "x",
		"kept/1/config/edited": "me", "kept/1/config/gone-edited": "me"}
	for _, listed := range []bool{true, false} {
		dir := volume(listed)
		out := do(dir, "update_pack")
		if out.Done != 6 || len(out.Files) != 2 {
			t.Error("changes:", out.Done, out.Files)
		}
		do(dir, "clean")
		if got := read(dir); !maps.Equal(got, after) {
			t.Errorf("after the update: %v", got)
		}
		// The next update starts from the new list.
		write(filepath.Join(dir, newDir), next)
		if out := do(dir, "update_pack"); out.Done != 0 {
			t.Error("the same version again:", out)
		}

		dir = volume(listed)
		do(dir, "update_pack")
		do(dir, "undo_pack")
		do(dir, "undo_pack") // it may run again after an interruption
		if got := read(dir); !maps.Equal(got, before) {
			t.Errorf("after undoing: %v", got)
		}
		if _, err := os.Stat(filepath.Join(dir, PackList)); (err == nil) != listed {
			t.Error("the list after undoing:", err)
		}
	}

	// Undone after only a part of the changes.
	dir := volume(true)
	b, _ := json.Marshal(journal{Moved: []string{"config/new", "config/gone"}, Added: []string{"config/added"}, Kept: "kept/1"})
	write(dir, map[string]string{packJournal: string(b), beforePack + "/config/gone": "1"})
	os.Remove(filepath.Join(dir, "config/gone"))
	do(dir, "undo_pack")
	if got := read(dir); !maps.Equal(got, before) {
		t.Errorf("after undoing a part: %v", got)
	}

	// Nobody knows what the old version brought, so everything that differs is kept.
	dir = volume(false)
	known = nil
	if out := do(dir, "update_pack"); len(out.Files) != 4 {
		t.Error("kept without a list:", out.Files)
	}

	// A link in the way stays, and nothing is written through it.
	outside := t.TempDir()
	write(outside, map[string]string{"new": "outside"})
	dir = volume(true)
	os.RemoveAll(filepath.Join(dir, "config"))
	if err := os.Symlink(outside, filepath.Join(dir, "config")); err != nil {
		t.Fatal(err)
	}
	do(dir, "update_pack")
	if got := read(outside); got["new"] != "outside" || len(got) != 1 {
		t.Error("written through a link:", got)
	}
}
