package volume

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
)

type packed struct {
	name, text string
	mode       fs.FileMode
}

func zipOf(t *testing.T, files ...packed) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, f := range files {
		h := &zip.FileHeader{Name: f.name, Method: zip.Deflate}
		if f.mode != 0 {
			h.SetMode(f.mode)
		}
		to, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := to.Write([]byte(f.text)); err != nil && f.text != "" {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestUnzip(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the tool gives files to another user, so this needs root")
	}
	const from = Incoming + "1"
	// run unzips and places. It returns the code of a refusal or all files.
	run := func(archive []byte, name, to string, keep int64) string {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(dir+"/"+name, archive, 0o640); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(dir+"/taken", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("/tmp", dir+"/link"); err != nil {
			t.Fatal(err)
		}
		_, err := Perform(dir, "", Request{Op: "unzip", Paths: []string{name, to}, From: from, Keep: keep})
		if err == nil {
			_, err = Perform(dir, "", Request{Op: "place", Paths: []string{to}, From: from})
		}
		if _, e := os.Lstat(dir + "/" + from); e == nil {
			t.Error("something was left behind")
		}
		if r := (*Refusal)(nil); errors.As(err, &r) {
			return r.Code
		} else if err != nil {
			t.Fatal(err)
		}
		var out []string
		_ = fs.WalkDir(os.DirFS(dir+"/"+to), ".", func(p string, d fs.DirEntry, _ error) error {
			info, err := d.Info()
			if err != nil {
				t.Fatal(err)
			}
			if st := info.Sys().(*syscall.Stat_t); st.Uid != ServerID || st.Gid != ServerID {
				t.Errorf("%s belongs to %d", p, st.Uid)
			}
			if !d.IsDir() {
				b, _ := os.ReadFile(dir + "/" + to + "/" + p)
				p += "=" + string(b)
			}
			out = append(out, p)
			return nil
		})
		slices.Sort(out)
		return strings.Join(out, " ")
	}
	expect := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s: got %q, want %q", what, got, want)
		}
	}
	file := func(name string) packed { return packed{name: name, text: "x"} }
	world := zipOf(t, packed{name: "db/"}, file("db/1.ldb"), file("level.dat"), packed{name: "empty/"})
	expect("world", run(world, "a.mcworld", "worlds/Castle", 0), ". db db/1.ldb=x empty level.dat=x")
	expect("own folder", run(zipOf(t, packed{name: "Pack/"}, file("Pack/a"), file("Pack/b/c")), "Pack.zip", "x", 0), ". a=x b b/c=x")
	expect("other folder", run(zipOf(t, file("data/a")), "Pack.zip", "x", 0), ". data data/a=x")
	expect("Windows paths", run(zipOf(t, file(`a\b`)), "p.zip", "x", 0), ". a a/b=x")

	expect("taken", run(world, "a.zip", "taken", 0), "exists")
	expect("over itself", run(world, "a.zip", "a.zip", 0), "exists")
	expect("below a link", run(world, "a.zip", "link/x", 0), "link")
	expect("full disk", run(world, "a.zip", "x", 1<<60), "full")
	expect("no archive", run([]byte("hello"), "a.zip", "x", 0), "invalid")
	expect("empty", run(zipOf(t), "a.zip", "x", 0), "invalid")
	expect("damaged", run(world[:len(world)-30], "a.zip", "x", 0), "invalid")
	for _, bad := range []packed{file("../out"), file("a/../../out"), file("/etc/x"), file(`..\out`), file(`C:\x`), file("a\nb"),
		{name: "l", text: "/etc/passwd", mode: fs.ModeSymlink | 0o777}, {name: "dev", mode: fs.ModeDevice | 0o666}} {
		expect(bad.name, run(zipOf(t, file("fine"), bad), "a.zip", "x", 0), "invalid")
	}
	expect("twice", run(zipOf(t, file("a"), file("a")), "a.zip", "x", 0), "invalid")
	expect("file as folder", run(zipOf(t, file("a"), file("a/b")), "a.zip", "x", 0), "invalid")

	// An archive that says it is huge is refused before anything is written,
	// and one that says less than it holds is not believed.
	size := func(b []byte, n uint32) []byte {
		b = bytes.Clone(b)
		at := bytes.Index(b, []byte("PK\x01\x02"))
		binary.LittleEndian.PutUint32(b[at+24:], n)
		return b
	}
	one := zipOf(t, packed{name: "a", text: strings.Repeat("x", 100_000)})
	expect("lies about its size", run(size(one, 10), "a.zip", "x", 0), "invalid")
	expect("ends early", run(size(one, 200_000), "a.zip", "x", 0), "invalid")
}
