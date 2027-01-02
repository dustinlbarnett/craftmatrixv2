// Package volume reads and writes files in the data volume of an instance.
//
// The agent has no direct access to volumes: Docker's belong to root, and with
// rootless Podman the files belong to other user ids. So the agent mounts its
// own program and the volume into a short-lived container without network, and
// runs it there. Tool is the side inside that container, Client the side of the
// agent. This works the same on both engines, and for stopped servers.
package volume

import (
	"encoding/json"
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
	"unicode/utf8"
)

const (
	jobDir  = "/craftmatrix-job"
	dataDir = "/data"
	// ServerID is the user and group of the server in all images.
	ServerID = 1000

	// MaxText is the largest text file that is read or written.
	MaxText  = 1 << 20
	maxItems = 5000
)

// Request is one job for the tool. Paths are relative to the volume.
type Request struct {
	// read, texts, jars, apply, size, list, stat, change, place, unzip, archive, unpack, swap, unswap, clean,
	// swap_parts, unswap_parts, packs, experiments, map, unmap, own, update_pack or undo_pack
	Op     string   `json:"op"`
	Paths  []string `json:"paths,omitempty"` // for `swap`, the only folders that are replaced, all in the same folder
	Dir    string   `json:"dir,omitempty"`
	Skip   []string `json:"skip,omitempty"`
	Ext    []string `json:"ext,omitempty"`
	Writes []Write  `json:"writes,omitempty"`
	Delete []string `json:"delete,omitempty"`
	File   string   `json:"file,omitempty"` // the backup that archive writes and unpack reads
	// For `packs`: files to read from each folder in Folders. For
	// `experiments`: what to turn on.
	Names   []string `json:"names,omitempty"`
	Folders []string `json:"folders,omitempty"`
	// Only limits what archive takes from one folder.
	Only *Only `json:"only,omitempty"`

	Changes []Change `json:"changes,omitempty"` // for `change`
	// Replace lets `place` put the file sent with Client.Send, which is called
	// From, over one that exists.
	From    string `json:"from,omitempty"`
	Replace bool   `json:"replace,omitempty"`
	// Keep is how much of the disk `unzip` leaves free.
	Keep int64 `json:"keep,omitempty"`
	// Known is for `update_pack`: SHA-256 by path of what the old version
	// brought. Dir is then where edited files are kept, and File the folder of
	// the world.
	Known map[string]string `json:"known,omitempty"`
	// Take limits what `unpack` takes. `swap_parts` then replaces Paths, except
	// for what is in Skip.
	Take []Take `json:"take,omitempty"`
}

// Only lists the files of a folder that belong in a backup, with the size up
// to which they count. A running Bedrock server only adds to its files.
type Only struct {
	Dir   string           `json:"dir"`
	Sizes map[string]int64 `json:"sizes"` // by path in the volume
}

// Change is one step in the file manager.
type Change struct {
	Action string `json:"action"` // create_folder, move or delete
	Path   string `json:"path"`
	To     string `json:"to,omitempty"`
}

// Write is one new file: a text, or a file that was sent along under Blob.
type Write struct {
	Path string `json:"path"`
	Text string `json:"text,omitempty"`
	Blob string `json:"blob,omitempty"`
}

