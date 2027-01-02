// Package jartest checks the plugins of our own that are in the repository.
package jartest

import (
	"archive/zip"
	"bytes"
	"io"
	"io/fs"
	"os"
	"strings"
	"testing"
)

// UpToDate compares a jar with the source in the folder of the test. The jar
// contains the source that it was built from.
func UpToDate(t *testing.T, jar []byte, version string) {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(jar), int64(len(jar)))
	if err != nil {
		t.Fatal(err)
	}
	built := map[string]string{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		built[f.Name] = string(b)
	}
	if !strings.Contains(built["plugin.yml"], `version: "`+version+`"`) {
		t.Error("the jar has another version than VERSION. Run build.sh")
	}
	err = fs.WalkDir(os.DirFS("."), "src", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if string(b) != built[p] {
			t.Errorf("%s has changed since the jar was built. Run build.sh", p)
		}
		delete(built, p)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for name := range built {
		if strings.HasPrefix(name, "src/") {
			t.Errorf("%s is gone, but still in the jar. Run build.sh", name)
		}
	}
}
