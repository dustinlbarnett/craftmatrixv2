package ops

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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

// writePack turns the files of a modpack into a tar stream for the volume, or
// for the folder below in it. They come from strangers on the internet, so every
// name is checked here again, and nothing but regular files gets in. At the top
// of a volume, the list of the files follows, for a later update.
func writePack(file, below string, w io.Writer) error {
	out := tar.NewWriter(w)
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
	list := map[string]string{}
	err := readPack(file, func(name string, size int64, r io.Reader) error {
		name = path.Join(below, name)
		if err := folder(path.Dir(name)); err != nil {
			return err
		}
		if err := header(tar.TypeReg, name, 0o644, size); err != nil {
			return err
		}
		h := sha256.New()
		_, err := io.CopyN(io.MultiWriter(out, h), r, size)
		list[name] = hex.EncodeToString(h.Sum(nil))
		return err
	})
	if err != nil {
		return err
	}
	if below == "" {
		b, err := json.Marshal(list)
		if err != nil {
			return err
		}
		if err := header(tar.TypeReg, volume.PackList, 0o600, int64(len(b))); err != nil {
			return err
		}
		if _, err := out.Write(b); err != nil {
			return err
		}
	}
	return out.Close()
}

// packSums returns the SHA-256 of each file of a modpack.
func packSums(file string) (map[string]string, error) {
	out := map[string]string{}
	return out, readPack(file, func(name string, size int64, r io.Reader) error {
		h := sha256.New()
		_, err := io.Copy(h, r)
		out[name] = hex.EncodeToString(h.Sum(nil))
		return err
	})
}

// readPack checks and passes on each file of a modpack.
func readPack(file string, each func(name string, size int64, r io.Reader) error) error {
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
	in, total := tar.NewReader(z), int64(0)
	for n := 0; ; n++ {
		h, err := in.Next()
		if errors.Is(err, io.EOF) {
			return nil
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
		if err := each(h.Name, h.Size, in); err != nil {
			return err
		}
	}
}

// keptFiles is the folder for files that somebody had changed and that an update
// of the modpack replaced.
const keptFiles = "before-modpack-update"

// updatePack puts the files of another version of the modpack into the volume.
// The server is stopped. Until it runs with them, the files from before wait
// beside them.
func (a *attempt) updatePack(ctx context.Context) (string, error) {
	in, v := a.change.in, a.rec.volume()
	info, err := os.Stat(a.pluginPath(in.PackFiles))
	if err != nil {
		return "", core.Failf("plugin_file_missing", "The agent does not have the files of the modpack. Send them first")
	}
	if e, err := a.engineInfo(ctx); err == nil {
		// Text files are about a quarter of their size in the archive.
		if _, free, err := core.DiskSpace(e.DataDir, a.StateDir); err == nil && free < 2<<10+info.Size()*4>>20 {
			return "", core.Failf("not_enough_disk", "Only %d MB of disk space is free on this host, which is too little for the files of the modpack", free)
		}
	}
	var known map[string]string
	if in.OldPackFiles != "" {
		if known, err = packSums(a.pluginPath(in.OldPackFiles)); errors.Is(err, os.ErrNotExist) {
			return "", core.Failf("plugin_file_missing", "The agent does not have the files of the old version of the modpack. Send them first")
		} else if err != nil {
			return "", err
		}
	}
	level := "world"
	if a.Import != nil {
		files, err := a.readTexts(ctx, v, []string{"server.properties"})
		if err != nil {
			return "", err
		}
		if name := a.Import.LevelName(files["server.properties"]); volume.Clean(name) {
			level = name
		}
	}
	// What an earlier change could not delete must not look like files to bring back.
	if _, err := a.files.Do(ctx, v, volume.Request{Op: "clean"}, nil); err != nil {
		return "", engineError(err)
	}
	a.rec.Trial.Pack = true
	if err := a.save(); err != nil {
		return "", err
	}
	if err := a.putFiles(ctx, a.rec, func(w io.Writer) error { return writePack(a.pluginPath(in.PackFiles), volume.NewFiles, w) }); err != nil {
		return "", err
	}
	kept := keptFiles + "/" + time.Now().UTC().Format("2006-01-02-150405")
	out, err := a.files.Do(ctx, v, volume.Request{Op: "update_pack", Dir: kept, File: level, Known: known}, nil)
	if err != nil {
		return "", engineError(err)
	}
	if len(out.Files) == 0 {
		return fmt.Sprintf("Files changed: %d", out.Done), nil
	}
	return fmt.Sprintf("Files changed: %d. Of these, %d had been edited here, and are kept in %s", out.Done, len(out.Files), kept), nil
}
