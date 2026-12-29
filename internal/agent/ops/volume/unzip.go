package volume

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"

	archives "craftmatrix/internal/agent/unpack"
)

// checkEvery is how much is written before the free disk space is looked at again.
const checkEvery = 32 << 20

// unzip unpacks the archive Paths[0] into the new folder From, for `place` to
// put at Paths[1]. The archive can come from anyone.
func unzip(root *os.Root, in Request) (err error) {
	if len(in.Paths) != 2 || !Clean(in.From) || !strings.HasPrefix(in.From, Incoming) || strings.Contains(in.From, "/") {
		return refuse("missing", "%q is not a place to unzip to", in.From)
	}
	forgotten(root)
	file, to := in.Paths[0], in.Paths[1]
	switch info, problem, err := look(root, to); {
	case err != nil:
		return err
	case problem == "link":
		return refuse("link", "The path contains a link")
	case info != nil:
		return refuse("exists", "%s exists already", to)
	}
	switch _, problem, err := find(root, file); {
	case err != nil:
		return err
	case problem == "link":
		return refuse("link", "The path contains a link")
	case problem != "":
		return refuse("missing", "There is no file %s", file)
	}
	f, err := root.OpenFile(file, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer f.Close()

	defer func() {
		if bad := (*archives.Error)(nil); errors.As(err, &bad) {
			err = refuse("invalid", "%s", bad.Message)
		} else if errors.Is(err, archives.ErrNoRoom) || errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
			err = refuse("full", "The host does not have enough free disk space for the unpacked files")
		}
	}()
	disk := &disk{root: root, keep: in.Keep}
	room, err := disk.room()
	if err != nil {
		return err
	}
	z, err := archives.OpenZip(f)
	if err != nil {
		return err
	}
	// First without writing anything, which finds most of what can be wrong.
	top, err := z.Check(room)
	if err != nil {
		return err
	}
	// "Pack.zip" often holds a folder "Pack". Nobody wants Pack/Pack.
	if name := path.Base(file); top != path.Base(to) && top != strings.TrimSuffix(name, path.Ext(name)) {
		top = ""
	}
	if err := makeFolders(root, in.From); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = root.RemoveAll(in.From)
		}
	}()
	return z.Each(room, func(e archives.ZipFile, body io.Reader) error {
		p := path.Join(in.From, e.Path)
		if top != "" {
			p = path.Join(in.From, strings.TrimPrefix(strings.TrimPrefix(e.Path, top), "/"))
		}
		if err := disk.use(4 << 10); err != nil { // many small files fill a disk, too
			return err
		}
		if e.Folder {
			return makeFolders(root, p)
		}
		if err := makeFolders(root, path.Dir(p)); err != nil {
			return err
		}
		return unzipOne(root, p, e, body, disk)
	})
}

func unzipOne(root *os.Root, p string, e archives.ZipFile, body io.Reader, disk *disk) error {
	f, err := root.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	mode, uid, gid := owner(nil)
	_, err = io.Copy(f, io.TeeReader(body, disk))
	err = errors.Join(err, f.Chown(uid, gid), f.Chmod(mode), f.Close())
	if err == nil && !e.Modified.IsZero() {
		_ = root.Chtimes(p, e.Modified, e.Modified) // some dates in archives are impossible
	}
	return err
}

// disk watches the free space, which servers and other uploads use as well.
type disk struct {
	root *os.Root
	keep int64
	used int64 // since the last look
}

func (d *disk) room() (int64, error) {
	f, err := d.root.Open(".")
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var st syscall.Statfs_t
	if err := syscall.Fstatfs(int(f.Fd()), &st); err != nil {
		return 0, &fs.PathError{Op: "statfs", Path: ".", Err: err}
	}
	return max(0, int64(st.Bavail)*int64(st.Bsize)-d.keep), nil
}

func (d *disk) use(n int64) error {
	if d.used += n; d.used < checkEvery {
		return nil
	}
	d.used = 0
	room, err := d.room()
	if err == nil && room == 0 {
		err = archives.ErrNoRoom
	}
	return err
}

func (d *disk) Write(p []byte) (int, error) {
	if err := d.use(int64(len(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}
