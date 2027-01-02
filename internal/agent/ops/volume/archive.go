package volume

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"
)

// A restore first unpacks next to the files in use, in newDir. The swap then
// only renames, so the server is down for a moment, and the files from before
// wait in oldDir until the server has started with the new ones. If swapMark
// exists, everything outside restoreDir is new. A new world replaces only a few
// folders, and swapMark then has their paths.
const (
	restoreDir = ".craftmatrix-restore"
	newDir     = restoreDir + "/new"
	oldDir     = restoreDir + "/old"
	swapMark   = restoreDir + "/swapped"
	// swapPlace has the folder that the files in oldDir belong in, if that is
	// not the volume itself.
	swapPlace = restoreDir + "/place"
)

// Aside reports whether a path belongs to a restore or an upload in progress, or
// to the map, and not to the server. Backups leave these out, and a restore neither moves
// nor deletes an upload, which can then still finish.
func Aside(p string) bool {
	top, _, _ := strings.Cut(p, "/")
	return top == restoreDir || top == MapDir || strings.HasPrefix(top, Incoming)
}

// archive writes the whole volume to file as a compressed tar, and returns the
// size of the files in it and a list of them, unless there are too many. Files
// can change and disappear meanwhile.
func archive(root *os.Root, file string, only *Only) (size int64, index *Index, err error) {
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return 0, nil, err
	}
	defer f.Close()
	b := bufio.NewWriterSize(f, 1<<20)
	z, _ := gzip.NewWriterLevel(b, gzip.BestSpeed) // worlds are already compressed
	t := &indexed{Writer: tar.NewWriter(z), index: &Index{Files: []Entry{}, Names: []PlayerName{}}}
	if err := pack(root, t, ".", &size, only); err != nil {
		return 0, nil, err
	}
	if t.index != nil {
		if err := t.index.readTexts(root); err != nil {
			return 0, nil, err
		}
	}
	return size, t.index, errors.Join(t.Close(), z.Close(), b.Flush(), f.Sync())
}

func gone(err error) bool { return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) }

// entries lists a folder without following a link.
func entries(root *os.Root, dir string) ([]fs.DirEntry, error) {
	d, err := root.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	return d.ReadDir(-1)
}

func pack(root *os.Root, t *indexed, dir string, size *int64, only *Only) error {
	list, err := entries(root, dir)
	if dir != "." && gone(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range list {
		p := path.Join(dir, e.Name())
		if Aside(p) {
			continue
		}
		info, err := root.Lstat(p)
		if gone(err) {
			continue
		}
		if err != nil {
			return err
		}
		switch {
		case info.IsDir():
			if err := header(t, p+"/", info, ""); err != nil {
				return err
			}
			err = pack(root, t, p, size, only)
		case info.Mode()&fs.ModeSymlink != 0:
			var link string
			if link, err = root.Readlink(p); err == nil {
				err = header(t, p, info, link)
			}
		case info.Mode().IsRegular():
			most := info.Size()
			if only != nil && strings.HasPrefix(p, only.Dir+"/") {
				n, ok := only.Sizes[p]
				if !ok {
					continue
				}
				if n > most {
					return fmt.Errorf("%s has %d bytes, and not the %d that the server saved", p, most, n)
				}
				most = n
			}
			err = packFile(root, t, p, size, most)
		}
		if err != nil && !gone(err) {
			return fmt.Errorf("%s: %w", p, err)
		}
	}
	return nil
}

func header(t *indexed, name string, info fs.FileInfo, link string) error {
	h, err := tar.FileInfoHeader(info, link)
	if err != nil {
		return err
	}
	// The names belong to the image that the tool runs in, so only the numbers count.
	h.Name, h.Uname, h.Gname = name, "", ""
	return t.WriteHeader(h)
}

// packFile adds the first bytes of a file, up to most.
func packFile(root *os.Root, t *indexed, p string, size *int64, most int64) error {
	f, err := root.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, syscall.ELOOP) {
		return nil // became a link just now
	}
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return err
	}
	h, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return err
	}
	h.Name, h.Uname, h.Gname, h.Size = p, "", "", min(info.Size(), most)
	if err := t.WriteHeader(h); err != nil {
		return err
	}
	*size += h.Size
	// A log can grow while it is read, and a file can get shorter. The archive
	// needs exactly the size that it was told.
	n, err := io.Copy(t, io.LimitReader(f, h.Size))
	if err == nil && n < h.Size {
		_, err = io.CopyN(t, zeros{}, h.Size-n)
	}
	return err
}

type zeros struct{}

func (zeros) Read(b []byte) (int, error) { clear(b); return len(b), nil }

