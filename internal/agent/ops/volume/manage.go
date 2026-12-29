package volume

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"
)

// Incoming starts the name of a file that is still being sent, or of a folder
// that is still being unzipped. It lies in the
// top folder of the volume.
const Incoming = ".craftmatrix-upload-"

// ours are files of the platform that nobody needs to see.
func ours(p string) bool {
	return Aside(p) || path.Base(p) == ".craftmatrix-new"
}

func describe(p string, info fs.FileInfo) File {
	f := File{Path: p, Modified: info.ModTime().UTC(), Kind: "other"}
	switch {
	case info.Mode().IsRegular():
		f.Kind, f.Size = "file", info.Size()
	case info.IsDir():
		f.Kind = "folder"
	case info.Mode()&fs.ModeSymlink != 0:
		f.Kind = "link"
	}
	return f
}

// folder refuses a path that does not lead to a folder without any link. The
// empty path is the volume itself.
func folder(root *os.Root, p string) error {
	if p == "" {
		return nil
	}
	if !Clean(p) {
		return refuse("link", "%q is not a path in the volume", p)
	}
	info, problem, err := look(root, p)
	switch {
	case err != nil:
		return err
	case problem == "link" || info != nil && info.Mode()&fs.ModeSymlink != 0:
		return refuse("link", "The path contains a link")
	case info == nil || !info.IsDir():
		return refuse("missing", "There is no folder %s", p)
	}
	return nil
}

// list returns what is directly in a folder, by name.
func list(root *os.Root, dir string) (out Response, err error) {
	if err := folder(root, dir); err != nil {
		return out, err
	}
	d, err := root.Open(path.Clean("./" + dir))
	if err != nil {
		return out, err
	}
	defer d.Close()
	entries, err := d.ReadDir(-1)
	if err != nil {
		return out, err
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, e := range entries {
		p := path.Join(dir, e.Name())
		info, err := e.Info()
		if err != nil || !Clean(p) || ours(p) {
			continue // gone by now, or with a name that no request can use
		}
		if len(out.Files) == maxItems {
			out.Truncated = true
			break
		}
		out.Files = append(out.Files, describe(p, info))
	}
	return out, nil
}

// free refuses a path that is taken, and creates the folders that lead to it.
func free(root *os.Root, p string) error {
	switch info, problem, err := look(root, p); {
	case err != nil:
		return err
	case problem == "link":
		return refuse("link", "The path contains a link")
	case info != nil:
		return refuse("exists", "%s exists already", p)
	}
	return parents(root, p)
}

// parents creates the folders that lead to a path. A file can be in the way.
func parents(root *os.Root, p string) error {
	for dir := path.Dir(p); dir != "."; dir = path.Dir(dir) {
		if info, err := root.Lstat(dir); err == nil && !info.IsDir() {
			return refuse("exists", "%s is not a folder", dir)
		}
	}
	return makeFolders(root, path.Dir(p))
}

// change returns how many of the changes it made.
func change(root *os.Root, changes []Change) (int, error) {
	for _, c := range changes {
		if !Clean(c.Path) || c.Action == "move" && !Clean(c.To) {
			return 0, refuse("link", "%q is not a path in the volume", c.Path)
		}
	}
	for n, c := range changes {
		if err := changeOne(root, c); err != nil {
			return n, err
		}
	}
	return len(changes), nil
}

func changeOne(root *os.Root, c Change) error {
	if c.Action == "create_folder" {
		if err := free(root, c.Path); err != nil {
			return err
		}
		return makeFolders(root, c.Path)
	}
	switch info, problem, err := look(root, c.Path); {
	case err != nil:
		return err
	case problem == "link":
		return refuse("link", "The path contains a link")
	case info == nil:
		return refuse("missing", "There is no %s", c.Path)
	}
	switch c.Action {
	case "delete":
		return root.RemoveAll(c.Path)
	case "move":
		if err := free(root, c.To); err != nil {
			return err
		}
		return root.Rename(c.Path, c.To)
	}
	return fmt.Errorf("unknown change %q", c.Action)
}

// place moves a file that was sent, or a folder that was unzipped, to its name.
// Without a name, it only deletes that.
func place(root *os.Root, in Request) (err error) {
	if !Clean(in.From) || !strings.HasPrefix(in.From, Incoming) || strings.Contains(in.From, "/") {
		return refuse("missing", "%q is not a file that was sent", in.From)
	}
	defer func() {
		if err != nil || len(in.Paths) == 0 {
			_ = root.RemoveAll(in.From)
		}
	}()
	forgotten(root)
	if len(in.Paths) == 0 {
		return nil
	}
	p := in.Paths[0]
	if info, err := root.Lstat(in.From); err != nil {
		return err
	} else if info.IsDir() {
		if err := free(root, p); err != nil {
			return err
		}
		return root.Rename(in.From, p)
	}
	old, problem, err := look(root, p)
	switch {
	case err != nil:
		return err
	case problem == "link" || old != nil && old.Mode()&fs.ModeSymlink != 0:
		return refuse("link", "The path contains a link")
	case old != nil && !old.Mode().IsRegular():
		return refuse("exists", "%s exists already and is not a file", p)
	case old != nil && !in.Replace:
		return refuse("exists", "%s exists already", p)
	}
	if err := parents(root, p); err != nil {
		return err
	}
	mode, uid, gid := owner(old)
	if err := root.Lchown(in.From, uid, gid); err != nil {
		return err
	}
	if err := root.Chmod(in.From, mode); err != nil {
		return err
	}
	return root.Rename(in.From, p)
}

// forgotten deletes what an agent left behind that ended during an upload.
func forgotten(root *os.Root) {
	entries, _ := fs.ReadDir(root.FS(), ".")
	for _, e := range entries {
		if info, err := e.Info(); err == nil && strings.HasPrefix(e.Name(), Incoming) && time.Since(info.ModTime()) > 48*time.Hour {
			_ = root.RemoveAll(e.Name())
		}
	}
}
