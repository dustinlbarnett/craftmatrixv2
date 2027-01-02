package mocklog

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Files holds the files of one mock instance: path, then version, then
// content. An empty folder is a path that ends with a slash.
type Files map[string]map[string]string

func NewFiles() Files {
	f := Files{}
	for p, text := range map[string]string{
		"config/paper-world-defaults.yml": "entities:\n  spawning:\n    per-player-mob-spawns: true\n",
		"bukkit.yml":                      "settings:\n  allow-end: true\n",
		"server.properties":               "motd=Welcome\nmax-players=20\nrcon.password=<managed by CraftMatrix>\n",
		"eula.txt":                        "eula=true\n",
		"whitelist.json":                  "[]\n",
		"forwarding.secret":               "secret",
		"plugins/Demo/config.yml":         "greeting: Hello\nworlds:\n  - world\n",
		"plugins/Demo/scripts/hello.sk":   "on join:\n    send \"Hello\" to player\n",
		"plugins/Demo.jar":                "PK\x03\x04\x00\xff demo",
		"logs/latest.log":                 "[12:00:00] [Server thread/INFO]: Done (4.2s)! For help, type \"help\"\n",
		"world/level.dat":                 "\x1f\x8b\x08\x00\xff level",
		"world/region/r.0.0.mca":          strings.Repeat("\x00\xff", 4096),
		"world/datapacks/":                "",
	} {
		f[p] = map[string]string{"current": text}
	}
	return f
}

func Sum(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:])
}

var managed = map[string]string{"server.properties": "settings", "velocity.toml": "proxy", "eula.txt": "platform", "whitelist.json": "players",
	"ops.json": "players", "banned-players.json": "players", "banned-ips.json": "players"}

// Access returns what may be done with a path, and what manages it.
func Access(p string) (string, any) {
	switch {
	case p == "" || path.Clean("/"+p) != "/"+p || p == "forwarding.secret":
		return "none", "platform"
	case managed[p] != "":
		return "read", managed[p]
	case strings.HasPrefix(p, ".") && !strings.Contains(p, "/"):
		return "read", "platform"
	}
	return "full", nil
}

// Allowed reports whether an Admin may change a file.
func Allowed(p string) bool { a, _ := Access(p); return a == "full" }

// Readable reports whether an Admin may read a file.
func Readable(p string) bool { a, _ := Access(p); return a != "none" }

func listed(p string) bool {
	return Allowed(p) && slices.Contains([]string{".yml", ".yaml", ".toml", ".json", ".properties", ".conf", ".cfg", ".txt"}, path.Ext(p))
}

func (f Files) List() obj {
	items := []obj{}
	for p, v := range f {
		if listed(p) {
			items = append(items, obj{"path": p, "size_bytes": len(v["current"]), "modified_at": time.Now().UTC().Format(time.RFC3339), "versions": append([]string{"current"}, others(v)...)})
		}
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

// others names the versions besides the current one.
func others(v map[string]string) []string {
	out := []string{}
	for _, n := range []string{"failed", "previous", "waiting"} {
		if _, ok := v[n]; ok {
			out = append(out, n)
		}
	}
	return out
}

// Text reports whether a file is one that an editor can open.
func (f Files) Text(p string) bool {
	return utf8.ValidString(f[p]["current"]) && !strings.Contains(f[p]["current"], "\x00")
}

// Save writes a text at once. It fails if the file changed since.
func (f Files) Save(p, basedOn, text string) bool {
	if !f.Stage(p, basedOn, text) {
		return false
	}
	f[p] = map[string]string{"previous": f[p]["current"], "current": text}
	return true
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
	Online               []string
}

// OnlineView is who plays now.
func (p *Players) OnlineView() obj {
	return obj{"online": len(p.Online), "names": append([]string{}, p.Online...)}
}

// Kick reports whether the player was online.
func (p *Players) Kick(name string) bool {
	before := len(p.Online)
	p.Online = with(p.Online, name, false)
	return len(p.Online) < before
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
				p.Kick(name)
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
