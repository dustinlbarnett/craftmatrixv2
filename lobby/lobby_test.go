package lobby

import (
	"archive/zip"
	"bytes"
	"io"
	"io/fs"
	"os"
	"strings"
	"testing"
)

// The jar contains the source that it was built from.
func TestJarIsUpToDate(t *testing.T) {
	z, err := zip.NewReader(bytes.NewReader(Jar), int64(len(Jar)))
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
	if !strings.Contains(built["plugin.yml"], `version: "`+Version+`"`) {
		t.Error("the jar has another version than VERSION. Run lobby/build.sh")
	}
	err = fs.WalkDir(os.DirFS("."), "src", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if string(b) != built[p] {
			t.Errorf("%s has changed since the jar was built. Run lobby/build.sh", p)
		}
		delete(built, p)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for name := range built {
		if strings.HasPrefix(name, "src/") {
			t.Errorf("%s is gone, but still in the jar. Run lobby/build.sh", name)
		}
	}
}
