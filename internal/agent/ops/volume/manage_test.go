package volume

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestManage(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the tool gives files to another user, so this needs root")
	}
	dir, outside := t.TempDir(), t.TempDir()
	put := func(p, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(outside+"/keep.txt", "keep")
	put(dir+"/plugins/a/config.yml", "a")
	put(dir+"/readme.txt", "old")
	for link, to := range map[string]string{"/out": outside, "/plugins/up": "../.."} {
		if err := os.Symlink(to, dir+link); err != nil {
			t.Fatal(err)
		}
	}
	// do returns the code of a refusal, or what was listed.
	do := func(in Request) string {
		t.Helper()
		out, err := Perform(dir, "", in)
		if r := (*Refusal)(nil); errors.As(err, &r) {
			return r.Code
		} else if err != nil {
			t.Fatal(in, err)
		}
		var names []string
		for _, f := range out.Files {
			names = append(names, f.Path+":"+f.Kind+f.Problem)
		}
		return strings.Join(names, " ")
	}
	expect := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s: got %q, want %q", what, got, want)
		}
	}
	change := func(c ...Change) string { t.Helper(); return do(Request{Op: "change", Changes: c}) }

	put(dir+"/"+Incoming+"1", "new")
	expect("top", do(Request{Op: "list"}), "out:link plugins:folder readme.txt:file")
	expect("folder", do(Request{Op: "list", Dir: "plugins"}), "plugins/a:folder plugins/up:link")
	for p, want := range map[string]string{"out": "link", "plugins/up": "link", "out/x": "link", "readme.txt": "missing", "none": "missing", "..": "link", "/etc": "link"} {
		expect("list "+p, do(Request{Op: "list", Dir: p}), want)
	}
	expect("stat", do(Request{Op: "stat", Paths: []string{"plugins", "out", "out/keep.txt", "none"}}), "plugins:folder out:link out/keep.txt:link none:missing")

	expect("taken name", do(Request{Op: "place", From: Incoming + "1", Paths: []string{"readme.txt"}}), "exists")
	if _, err := os.Stat(dir + "/" + Incoming + "1"); err == nil {
		t.Error("a refused upload was left behind")
	}
	send := func(p string, replace bool) string {
		t.Helper()
		put(dir+"/"+Incoming+"1", "new")
		return do(Request{Op: "place", From: Incoming + "1", Paths: []string{p}, Replace: replace})
	}
	expect("replace", send("readme.txt", true), "")
	expect("new folders", send("a/b/c.txt", false), "")
	expect("through a link", send("out/x.txt", true), "link")
	expect("over a link", send("out", true), "link")
	expect("over a folder", send("plugins", true), "exists")
	expect("below a file", send("readme.txt/x", true), "exists")
	expect("other files", do(Request{Op: "place", From: "readme.txt", Paths: []string{"x"}}), "missing")
	if b, _ := os.ReadFile(dir + "/readme.txt"); string(b) != "new" {
		t.Errorf("replaced file: %q", b)
	}
	if i, err := os.Stat(dir + "/readme.txt"); err != nil || i.Mode().Perm() != 0o644 {
		t.Error("the mode changed", i, err)
	}

	expect("new folder", change(Change{"create_folder", "x/y", ""}), "")
	expect("same folder", change(Change{"create_folder", "x/y", ""}), "exists")
	expect("rename", change(Change{"move", "a/b/c.txt", "x/y/d.txt"}), "")
	expect("no overwriting", change(Change{"move", "readme.txt", "x/y/d.txt"}), "exists")
	expect("move out", change(Change{"move", "readme.txt", "out/readme.txt"}), "link")
	expect("delete outside", change(Change{"delete", "out/keep.txt", ""}), "link")
	expect("leave", change(Change{"delete", "../x", ""}), "link")
	expect("missing", change(Change{"delete", "none", ""}), "missing")
	out, err := Perform(dir, "", Request{Op: "change", Changes: []Change{{"delete", "a", ""}, {"delete", "none", ""}, {"delete", "x", ""}}})
	if err == nil || out.Done != 1 {
		t.Error("changes before a failure:", out.Done, err)
	}
	// Deleting a folder removes links in it, not what they lead to.
	expect("delete", change(Change{"delete", "plugins", ""}, Change{"delete", "out", ""}), "")
	expect("rest", do(Request{Op: "list"}), "readme.txt:file x:folder")
	if b, _ := os.ReadFile(outside + "/keep.txt"); string(b) != "keep" {
		t.Error("a file outside the volume changed")
	}

	put(dir+"/"+Incoming+"2", "old")
	put(dir+"/"+Incoming+"3", "young")
	past := time.Now().Add(-72 * time.Hour)
	if err := os.Chtimes(dir+"/"+Incoming+"2", past, past); err != nil {
		t.Fatal(err)
	}
	send("readme.txt", true)
	if left, _ := filepath.Glob(dir + "/" + Incoming + "*"); len(left) != 1 || !strings.HasSuffix(left[0], "3") {
		t.Error("forgotten uploads:", left)
	}
}
