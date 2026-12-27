package ops

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/ops/volume"
)

const (
	packOwner = 1000 // the user that servers run as in the image
	// A small archive can unpack to very much, so both have a limit.
	maxPackBytes   = 8 << 30
	maxPackEntries = 200_000
)

// writePack turns the files of a modpack into a tar stream for the volume.
// They come from strangers on the internet, so every name is checked here
// again, and nothing but regular files gets in.
func writePack(file string, w io.Writer) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	invalid := func(why string) error { return core.Failf("archive_invalid", "The files of the modpack %s", why) }
	z, err := gzip.NewReader(f)
	if err != nil {
		return invalid("are damaged")
	}
	in, out := tar.NewReader(z), tar.NewWriter(w)
	now, dirs := time.Now().Truncate(time.Second), map[string]bool{".": true}
	header := func(kind byte, name string, mode, size int64) error {
		return out.WriteHeader(&tar.Header{Typeflag: kind, Name: name, Mode: mode, Size: size, Uid: packOwner, Gid: packOwner, ModTime: now})
	}
	// The engine would create missing folders for root.
	var folder func(name string) error
	folder = func(name string) error {
		if dirs[name] {
			return nil
		}
		if err := folder(path.Dir(name)); err != nil {
			return err
		}
		dirs[name] = true
		return header(tar.TypeDir, name+"/", 0o755, 0)
	}
	total := int64(0)
	for n := 0; ; n++ {
		h, err := in.Next()
		if errors.Is(err, io.EOF) {
			return out.Close()
		}
		if err != nil {
			return invalid("are damaged")
		}
		total += h.Size
		switch {
		case h.Typeflag != tar.TypeReg:
			return invalid("contain something that is not a regular file")
		case !volume.Clean(h.Name) || strings.HasPrefix(h.Name, ".craftmatrix"):
			return invalid("contain a name that is not allowed")
		case total > maxPackBytes || n >= maxPackEntries:
			return invalid("are too large")
		}
		if err := folder(path.Dir(h.Name)); err != nil {
			return err
		}
		if err := header(tar.TypeReg, h.Name, 0o644, h.Size); err != nil {
			return err
		}
		if _, err := io.CopyN(out, in, h.Size); err != nil {
			return err
		}
	}
}
