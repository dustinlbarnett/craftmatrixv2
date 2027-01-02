package volume

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
)

// PackList is the file in which a volume remembers what its modpack brought, as
// SHA-256 by path. An update can then tell what somebody has changed since.
// Backups have it too, as it belongs to the files.
const PackList = ".craftmatrix-pack.json"

const (
	beforePack  = restoreDir + "/before"    // files that an update has moved aside
	packJournal = restoreDir + "/pack.json" // what it does, written before the first change
	maxPackList = 64 << 20
)

// journal is everything that is needed to undo an update, from any point.
type journal struct {
	Moved []string `json:"moved"` // to beforePack
	Added []string `json:"added"` // were not there before
	Kept  string   `json:"kept"`  // folder with copies of what somebody had changed
}

// inWorld reports whether a file of a pack belongs to the world. After the first
// start, that is the world of the players. Only two folders in it are still the pack's.
func inWorld(level, p string) bool {
	rest, ok := strings.CutPrefix(p, level+"/")
	return ok && !strings.HasPrefix(rest, "datapacks/") && !strings.HasPrefix(rest, "serverconfig/")
}

func sum(root *os.Root, p string) (string, error) {
	f, err := root.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), err
}

func readPackList(root *os.Root) (map[string]string, error) {
	f, err := root.OpenFile(PackList, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if gone(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]string{}
	return out, json.NewDecoder(io.LimitReader(f, maxPackList)).Decode(&out)
}

// updatePack replaces the files of a modpack by those of another version, which
// wait in newDir. What the new version did not change stays as it is, also if
// somebody has edited or deleted it. An edited file that has to make way is
// kept in the folder in.Dir. in.Known takes the place of a missing PackList.
func updatePack(root *os.Root, in Request) (out Response, err error) {
	if !Clean(in.Dir) || !Clean(in.File) {
		return out, errors.New("unsafe path")
	}
	old, err := readPackList(root)
	if err != nil {
		return out, err
	}
	if old == nil {
		old = in.Known
	}
	files := map[string]string{}
	err = fs.WalkDir(root.FS(), newDir, func(p string, d fs.DirEntry, err error) error {
		if gone(err) && p == newDir {
			return nil // a pack without files
		}
		if err != nil || d.IsDir() {
			return err
		}
		files[strings.TrimPrefix(p, newDir+"/")], err = sum(root, p)
		return err
	})
	if err != nil {
		return out, err
	}

	var place, edited []string
	j := journal{Kept: in.Dir}
	// now returns the hash of a file, or false if something that is no file is there.
	now := func(p string) (hash string, ok bool, err error) {
		info, problem, err := look(root, p)
		if err != nil || problem == "missing" {
			return "", err == nil, err
		}
		if problem != "" || !info.Mode().IsRegular() {
			return "", false, nil
		}
		hash, err = sum(root, p)
		return hash, true, err
	}
	aside := func(p, have string) {
		j.Moved = append(j.Moved, p)
		if have != old[p] {
			edited = append(edited, p)
			j.Added = append(j.Added, in.Dir+"/"+p)
		}
	}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		if !Clean(p) || inWorld(in.File, p) {
			continue
		}
		have, ok, err := now(p)
		if err != nil {
			return out, err
		}
		if !ok || have == files[p] || old[p] == files[p] {
			continue
		}
		place = append(place, p)
		if have == "" {
			j.Added = append(j.Added, p)
		} else {
			aside(p, have)
		}
	}
	for _, p := range slices.Sorted(maps.Keys(old)) {
		if _, stays := files[p]; stays || !Clean(p) || Aside(p) || inWorld(in.File, p) {
			continue
		}
		have, ok, err := now(p)
		if err != nil {
			return out, err
		}
		if ok && have != "" {
			aside(p, have)
		}
	}
	out.Done = len(place) + len(j.Moved)
	for _, p := range place {
		if slices.Contains(j.Moved, p) {
			out.Done-- // replaced, which is one change
		}
	}
	if _, problem, err := look(root, PackList); err != nil {
		return out, err
	} else if problem == "missing" {
		j.Added = append(j.Added, PackList)
	} else {
		j.Moved = append(j.Moved, PackList)
	}

	note, err := json.Marshal(j)
	if err != nil {
		return out, err
	}
	if err := makeFolders(root, restoreDir); err != nil {
		return out, err
	}
	if err := root.WriteFile(packJournal, note, 0o600); err != nil {
		return out, err
	}
	syscall.Sync()
	for _, p := range edited {
		to := in.Dir + "/" + p
		if err := makeFolders(root, path.Dir(to)); err != nil {
			return out, err
		}
		if err := root.Link(p, to); err != nil {
			return out, err
		}
		out.Files = append(out.Files, File{Path: to})
	}
	for _, p := range j.Moved {
		if err := errors.Join(makeFolders(root, path.Dir(beforePack+"/"+p)), root.Rename(p, beforePack+"/"+p)); err != nil {
			return out, err
		}
	}
	for _, p := range place {
		if err := errors.Join(makeFolders(root, path.Dir(p)), root.Rename(newDir+"/"+p, p)); err != nil {
			return out, err
		}
	}
	list, err := json.Marshal(files)
	if err == nil {
		err = root.WriteFile(PackList, list, 0o600)
	}
	syscall.Sync()
	return out, err
}

// undoPack brings the files from before an update back, from any point that it
// or this got to.
func undoPack(root *os.Root) error {
	b, err := root.ReadFile(packJournal)
	if gone(err) {
		return root.RemoveAll(restoreDir) // nothing was changed yet
	}
	if err != nil {
		return err
	}
	var j journal
	if err := json.Unmarshal(b, &j); err != nil {
		// It was cut off while it was written, and the first change comes after that.
		return root.RemoveAll(restoreDir)
	}
	for _, p := range j.Added {
		if err := root.Remove(p); err != nil && !gone(err) {
			return err
		}
	}
	for _, p := range j.Moved {
		if err := root.Rename(beforePack+"/"+p, p); err != nil && !gone(err) {
			return err
		}
	}
	if err := root.RemoveAll(j.Kept); err != nil {
		return err
	}
	syscall.Sync()
	return root.RemoveAll(restoreDir)
}
