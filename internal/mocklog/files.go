package mocklog

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"slices"
	"strings"
	"time"
)

// Files holds the editable settings files of one mock instance: path, then
// version, then text.
type Files map[string]map[string]string

func NewFiles() Files {
	return Files{
		"config/paper-world-defaults.yml": {"current": "entities:\n  spawning:\n    per-player-mob-spawns: true\n"},
		"bukkit.yml":                      {"current": "settings:\n  allow-end: true\n"},
	}
}

func Sum(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:])
}

var managed = []string{"server.properties", "velocity.toml", "eula.txt", "whitelist.json", "ops.json", "banned-players.json", "banned-ips.json"}

func Allowed(p string) bool {
	return path.IsAbs("/"+p) && path.Clean(p) == p && !strings.HasPrefix(p, "..") && !strings.HasPrefix(p, "/") &&
		slices.Contains([]string{".yml", ".yaml", ".toml", ".json", ".properties", ".conf", ".cfg"}, path.Ext(p)) &&
		!slices.Contains(managed, p)
}

func (f Files) List() obj {
	items := []obj{}
	for p, v := range f {
		versions := []string{}
		for _, n := range []string{"current", "waiting", "previous", "failed"} {
			if _, ok := v[n]; ok {
				versions = append(versions, n)
			}
		}
		items = append(items, obj{"path": p, "size_bytes": len(v["current"]), "modified_at": time.Now().UTC().Format(time.RFC3339), "versions": versions})
	}
	slices.SortFunc(items, func(a, b obj) int { return strings.Compare(a["path"].(string), b["path"].(string)) })
	return obj{"items": items}
}

func (f Files) Read(p, version string) (obj, bool) {
	if version == "" {
		version = "current"
	}
	text, ok := f[p][version]
	return obj{"path": p, "version": version, "content": text, "sha256": Sum(text)}, ok
}

// Stage saves a text for the next start. It fails if the file changed since.
func (f Files) Stage(p, basedOn, text string) bool {
	v := f[p]
	base, waiting := v["waiting"]
	if !waiting {
		base = v["current"]
	}
	if basedOn != Sum(base) {
		return false
	}
	v["waiting"] = text
	delete(v, "failed")
	return true
}

func (f Files) Discard(p string) {
	delete(f[p], "waiting")
	delete(f[p], "failed")
}

func (f Files) Waiting() bool {
	for _, v := range f {
		if _, ok := v["waiting"]; ok {
			return true
		}
	}
	return false
}

// Started moves waiting texts into use, or marks them as failed.
func (f Files) Started(worked bool) {
	for _, v := range f {
		text, ok := v["waiting"]
		if !ok {
			continue
		}
		delete(v, "waiting")
		if worked {
			v["previous"], v["current"] = v["current"], text
		} else {
			v["failed"] = text
		}
	}
}

// Players holds the player lists of one mock instance.
type Players struct {
	Whitelist, Operators []string
	Bans                 []obj
}

func (p *Players) View() obj {
	return obj{"whitelist": append([]string{}, p.Whitelist...), "operators": append([]string{}, p.Operators...), "bans": append([]obj{}, p.Bans...)}
}

func with(list []string, name string, add bool) []string {
	list = slices.DeleteFunc(slices.Clone(list), func(n string) bool { return strings.EqualFold(n, name) })
	if add {
		list = append(list, name)
	}
	return list
}

func (p *Players) Apply(changes []any) {
	for _, c := range changes {
		in := c.(obj)
		name := in["name"].(string)
		switch a := in["action"].(string); a {
		case "whitelist_add", "whitelist_remove":
			p.Whitelist = with(p.Whitelist, name, a == "whitelist_add")
		case "operator_add", "operator_remove":
			p.Operators = with(p.Operators, name, a == "operator_add")
		case "ban", "unban":
			p.Bans = slices.DeleteFunc(slices.Clone(p.Bans), func(b obj) bool { return strings.EqualFold(b["name"].(string), name) })
			if a == "ban" {
				p.Bans = append(p.Bans, obj{"name": name, "reason": in["reason"]})
			}
		}
	}
}

// Strings turns a decoded JSON list into strings.
func Strings(v any) (out []string) {
	list, _ := v.([]any)
	for _, s := range list {
		out = append(out, s.(string))
	}
	return
}
