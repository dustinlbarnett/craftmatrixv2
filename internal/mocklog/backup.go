package mocklog

import (
	"maps"
	"path"
	"slices"
	"strings"
	"time"
)

// born is when all files of the mocks were last changed.
var born = time.Now().UTC()

// SavedPlayers are the players in every backup of a Java server.
var SavedPlayers = []struct {
	UUID, Name string // without a name, nobody knows it any more
	Ago        time.Duration
}{
	{"069a79f4-44e9-4726-a5be-fca90e38aaf5", "Alex", 9 * time.Minute},
	{"853c80ef-3c37-49fd-aa49-938b674adae6", "Steve", 3 * time.Hour},
	{"61699b2e-d327-4a01-9f1e-0ea8c3f06bc6", "", 52 * time.Hour},
}

const playerData = "world/playerdata/"

// Saved returns the files as a backup has them. They are one world from before
// Minecraft 26.1.
func (f Files) Saved() Files {
	out := Files{}
	for p, v := range f {
		out[p] = map[string]string{"current": v["current"]}
	}
	for _, p := range SavedPlayers {
		out[playerData+p.UUID+".dat"] = map[string]string{"current": "\x1f\x8b inventory"}
		out["world/stats/"+p.UUID+".json"] = map[string]string{"current": "{}"}
	}
	return out
}

// Contents is the list that an agent has of a backup.
func (f Files) Contents() obj {
	files, names := []obj{}, []obj{}
	for _, p := range slices.Sorted(maps.Keys(f)) {
		e := obj{"path": strings.TrimSuffix(p, "/"), "type": "file", "size_bytes": len(f[p]["current"]), "modified_at": born.Format(time.RFC3339)}
		if strings.HasSuffix(p, "/") {
			e["type"] = "folder"
		}
		files = append(files, e)
	}
	for _, p := range SavedPlayers {
		if p.Name != "" {
			names = append(names, obj{"uuid": p.UUID, "name": p.Name})
		}
	}
	return obj{"files": files, "names": names, "level_name": "world"}
}

// SavedFolder lists one folder of a backup, where f is what the server has now.
func (f Files) SavedFolder(saved Files, dir, created string) (obj, Problem) {
	list, problem := saved.Folder(dir)
	if problem != "" {
		return nil, problem
	}
	items := []obj{}
	for _, e := range list["items"].([]obj) {
		p, size := path.Join(dir, e["name"].(string)), 0
		changed := e["modified_at"]
		for name, v := range saved {
			if name != p && !strings.HasPrefix(name, p+"/") {
				continue
			}
			size += len(v["current"])
			if now, ok := f[name]; !ok || now["current"] != v["current"] {
				changed = created
			}
		}
		items = append(items, obj{"name": e["name"], "type": e["type"], "size_bytes": size, "modified_at": changed, "world": p == "world" || strings.HasPrefix(p, "world/")})
	}
	return obj{"path": dir, "items": items, "truncated": false}, ""
}

// PutBack brings files or folders back. Each has a path, and where it goes.
func (f Files) PutBack(saved Files, takes map[string]string) Problem {
	for from := range takes {
		if !saved.Has(from) {
			return "not_found"
		}
		if !Allowed(from) {
			return "file_not_allowed"
		}
	}
	for from, to := range takes {
		for p := range f {
			if (p == to || strings.HasPrefix(p, to+"/")) && Allowed(p) {
				delete(f, p)
			}
		}
		for p, v := range saved {
			if rest, ok := strings.CutPrefix(p, from+"/"); ok {
				f[to+"/"+rest] = map[string]string{"current": v["current"]}
			} else if p == from {
				f[to] = map[string]string{"current": v["current"]}
			}
		}
	}
	return ""
}