// File is one answer of `read`, `texts`, `jars`, `list` or `stat`.
type File struct {
	Path     string    `json:"path"`
	Text     string    `json:"text,omitempty"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	// Problem is "missing", "link", "large" or "binary" when Text is not filled in.
	Problem string `json:"problem,omitempty"`
	// Kind is set by `list` and `stat`: file, folder, link or other.
	Kind string `json:"kind,omitempty"`
}

type Response struct {
	Files     []File   `json:"files,omitempty"`
	Truncated bool     `json:"truncated,omitempty"` // `list` found more than maxItems
	Done      int      `json:"done,omitempty"`      // changes that `change` made, also if a later one failed
	Bytes     int64    `json:"bytes,omitempty"`
	Names     []string `json:"names,omitempty"` // experiments that are on
	Index     *Index   `json:"index,omitempty"` // of what `archive` wrote
	Error     string   `json:"error,omitempty"`
	Code      string   `json:"code,omitempty"` // of a Refusal
}

// Refusal is a request that the files in the volume do not allow.
type Refusal struct {
	Code    string // missing, link, exists, invalid or full
	Message string
}

func (r *Refusal) Error() string { return r.Message }

func refuse(code, format string, a ...any) error { return &Refusal{code, fmt.Sprintf(format, a...)} }

// Clean reports whether p is a plain relative path without "..".
func Clean(p string) bool {
	return p != "" && p != "." && path.Clean(p) == p && fs.ValidPath(p) && !strings.ContainsFunc(p, func(r rune) bool { return r < ' ' || r == 0x7f || r == '\\' })
}

// Tool runs one request from the job folder. It is the whole program inside
// the container.
func Tool() error {
	b, err := os.ReadFile(jobDir + "/request.json")
	if err != nil {
		return err
	}
	var in Request
	if err := json.Unmarshal(b, &in); err != nil {
		return err
	}
	if in.File != "" && in.Op != "update_pack" || in.Op == "unzip" {
		// Leave the processor to the servers. This covers all threads.
		_ = syscall.Setpriority(syscall.PRIO_PGRP, 0, 10)
	}
	out, err := Perform(dataDir, jobDir, in)
	if err != nil {
		out = Response{Done: out.Done, Error: err.Error()}
		if r := (*Refusal)(nil); errors.As(err, &r) {
			out.Code = r.Code
		}
	}
	if b, err = json.Marshal(out); err != nil {
		return err
	}
	return os.WriteFile(jobDir+"/response.json", b, 0o600)
}

// Perform does the work in the volume at dir. All access goes through os.Root,
// so not even a link that a plugin swaps in at the wrong moment leads outside.
func Perform(dir, job string, in Request) (out Response, err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return out, err
	}
	defer root.Close()
	for _, p := range slices.Concat(in.Paths, in.Delete) {
		if !Clean(p) {
			return out, fmt.Errorf("unsafe path %q", p)
		}
	}
	switch in.Op {
	case "read":
		for _, p := range in.Paths {
			f, err := read(root, p)
			if err != nil {
				return out, err
			}
			out.Files = append(out.Files, f)
		}
	case "texts":
		out.Files, err = texts(root, in)
	case "jars":
		out.Files, err = jars(root, in.Dir)
	case "apply":
		err = apply(root, job, in)
	case "size":
		err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // files come and go while a server runs
			}
			if i, err := d.Info(); err == nil && !d.IsDir() {
				if st, ok := i.Sys().(*syscall.Stat_t); ok {
					out.Bytes += st.Blocks * 512
				}
			}
			return nil
		})
	case "list":
		out, err = list(root, in.Dir)
	case "stat":
		for _, p := range in.Paths {
			info, problem, err := look(root, p)
			if err != nil {
				return out, err
			}
			f := File{Path: p, Problem: problem}
			if info != nil {
				f = describe(p, info)
			}
			out.Files = append(out.Files, f)
		}
	case "change":
		out.Done, err = change(root, in.Changes)
	case "place":
		err = place(root, in)
	case "unzip":
		err = unzip(root, in)
	case "archive":
		out.Bytes, out.Index, err = archive(root, in.File, in.Only)
	case "unpack":
		err = unpack(root, in.File, in.Take)
	case "swap":
		err = swap(root, in.Paths)
	case "unswap":
		err = unswap(root)
	case "swap_parts":
		err = swapParts(root, in.Paths, in.Skip)
	case "unswap_parts":
		err = unswapParts(root)
	case "clean":
		err = root.RemoveAll(restoreDir)
	case "packs":
		out, err = packs(root, in)
	case "experiments":
		out.Names, err = experiments(root, in.File, in.Names)
	case "map":
		err = prepareMap(root, job, in)
	case "unmap":
		err = removeMap(root, in)
	case "update_pack":
		out, err = updatePack(root, in)
	case "undo_pack":
		err = undoPack(root)
	case "own":
		// The Bedrock image runs the server as the owner of the volume.
		err = root.Chown(".", ServerID, ServerID)
	default:
		err = fmt.Errorf("unknown request %q", in.Op)
	}
	return out, err
}

// look describes what is at a path, which can itself be a link. The problem is
// "link" if a folder on the way is one, or "missing".
func look(root *os.Root, p string) (fs.FileInfo, string, error) {
	parts := strings.Split(p, "/")
	for i := range parts {
		info, err := root.Lstat(strings.Join(parts[:i+1], "/"))
		switch {
		case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
			return nil, "missing", nil
		case err != nil:
			return nil, "", err
		case i == len(parts)-1:
			return info, "", nil
		case info.Mode()&fs.ModeSymlink != 0:
			return nil, "link", nil
		}
	}
	return nil, "missing", nil
}

// find looks for a regular file and refuses links in any part of its path.
func find(root *os.Root, p string) (fs.FileInfo, string, error) {
	info, problem, err := look(root, p)
	switch {
	case err != nil || problem != "":
		return nil, problem, err
	case info.Mode()&fs.ModeSymlink != 0:
		return nil, "link", nil
	case !info.Mode().IsRegular():
		return nil, "missing", nil
	}
	return info, "", nil
}

func read(root *os.Root, p string) (File, error) {
	info, problem, err := find(root, p)
	if err != nil || problem != "" {
		return File{Path: p, Problem: problem}, err
	}
	out := File{Path: p, Size: info.Size(), Modified: info.ModTime().UTC()}
	if info.Size() > MaxText {
		out.Problem = "large"
		return out, nil
	}
	f, err := root.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return out, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, MaxText+1))
	switch {
	case err != nil:
		return out, err
	case len(b) > MaxText:
		out.Problem = "large"
	case !utf8.Valid(b) || slices.Contains(b, 0):
		out.Problem = "binary"
	default:
		out.Text = string(b)
	}
	return out, nil
}

// texts lists text files by their extension, leaving out the folders in Skip,
// hidden files and everything inside a world.
func texts(root *os.Root, in Request) (out []File, err error) {
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == "." {
			return nil
		}
		if d.IsDir() {
			_, world := root.Lstat(p + "/level.dat")
			if strings.HasPrefix(d.Name(), ".") || slices.Contains(in.Skip, p) || world == nil || strings.Count(p, "/") > 7 {
				return fs.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || strings.HasPrefix(d.Name(), ".") || info.Size() > MaxText || !Clean(p) ||
			!slices.Contains(in.Ext, strings.ToLower(path.Ext(p))) || slices.Contains(in.Skip, p) {
			return nil
		}
		out = append(out, File{Path: p, Size: info.Size(), Modified: info.ModTime().UTC()})
		if len(out) >= maxItems {
			return fs.SkipAll
		}
		return nil
	})
	return out, err
}

func jars(root *os.Root, dir string) (out []File, err error) {
	if !Clean(dir) {
		return nil, fmt.Errorf("unsafe path %q", dir)
	}
	list, err := fs.ReadDir(root.FS(), dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	for _, d := range list {
		info, err := d.Info()
		if err == nil && info.Mode().IsRegular() && (strings.HasSuffix(d.Name(), ".jar") || strings.HasSuffix(d.Name(), ".jar.disabled")) {
			out = append(out, File{Path: d.Name(), Size: info.Size(), Modified: info.ModTime().UTC()})
		}
	}
	return out, err
}

func apply(root *os.Root, job string, in Request) error {
	for _, w := range in.Writes {
		if !Clean(w.Path) || w.Blob != "" && (!Clean(w.Blob) || strings.Contains(w.Blob, "/")) {
			return fmt.Errorf("unsafe path %q", w.Path)
		}
	}
	for _, p := range in.Delete {
		if _, problem, err := find(root, p); err != nil {
			return err
		} else if problem == "missing" {
			continue
		} else if problem != "" {
			return fmt.Errorf("%s is a link, so it is not changed", p)
		}
		if err := root.Remove(p); err != nil {
			return err
		}
	}
	for _, w := range in.Writes {
		if err := write(root, job, w); err != nil {
			return fmt.Errorf("write %s: %w", w.Path, err)
		}
	}
	return nil
}

func write(root *os.Root, job string, w Write) error {
	info, problem, err := find(root, w.Path)
	if err != nil {
		return err
	}
	if problem == "link" {
		return errors.New("the path contains a link")
	}
	dir := path.Dir(w.Path)
	if err := makeFolders(root, dir); err != nil {
		return err
	}
	mode, uid, gid := owner(info)
	var src io.Reader = strings.NewReader(w.Text)
	if w.Blob != "" {
		f, err := os.Open(path.Join(job, w.Blob))
		if err != nil {
			return err
		}
		defer f.Close()
		src = f
	}
	tmp := path.Join(dir, ".craftmatrix-new")
	if err := root.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, src)
	err = errors.Join(err, f.Chown(uid, gid), f.Chmod(mode), f.Sync(), f.Close())
	if err == nil {
		err = root.Rename(tmp, w.Path)
	}
	if err != nil {
		root.Remove(tmp)
	}
	return err
}

// makeFolders creates what is missing of a folder. New ones belong to the
// server, or it could not write next to our file.
func makeFolders(root *os.Root, dir string) error {
	if dir == "." {
		return nil
	}
	parts := strings.Split(dir, "/")
	for i := range parts {
		d := strings.Join(parts[:i+1], "/")
		switch err := root.Mkdir(d, 0o755); {
		case err == nil:
			if err := root.Lchown(d, ServerID, ServerID); err != nil {
				return err
			}
		case !errors.Is(err, fs.ErrExist):
			return err
		}
	}
	return nil
}

// owner returns the mode and owner for a file that replaces old, which can be nil.
func owner(old fs.FileInfo) (mode fs.FileMode, uid, gid int) {
	mode, uid, gid = 0o640, ServerID, ServerID
	if old != nil {
		mode = old.Mode().Perm()
		if st, ok := old.Sys().(*syscall.Stat_t); ok {
			uid, gid = int(st.Uid), int(st.Gid)
		}
	}
	return mode, uid, gid
}
