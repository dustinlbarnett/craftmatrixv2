package volume

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPerform(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the tool gives files to another user, so this needs root")
	}
	dir, job, outside := t.TempDir(), t.TempDir(), t.TempDir()
	put := func(p, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(dir+"/plugins/a/config.yml", "a: 1")
	put(dir+"/plugins/x.jar", "jar")
	put(dir+"/binary.yml", "\x00\xff")
	put(outside+"/secret.yml", "secret")
	put(job+"/blob1", "new jar")
	for link, to := range map[string]string{"/file.yml": outside + "/secret.yml", "/folder": outside, "/plugins/up": "../../.."} {
		if err := os.Symlink(to, dir+link); err != nil {
			t.Fatal(err)
		}
	}

	out, err := Perform(dir, job, Request{Op: "read", Paths: []string{"plugins/a/config.yml", "file.yml", "folder/secret.yml", "none.yml", "binary.yml", "plugins"}})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []File{{Text: "a: 1"}, {Problem: "link"}, {Problem: "link"}, {Problem: "missing"}, {Problem: "binary"}, {Problem: "missing"}} {
		if f := out.Files[i]; f.Text != want.Text || f.Problem != want.Problem {
			t.Errorf("%s: %q %q", f.Path, f.Text, f.Problem)
		}
	}
	for _, p := range []string{"../x", "/etc/passwd", "a/../../x", "", ".", "a//b", "a\\b", "a\nb"} {
		if _, err := Perform(dir, job, Request{Op: "read", Paths: []string{p}}); err == nil {
			t.Errorf("%q was read", p)
		}
		if _, err := Perform(dir, job, Request{Op: "apply", Writes: []Write{{Path: p}}}); err == nil {
			t.Errorf("%q was written", p)
		}
	}
	for _, p := range []string{"file.yml", "folder/new.yml", "folder/secret.yml", "plugins/up/new.yml"} {
		if _, err := Perform(dir, job, Request{Op: "apply", Writes: []Write{{Path: p, Text: "changed"}}}); err == nil {
			t.Errorf("a write followed the link %s", p)
		}
	}
	if b, _ := os.ReadFile(outside + "/secret.yml"); string(b) != "secret" {
		t.Error("a file outside the volume changed")
	}

	if _, err := Perform(dir, job, Request{Op: "apply", Delete: []string{"plugins/x.jar", "none.jar"},
		Writes: []Write{{Path: "plugins/y.jar", Blob: "blob1"}, {Path: "new/folder/c.yml", Text: "c"}, {Path: "plugins/a/config.yml", Text: "a: 2"}}}); err != nil {
		t.Fatal(err)
	}
	out, err = Perform(dir, job, Request{Op: "jars", Dir: "plugins"})
	if err != nil || len(out.Files) != 1 || out.Files[0].Path != "y.jar" || out.Files[0].Size != 7 {
		t.Error("jars:", out, err)
	}
	if b, _ := os.ReadFile(dir + "/plugins/a/config.yml"); string(b) != "a: 2" {
		t.Errorf("config: %q", b)
	}
	out, err = Perform(dir, job, Request{Op: "texts", Ext: []string{".yml"}, Skip: []string{"new"}})
	var names []string
	for _, f := range out.Files {
		names = append(names, f.Path)
	}
	if list := strings.Join(names, " "); err != nil || !strings.Contains(list, "plugins/a/config.yml") || strings.Contains(list, "file.yml") || strings.Contains(list, "new/") {
		t.Error("texts:", list, err)
	}
}
