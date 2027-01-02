package ops

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/ops/volume"
)

func TestWritePack(t *testing.T) {
	pack := func(entries ...tar.Header) string {
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		w := tar.NewWriter(z)
		for _, h := range entries {
			if err := w.WriteHeader(&h); err != nil {
				t.Fatal(err)
			}
			io.WriteString(w, strings.Repeat("x", int(h.Size)))
		}
		w.Close()
		z.Close()
		name := filepath.Join(t.TempDir(), "pack")
		if err := os.WriteFile(name, b.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		return name
	}
	file := func(name string) tar.Header {
		return tar.Header{Typeflag: tar.TypeReg, Name: name, Size: 3, Mode: 0o777, Uid: 0}
	}

	var out bytes.Buffer
	if err := writePack(pack(file("config/deep/a.toml"), file("config/b.toml"), file("server-icon.png")), "", &out); err != nil {
		t.Fatal(err)
	}
	var names []string
	for r := tar.NewReader(&out); ; {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
		if h.Uid != packOwner || h.Gid != packOwner || h.Typeflag == tar.TypeReg && h.Mode != 0o644 && h.Name != volume.PackList {
			t.Errorf("%s belongs to %d with mode %o", h.Name, h.Uid, h.Mode)
		}
	}
	// Each folder comes once, before what is in it.
	if want := []string{"config/", "config/deep/", "config/deep/a.toml", "config/b.toml", "server-icon.png", ".craftmatrix-pack.json"}; !slices.Equal(names, want) {
		t.Errorf("got %v", names)
	}

	for name, h := range map[string]tar.Header{
		"a way out":        file("../outside"),
		"a hidden way out": file("config/../../outside"),
		"a full path":      file("/etc/passwd"),
		"our own folder":   file(".craftmatrix-restore/a"),
		"a link":           {Typeflag: tar.TypeSymlink, Name: "world", Linkname: "/etc"},
		"a hard link":      {Typeflag: tar.TypeLink, Name: "world", Linkname: "server.properties"},
		"a device":         {Typeflag: tar.TypeChar, Name: "tty"},
	} {
		var failed *core.OpError
		if err := writePack(pack(file("fine"), h), "", io.Discard); !errors.As(err, &failed) || failed.Code != "archive_invalid" {
			t.Errorf("%s: %v", name, err)
		}
	}
	broken := filepath.Join(t.TempDir(), "pack")
	os.WriteFile(broken, []byte("not an archive"), 0o600)
	if err := writePack(broken, "", io.Discard); err == nil {
		t.Error("a broken file was accepted")
	}
}
