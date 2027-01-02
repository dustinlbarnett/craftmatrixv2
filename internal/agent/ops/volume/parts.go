package volume

import (
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
)

// Take is one file or folder that comes back from a backup.
type Take struct {
	Path string `json:"path"` // in the backup
	To   string `json:"to"`   // in the volume
}

// partsFile lists what swapParts replaces. It is complete before the first file
// moves, so that undoing works from any point.
const partsFile = restoreDir + "/parts"

type part struct {
	Path string `json:"path"`
	Had  bool   `json:"had"` // the volume had something there
	Has  bool   `json:"has"` // and so has the backup
}

// Covers reports whether p is one of the paths. One that ends with a slash is a
// folder with everything in it.
func Covers(paths []string, p string) bool {
	return slices.ContainsFunc(paths, func(x string) bool { return x == p || strings.HasSuffix(x, "/") && strings.HasPrefix(p+"/", x) })
}

// taken returns where an entry of the archive goes, and which Take it is part of.
func taken(take []Take, name string) (to string, nth int) {
	for i, t := range take {
		if name == t.Path {
			return t.To, i
		}
		if rest, ok := strings.CutPrefix(name, t.Path+"/"); ok {
			return t.To + "/" + rest, i
		}
	}
	return "", -1
}

// swapParts puts what was unpacked in place of what is in use. A folder becomes
// as it was in the backup, except for the files in keep, which stay as they are.
func swapParts(root *os.Root, paths, keep []string) error {
	parts := []part{}
	for _, p := range paths {
		if err := parents(root, p); err != nil {
			return err
		}
		if err := splitPart(root, p, keep, &parts); err != nil {
			return err
		}
	}
	b, err := json.Marshal(parts)
	if err != nil {
		return err
	}
	if err := root.WriteFile(partsFile+"-new", b, 0o600); err != nil {
		return err
	}
	syscall.Sync()
	if err := root.Rename(partsFile+"-new", partsFile); err != nil {
		return err
	}
	syscall.Sync()
	for _, p := range parts {
		if p.Had {
			if err := root.MkdirAll(path.Dir(path.Join(oldDir, p.Path)), 0o700); err != nil {
				return err
			}
			if err := root.Rename(p.Path, path.Join(oldDir, p.Path)); err != nil {
				return err
			}
		}
		if p.Has {
			if err := makeFolders(root, path.Dir(p.Path)); err != nil {
				return err
			}
			if err := root.Rename(path.Join(newDir, p.Path), p.Path); err != nil {
				return err
			}
		}
	}
	syscall.Sync()
	return nil
}

// splitPart adds p to the parts. If a file in keep is inside, it adds what is
// around that instead.
func splitPart(root *os.Root, p string, keep []string, parts *[]part) error {
	if Covers(keep, p) {
		return nil
	}
	now, problem, err := look(root, p)
	if err != nil {
		return err
	}
	if problem == "link" {
		return refuse("link", "The path %s contains a link", p)
	}
	then, _, err := look(root, path.Join(newDir, p))
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(keep, func(k string) bool { return strings.HasPrefix(k, p+"/") }) {
		if now != nil || then != nil {
			*parts = append(*parts, part{p, now != nil, then != nil})
		}
		return nil
	}
	var names []string
	for dir, info := range map[string]fs.FileInfo{p: now, path.Join(newDir, p): then} {
		if info == nil {
			continue
		}
		if !info.IsDir() {
			return refuse("exists", "%s is a folder only in the backup or only on the server, and has files that the platform manages", p)
		}
		list, err := entries(root, dir)
		if err != nil {
			return err
		}
		for _, e := range list {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	for _, n := range slices.Compact(names) {
		if err := splitPart(root, p+"/"+n, keep, parts); err != nil {
			return err
		}
	}
	return nil
}

// unswapParts brings back what swapParts has replaced, from any point that it or
// unpack got to, and also after it was interrupted itself.
func unswapParts(root *os.Root) error {
	var parts []part
	b, err := root.ReadFile(partsFile)
	if err == nil {
		err = json.Unmarshal(b, &parts)
	}
	if err != nil && !gone(err) {
		return err
	}
	there := func(p string) (bool, error) {
		_, err := root.Lstat(p)
		if gone(err) {
			return false, nil
		}
		return err == nil, err
	}
	for _, p := range parts {
		if p.Had {
			moved, err := there(path.Join(oldDir, p.Path))
			if err != nil {
				return err
			}
			if !moved {
				continue // it was not replaced, or is back already
			}
			if err := root.RemoveAll(p.Path); err != nil {
				return err
			}
			if err := root.Rename(path.Join(oldDir, p.Path), p.Path); err != nil {
				return err
			}
			continue
		}
		waits, err := there(path.Join(newDir, p.Path))
		if err != nil {
			return err
		}
		if !waits {
			if err := root.RemoveAll(p.Path); err != nil {
				return err
			}
		}
	}
	syscall.Sync()
	return root.RemoveAll(restoreDir)
}
