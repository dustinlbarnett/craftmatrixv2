package mocklog

import (
	"archive/zip"
	"io"
	"maps"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"
)

// Problem is why a mock refuses something in the file manager: not_found,
// file_exists, file_not_allowed or archive_invalid.
type Problem string

// kind is what a path is: file, folder or nothing.
func (f Files) kind(p string) string {
	if _, ok := f[p]; ok {
		return "file"
	}
	for name := range f {
		if p == "" || strings.HasPrefix(name, p+"/") {
			return "folder"
		}
	}
	return ""
}

// Has reports whether there is a file or folder.
func (f Files) Has(p string) bool { return f.kind(p) != "" }

// keep leaves an empty folder where the last file is about to go.
func (f Files) keep(p string) {
	if dir := path.Dir(p); dir != "." && !strings.HasSuffix(p, "/") {
		f[dir+"/"] = map[string]string{"current": ""}
	}
}

// Folder lists one folder.
func (f Files) Folder(dir string) (obj, Problem) {
	if dir != "" && f.kind(dir) != "folder" {
		return nil, "not_found"
	}
	names := map[string]bool{}
	for p := range f {
		if rest, ok := strings.CutPrefix(p, strings.TrimPrefix(dir+"/", "/")); ok && rest != "" {
			name, _, _ := strings.Cut(rest, "/")
			names[name] = true
		}
	}
	items := []obj{}
	for name := range names {
		p := path.Join(dir, name)
		access, by := Access(p)
		e := obj{"name": name, "type": f.kind(p), "size_bytes": nil, "modified_at": time.Now().UTC().Format(time.RFC3339), "access": access, "managed_by": by, "versions": others(f[p])}
		if e["type"] == "file" {
			e["size_bytes"] = len(f[p]["current"])
		}
		items = append(items, e)
	}
	slices.SortFunc(items, func(a, b obj) int { return strings.Compare(a["name"].(string), b["name"].(string)) })
	return obj{"path": dir, "items": items, "truncated": false}, ""
}

// Change makes the changes of a FileChanges.
func (f Files) Change(changes []any) Problem {
	for _, c := range changes {
		p, to := c.(obj)["path"].(string), ""
		if s, ok := c.(obj)["to"].(string); ok {
			to = s
		}
		action := c.(obj)["action"]
		if !Allowed(p) || action == "move" && (!Allowed(to) || strings.HasPrefix(to+"/", p+"/")) {
			return "file_not_allowed"
		}
		if action == "create_folder" {
			if f.kind(p) != "" {
				return "file_exists"
			}
			f[p+"/"] = map[string]string{"current": ""}
			continue
		}
		if f.kind(p) == "" {
			return "not_found"
		}
		if action == "move" && f.kind(to) != "" {
			return "file_exists"
		}
		f.keep(p)
		for name, v := range f {
			rest, inside := strings.CutPrefix(name, p+"/")
			if name != p && !inside {
				continue
			}
			delete(f, name)
			if action == "move" && inside {
				f[to+"/"+rest] = v
			} else if action == "move" {
				f[to] = v
			}
		}
	}
	return ""
}

// Unzip unpacks a .zip file into a new folder.
func (f Files) Unzip(p, to string) Problem {
	switch {
	case !Readable(p) || !Allowed(to):
		return "file_not_allowed"
	case f.kind(p) != "file":
		return "not_found"
	case f.kind(to) != "":
		return "file_exists"
	}
	text := f[p]["current"]
	z, err := zip.NewReader(strings.NewReader(text), int64(len(text)))
	if err != nil {
		return "archive_invalid"
	}
	out := Files{to + "/": {"current": ""}}
	for _, h := range z.File {
		name := to + "/" + h.Name
		if strings.HasSuffix(name, "/") {
			out[name] = map[string]string{"current": ""}
			continue
		}
		r, err := h.Open()
		if err != nil || !Allowed(name) {
			return "archive_invalid"
		}
		b, err := io.ReadAll(r)
		if err != nil {
			return "archive_invalid"
		}
		out[name] = map[string]string{"current": string(b)}
	}
	maps.Copy(f, out)
	return ""
}

// Put stores an uploaded file.
func (f Files) Put(p, content string, replace bool) Problem {
	switch kind := f.kind(p); {
	case !Allowed(p):
		return "file_not_allowed"
	case kind == "folder" || kind == "file" && !replace:
		return "file_exists"
	}
	f[p] = map[string]string{"current": content}
	return ""
}

// Get sends a file, or a folder as a .zip file.
func (f Files) Get(w http.ResponseWriter, p string) Problem {
	if p != "" && !Readable(p) {
		return "file_not_allowed"
	}
	switch f.kind(p) {
	case "file":
		w.Header().Set("Content-Type", "application/octet-stream")
		io.WriteString(w, f[p]["current"])
		return ""
	case "":
		return "not_found"
	}
	w.Header().Set("Content-Type", "application/zip")
	z := zip.NewWriter(w)
	for name, v := range f {
		if rest, ok := strings.CutPrefix(name, strings.TrimPrefix(p+"/", "/")); ok && rest != "" && Readable(strings.TrimSuffix(name, "/")) {
			if e, err := z.Create(strings.TrimPrefix(path.Base("/"+p)+"/"+rest, "//")); err == nil {
				io.WriteString(e, v["current"])
			}
		}
	}
	z.Close()
	return ""
}