// unpack writes the archive to newDir, or only what is in take. A damaged
// archive fails here, before anything in use has changed.
func unpack(root *os.Root, file string, take []Take) error {
	if err := root.RemoveAll(restoreDir); err != nil {
		return err
	}
	if err := errors.Join(root.Mkdir(restoreDir, 0o700), root.Mkdir(newDir, 0o700)); err != nil {
		return err
	}
	to, err := root.OpenRoot(newDir)
	if err != nil {
		return err
	}
	defer to.Close()
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	z, err := gzip.NewReader(bufio.NewReaderSize(f, 1<<20))
	if err != nil {
		return err
	}
	t := tar.NewReader(z)
	found := make([]bool, len(take))
	for {
		h, err := t.Next()
		if err == io.EOF {
			break
		}
		if err == nil && len(take) > 0 {
			name, nth := taken(take, path.Clean(h.Name))
			if nth < 0 {
				continue
			}
			h.Name, found[nth] = name, true
			err = to.MkdirAll(path.Dir(name), 0o700)
		}
		if err == nil {
			err = unpackOne(to, t, h)
		}
		if err != nil {
			return err
		}
	}
	if nth := slices.Index(found, false); nth >= 0 {
		return refuse("missing", "There is no %s in this backup", take[nth].Path)
	}
	// The end of the compressed stream holds its checksum.
	if _, err := io.Copy(io.Discard, z); err != nil {
		return err
	}
	syscall.Sync()
	return nil
}

func unpackOne(to *os.Root, t *tar.Reader, h *tar.Header) (err error) {
	name, mode := path.Clean(h.Name), h.FileInfo().Mode()
	switch h.Typeflag {
	case tar.TypeDir:
		err = to.MkdirAll(name, 0o700)
	case tar.TypeSymlink:
		if err = to.Symlink(h.Linkname, name); err == nil {
			err = to.Lchown(name, h.Uid, h.Gid)
		}
		return err
	case tar.TypeReg:
		var f *os.File
		if f, err = to.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600); err != nil {
			return err
		}
		_, err = io.Copy(f, t)
		err = errors.Join(err, f.Close())
	default:
		return nil
	}
	if err != nil {
		return err
	}
	// The owner first, because changing it can drop bits of the mode.
	if err := errors.Join(to.Lchown(name, h.Uid, h.Gid), to.Chmod(name, mode.Perm()|mode&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky))); err != nil {
		return err
	}
	return to.Chtimes(name, time.Now(), h.ModTime)
}

// NewFiles is the folder in the volume that a replacement is unpacked to.
const NewFiles = newDir

// split returns the folder that all paths in only are in, and their names.
func split(only []string) (dir string, names []string) {
	dir = "."
	for _, p := range only {
		dir, names = path.Dir(p), append(names, path.Base(p))
	}
	return dir, names
}

// takes reports whether a replacement of the folders in only, or of everything
// if that is empty, covers an entry.
func takes(only []string, name string) bool {
	return !Aside(name) && (len(only) == 0 || slices.Contains(only, name))
}

// move renames everything in one folder into another. If from holds the files
// in use, it takes only what is replaced.
func move(root *os.Root, from, to string, inUse bool, only []string) error {
	list, err := entries(root, from)
	if err != nil {
		return err
	}
	for _, e := range list {
		if inUse && !takes(only, e.Name()) {
			continue
		}
		if err := root.Rename(path.Join(from, e.Name()), path.Join(to, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// swap puts the unpacked files in place of those in use: of everything, or only
// of the named folders.
func swap(root *os.Root, only []string) error {
	dir, names := split(only)
	for _, p := range only {
		if path.Dir(p) != dir {
			return errors.New("only folders that are in the same folder can be replaced")
		}
	}
	list, err := entries(root, newDir)
	if err != nil {
		return err
	}
	for _, e := range list {
		if !takes(names, e.Name()) {
			return fmt.Errorf("%s is not part of what is replaced", e.Name())
		}
	}
	if dir != "." {
		if err := errors.Join(makeFolders(root, dir), root.WriteFile(swapPlace, []byte(dir), 0o600)); err != nil {
			return err
		}
		syscall.Sync()
	}
	if err := errors.Join(root.Mkdir(oldDir, 0o700), move(root, dir, oldDir, true, names)); err != nil {
		return err
	}
	syscall.Sync()
	if err := root.WriteFile(swapMark, []byte(strings.Join(only, "\n")), 0o600); err != nil {
		return err
	}
	syscall.Sync()
	err = move(root, newDir, dir, false, nil)
	syscall.Sync()
	return err
}

// unswap brings the files from before back, from any point that unpack or swap
// got to, and also after it was interrupted itself.
func unswap(root *os.Root) error {
	dir := "."
	if place, err := root.ReadFile(swapPlace); err == nil {
		dir = string(place)
	} else if !gone(err) {
		return err
	}
	if mark, err := root.ReadFile(swapMark); err == nil {
		var only []string
		if len(mark) > 0 {
			_, only = split(strings.Split(string(mark), "\n"))
		}
		list, err := entries(root, dir)
		if err != nil {
			return err
		}
		for _, e := range list {
			if takes(only, e.Name()) {
				if err := root.RemoveAll(path.Join(dir, e.Name())); err != nil {
					return err
				}
			}
		}
		syscall.Sync()
		if err := root.Remove(swapMark); err != nil {
			return err
		}
		syscall.Sync()
	} else if !gone(err) {
		return err
	}
	if err := move(root, oldDir, dir, false, nil); err != nil && !gone(err) {
		return err
	}
	syscall.Sync()
	return root.RemoveAll(restoreDir)
}
