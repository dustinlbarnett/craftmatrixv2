package addon

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	idA = "11111111-2222-3333-4444-55555555555a"
	idB = "11111111-2222-3333-4444-55555555555b"
)

func manifest(id, kind, more string) string {
	return "\ufeff// made by hand\n" + `{"format_version": 2, "header": {"name": "pack.name", "description": "§aIt's // fine, }", "uuid": "` + strings.ToUpper(id) + `", "version": [1, 2, 3],},
		/* the content */ "modules": [{"type": "` + kind + `", "uuid": "` + idB + `", "version": "1.0.0"}]` + more + `}`
}

func zipped(t *testing.T, files ...string) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for i := 0; i < len(files); i += 2 {
		w, err := z.Create(files[i])
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, files[i+1])
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func open(t *testing.T, content []byte) (*Addon, error) {
	dir := t.TempDir()
	name := filepath.Join(dir, "upload")
	if err := os.WriteFile(name, content, 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := Open(name, dir)
	if err == nil {
		t.Cleanup(a.Close)
	}
	return a, err
}

func TestReadManifest(t *testing.T) {
	m, err := ReadManifest([]byte(manifest(idA, "script", `, "dependencies": [{"uuid": "`+idB+`", "version": [1,0,0]}, {"module_name": "@minecraft/server", "version": "2.1.0-beta"}]`)), "pack.name=Big Trees\t##\r\nother=x\n")
	if err != nil || m.ID != idA || m.Kind != Behavior || m.Name != "Big Trees" || m.Description != "It's // fine, }" || !m.Beta || len(m.Needs) != 1 || m.Needs[0] != idB || VersionText(m.Version) != "1.2.3" {
		t.Errorf("got %+v, %v", m, err)
	}
	for _, bad := range []string{"{", `{}`, `{"header":{"uuid":"../../x","version":[1,0,0]}}`, manifest(idA, "skin_pack", ""), manifest(idA, "world_template", ""), manifest(idA, "what", ""),
		strings.Replace(manifest(idA, "data", ""), "[1, 2, 3]", `"1 2"`, 1)} {
		if _, err := ReadManifest([]byte(bad), ""); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestOpen(t *testing.T) {
	bp := zipped(t, "Trees BP/manifest.json", manifest(idA, "data", ""), "Trees BP/scripts/main.js", "1", "Trees BP/subpacks/a/manifest.json", "{}")
	a, err := open(t, zipped(t, "readme.txt", "x", "bp.mcpack", string(bp), "rp/Manifest.json", manifest(idB, "resources", ""), `rp\textures\a.png`, "png", "__MACOSX/rp/manifest.json", "x"))
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Packs) != 2 {
		t.Fatalf("got %d packs", len(a.Packs))
	}
	var b bytes.Buffer
	if err := a.WriteTar(&b, 1000, func(p Pack) string { return "worlds/world/" + p.Kind }); err != nil {
		t.Fatal(err)
	}
	var names []string
	for r := tar.NewReader(&b); ; {
		h, err := r.Next()
		if err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if h.Uid != 1000 {
			t.Errorf("%s belongs to %d", h.Name, h.Uid)
		}
		if h.Typeflag == tar.TypeReg {
			names = append(names, h.Name)
		}
	}
	want := "worlds/world/resource/manifest.json worlds/world/resource/textures/a.png worlds/world/behavior/manifest.json worlds/world/behavior/scripts/main.js worlds/world/behavior/subpacks/a/manifest.json"
	if got := strings.Join(names, " "); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestOpenRefuses(t *testing.T) {
	m := manifest(idA, "data", "")
	deep := zipped(t, "manifest.json", m)
	for range maxDepth + 1 {
		deep = zipped(t, "a.mcpack", string(deep))
	}
	for name, content := range map[string][]byte{
		"text":      []byte("hello"),
		"empty":     zipped(t, "a.txt", "x"),
		"outside":   zipped(t, "manifest.json", m, "../../evil", "x"),
		"absolute":  zipped(t, "manifest.json", m, "/evil", "x"),
		"same id":   zipped(t, "a/manifest.json", m, "b/manifest.json", m),
		"a world":   zipped(t, "level.dat", "x", "behavior_packs/a/manifest.json", m),
		"too deep":  deep,
		"bad inner": zipped(t, "a.mcpack", "nothing"),
	} {
		_, err := open(t, content)
		if e := Invalid(""); !errors.As(err, &e) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestDamagedFile(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, f := range [][2]string{{"manifest.json", manifest(idA, "data", "")}, {"scripts/main.js", "hello"}} {
		w, err := z.CreateHeader(&zip.FileHeader{Name: f[0], Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, f[1])
	}
	z.Close()
	a, err := open(t, bytes.Replace(b.Bytes(), []byte("hello"), []byte("jello"), 1))
	if err != nil {
		t.Fatal(err)
	}
	if err := a.WriteTar(io.Discard, 1000, func(Pack) string { return "x" }); err == nil {
		t.Error("a file with a wrong checksum was accepted")
	}
}
