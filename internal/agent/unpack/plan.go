package unpack

import (
	"context"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
)

// Inspection is the contract's `inspection` of an upload.
type Inspection struct {
	Proxy         *ProxyInfo `json:"proxy"`
	UnpackedBytes int64      `json:"unpacked_bytes"`
	Worlds        []World    `json:"worlds"`
	Warnings      []string   `json:"warnings"`
}

// World is a folder with a level.dat. The path is relative to the server's
// directory, or to the archive if only a world was uploaded. "." is the archive itself.
type World struct {
	Path    string  `json:"path"`
	Edition string  `json:"edition"` // java or bedrock. Empty in uploads from before Bedrock worlds, which means java
	Version *string `json:"minecraft_version"`
}

// plan is what the inspection learned about where the files belong.
type plan struct {
	// Root is the directory that becomes the volume, "" for the whole archive.
	Root string `json:"root"`
	// Bukkit names the worlds whose Nether and End are in folders next to them.
	Bukkit map[string][]string `json:"bukkit,omitempty"`
	// Files at the top level that hold the secret of a proxy.
	SecretFile string `json:"secret_file,omitempty"`
	// HasProperties is false if the server has no server.properties.
	HasProperties bool `json:"has_properties"`
	// Moved lists per world the files that Paper 26.1 and newer keeps
	// elsewhere and that the other servers miss.
	Moved map[string][]string `json:"moved,omitempty"`
}

// levelInfo is what a level.dat says about its world.
type levelInfo struct {
	version *string
	bedrock bool
}

type finding struct {
	inspection Inspection
	plan       plan
	secret     string
}

const (
	maxText   = 1 << 20 // server.properties and velocity.toml
	maxSecret = 4 << 10
	maxWorlds = 100
)

// dimensions maps the folders next to a Bukkit world to the dimension inside.
var dimensions = []struct{ suffix, dir string }{{"_nether", "DIM-1"}, {"_the_end", "DIM1"}}

const overworldData = "dimensions/minecraft/overworld/data/minecraft/"

// movedFiles are listed in Paper's migration guide.
var movedFiles = []string{"game_rules.dat", "scheduled_events.dat", "wandering_trader.dat", "weather.dat", "world_gen_settings.dat"}

func inspect(ctx context.Context, src source, content string, lim limits) (*finding, error) {
	levels := map[string]levelInfo{} // by the folder of the level.dat
	unread := map[string]bool{}
	texts := map[string]string{} // server.properties or velocity.toml, by path
	want := map[string]string{"server": "server.properties", "proxy": "velocity.toml"}[content]
	running, inner := "", ""
	busy := map[string]bool{} // folders db that a program has locked

	all, total, err := walk(ctx, src, lim, true, func(e entry, body io.Reader) error {
		switch base := path.Base(e.name); {
		case e.dir:
		case base == "level.dat" && content != "proxy" && len(levels) < 10_000:
			edition, v, err := readLevel(body, e.size)
			dir := path.Dir(e.name)
			l := levelInfo{bedrock: edition == bedrock}
			if err != nil {
				unread[dir] = true
			} else if v != "" {
				l.version = &v
			}
			levels[dir] = l
		case base == "session.lock" && running == "":
			if isLocked(body) {
				running = e.name
			}
		case strings.HasSuffix(e.name, "db/LOCK"):
			if isLocked(body) {
				busy[path.Dir(e.name)] = true
			}
		case inner == "" && strings.HasSuffix(strings.ToLower(base), ".mcworld"):
			inner = e.name
		case base == want && strings.Count(e.name, "/") <= 4 && len(texts) < 100:
			if e.size > maxText {
				return invalid("%q is too large for a settings file", e.name)
			}
			b, err := io.ReadAll(body)
			if err != nil {
				return err
			}
			texts[e.name] = string(b)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	out := &finding{inspection: Inspection{UnpackedBytes: total, Worlds: []World{}, Warnings: []string{}}}
	warn := func(format string, a ...any) {
		if w := &out.inspection.Warnings; len(*w) < 50 {
			*w = append(*w, fmt.Sprintf(format, a...))
		}
	}
	broken := ""
	for dir, l := range levels {
		if !l.bedrock {
			continue
		}
		db := path.Join(dir, "db")
		if !has(all, db+"/CURRENT") {
			// The server would fill it with a new world, without a word.
			delete(levels, dir)
			broken = dir
			warn("The Bedrock world %q is left out, because its folder db is missing or incomplete.", short(dir))
		} else if busy[db] && running == "" {
			running = db
		}
	}
	if len(levels) == 0 && content != "proxy" {
		if broken != "" {
			return nil, invalid("The Bedrock world in this file is incomplete: its folder db is missing. Export the world from the game again")
		}
		if inner != "" {
			return nil, invalid("The world is in %q inside this archive. Unpack the archive, and import that file", short(inner))
		}
	}
	if running != "" {
		warn("%s is in use, so the old server still seems to run. Stop it before you import, otherwise the import fails.", running)
	}
	switch content {
	case "proxy":
		err = out.proxy(ctx, src, lim, texts, warn)
	case "server":
		err = out.server(all, levels, texts, warn)
	default:
		err = out.world(all, levels)
	}
	if err != nil {
		return nil, err
	}
	for _, w := range out.inspection.Worlds {
		full := path.Join(out.plan.Root, w.Path)
		if unread[full] {
			warn("The level.dat of world %q cannot be read, so its Minecraft version is unknown.", w.Path)
		}
		if w.Edition == java {
			out.plan.layout(all, w.Path, full)
		}
	}
	return out, nil
}

// shallowest returns the directory of the topmost file among the paths.
func shallowest(texts map[string]string, what string) (string, error) {
	best, depth, tie := "", -1, ""
	for p := range texts {
		switch d := strings.Count(p, "/"); {
		case depth < 0 || d < depth:
			best, depth, tie = p, d, ""
		case d == depth:
			tie = p
		}
	}
	if tie != "" {
		return "", invalid("There is more than one %s: %q and %q. Import one at a time", what, short(min(best, tie)), short(max(best, tie)))
	}
	return dirOf(best), nil
}

func dirOf(p string) string {
	if d := path.Dir(p); d != "." {
		return d
	}
	return ""
}

// under returns p relative to root.
func under(root, p string) (string, bool) {
	if root == "" {
		return p, true
	}
	return strings.CutPrefix(p, root+"/")
}

func (f *finding) proxy(ctx context.Context, src source, lim limits, texts map[string]string, warn func(string, ...any)) error {
	if len(texts) == 0 {
		return invalid("There is no velocity.toml, so this is not the directory of a Velocity proxy")
	}
	root, err := shallowest(texts, "proxy")
	if err != nil {
		return err
	}
	f.plan.Root = root
	info, secretFile, secret, warnings, err := readVelocity(texts[path.Join(root, "velocity.toml")])
	if err != nil {
		return err
	}
	for _, w := range warnings {
		warn("%s", w)
	}
	f.inspection.Proxy, f.secret = info, secret
	name, err := cleanName(secretFile)
	if err != nil || name == "" {
		// An absolute path, or one outside the proxy's directory.
		name = ""
	}
	f.plan.SecretFile = name
	if name != "" {
		// The name is known only now, so the archive is read once more.
		_, _, err := walk(ctx, src, lim, false, func(e entry, body io.Reader) error {
			if e.dir || e.name != path.Join(root, name) || e.size > maxSecret {
				return nil
			}
			b, err := io.ReadAll(body)
			f.secret = strings.NewReplacer("\r", "", "\n", "").Replace(string(b)) // as Velocity reads it
			return err
		})
		if err != nil {
			return err
		}
	}
	if info.ForwardingMode == "modern" && f.secret == "" {
		warn("The proxy uses modern forwarding, but its secret is not in the files. It gets a new one, so its servers must be switched over.")
	}
	return nil
}

func (f *finding) server(all names, levels map[string]levelInfo, texts map[string]string, warn func(string, ...any)) error {
	java := false
	for _, l := range levels {
		java = java || !l.bedrock
	}
	for dir, l := range levels {
		if l.bedrock && java {
			delete(levels, dir) // such as one that a plugin converts
		} else if l.bedrock {
			return invalid("These files have a Bedrock world. Start again and choose “A world”, which takes the world out of them")
		}
	}
	main := "world"
	if len(texts) > 0 {
		root, err := shallowest(texts, "server")
		if err != nil {
			return err
		}
		f.plan.Root, f.plan.HasProperties = root, true
		for _, p := range readProperties(texts[path.Join(root, "server.properties")]) {
			if p.key == "level-name" && p.value != "" {
				main = p.value
			}
		}
	} else {
		if len(levels) == 0 {
			return invalid("There is no server.properties and no world, so this is not a server's directory")
		}
		if _, ok := levels["."]; ok {
			return invalid("This is a single world. Import it as a world instead of a server")
		}
		top := map[string]string{}
		for d := range levels {
			if name, ok := strings.CutSuffix(d, "_nether"); !ok || !has(levels, name) {
				top[path.Join(path.Dir(d), "world")] = ""
			}
		}
		root, err := shallowest(top, "server")
		if err != nil {
			return err
		}
		f.plan.Root = root
		warn("There is no server.properties, so the server starts with default settings.")
	}

	if c, err := cleanName(main); err != nil || c == "" {
		warn("The server's world is at %q, outside its directory.", short(main))
		main = "world"
	} else {
		main = c
	}
	found := map[string]levelInfo{}
	outside := false
	for d, l := range levels {
		if rel, ok := under(f.plan.Root, d); !ok {
			outside = true
		} else if !strings.Contains(rel, "/") || rel == main {
			found[rel] = l
		}
	}
	if outside {
		warn("Files outside of %q are not imported.", f.plan.Root)
	}
	if _, ok := found["."]; ok && f.plan.Root == "" {
		delete(found, ".")
	}
	if err := f.list(found, main); err != nil {
		return err
	}
	if _, ok := found[main]; !ok {
		if len(f.inspection.Worlds) == 0 {
			warn("There is no world. The server creates a new one.")
		} else {
			warn("The server's own world %q is missing. %q is used unless you pick another one.", short(main), f.inspection.Worlds[0].Path)
		}
	}
	return nil
}

func has[V any](m map[string]V, k string) bool { _, ok := m[k]; return ok }

func (f *finding) world(all names, levels map[string]levelInfo) error {
	if len(levels) == 0 {
		return invalid("There is no world: no folder contains a level.dat")
	}
	return f.list(levels, "")
}

// list stores the worlds, the main one first. The folders for the Nether and
// the End belong to a world and are not worlds of their own.
func (f *finding) list(found map[string]levelInfo, main string) error {
	for p, l := range found {
		part, edition := false, java
		if l.bedrock {
			edition = bedrock
		}
		for _, d := range dimensions {
			if name, ok := strings.CutSuffix(p, d.suffix); ok && !l.bedrock && has(found, name) {
				part = true
			}
		}
		if !part {
			f.inspection.Worlds = append(f.inspection.Worlds, World{p, edition, l.version})
		}
	}
	if len(f.inspection.Worlds) > maxWorlds {
		return invalid("There are more than %d worlds", maxWorlds)
	}
	slices.SortFunc(f.inspection.Worlds, func(a, b World) int {
		if (a.Path == main) != (b.Path == main) {
			if a.Path == main {
				return -1
			}
			return 1
		}
		if d := strings.Count(a.Path, "/") - strings.Count(b.Path, "/"); d != 0 {
			return d
		}
		return strings.Compare(a.Path, b.Path)
	})
	return nil
}

// layout notes how the dimensions of a world are stored.
func (p *plan) layout(all names, name, full string) {
	for _, d := range dimensions {
		if name != "." && all[full+d.suffix+"/"+d.dir] {
			if p.Bukkit == nil {
				p.Bukkit = map[string][]string{}
			}
			p.Bukkit[name] = append(p.Bukkit[name], d.dir)
		}
	}
	for _, file := range movedFiles {
		from, to := path.Join(full, overworldData+file), path.Join(full, "data/minecraft", file)
		if has(all, from) && !has(all, to) {
			if p.Moved == nil {
				p.Moved = map[string][]string{}
			}
			p.Moved[name] = append(p.Moved[name], file)
		}
	}
}

// mapping decides where each file of an upload goes in the new volume.
type mapping struct {
	plan
	content string
	// from is the main world in the upload, and to its folder in the volume.
	from, to string
	bedrock  bool // the world is one of Bedrock
	vanilla  bool // the server keeps all dimensions inside the world's folder
}

// Old server files that the image downloads or creates again. A stale marker
// file would make it skip that.
func leaveOut(content, p string) bool {
	top, rest, nested := strings.Cut(p, "/")
	if !nested && strings.HasSuffix(strings.ToLower(top), ".jar") {
		return true
	}
	if content != "server" {
		return false
	}
	switch top {
	case "cache", "libraries", "versions", "eula.txt", "user_jvm_args.txt", ".rcon-cli.env", ".rcon-cli.yaml", ".install-formatted":
		return true
	}
	return !nested && rest == "" && strings.HasPrefix(top, ".") && strings.HasSuffix(top, "manifest.json")
}

// dest returns the place in the volume, or "" for a file that is left out.
func (m *mapping) dest(name string) string {
	p, ok := under(m.Root, name)
	if !ok || p == "" || path.Base(p) == "session.lock" || m.bedrock && strings.HasSuffix(p, "db/LOCK") {
		return ""
	}
	if m.content == "proxy" {
		if p == m.SecretFile || leaveOut(m.content, p) {
			return ""
		}
		return p
	}
	if m.from != "" {
		if d, ok := m.inWorld(p); ok {
			return d
		}
	}
	if m.content == "world" || leaveOut(m.content, p) {
		return ""
	}
	return p
}

// inWorld handles the files of the main world, including those next to it.
func (m *mapping) inWorld(p string) (string, bool) {
	rel, ok := p, m.from == "."
	if !ok {
		rel, ok = under(m.from, p)
	}
	if p == m.from {
		return m.to, true
	}
	if ok {
		if !m.vanilla {
			return m.to + "/" + rel, true
		}
		// The folder next to the world is the one that the old server used.
		if top, _, _ := strings.Cut(rel, "/"); slices.Contains(m.Bukkit[m.from], top) {
			return "", true
		}
		if file, ok := strings.CutPrefix(rel, overworldData); ok && slices.Contains(m.Moved[m.from], file) {
			return m.to + "/data/minecraft/" + file, true
		}
		return m.to + "/" + rel, true
	}
	for _, d := range dimensions {
		side := m.from + d.suffix
		if p != side && !strings.HasPrefix(p, side+"/") {
			continue
		}
		if !slices.Contains(m.Bukkit[m.from], d.dir) {
			// Not a dimension, just a similar name. A server keeps the folder.
			return "", m.content == "world"
		}
		if !m.vanilla {
			return m.to + d.suffix + p[len(side):], true
		}
		rest := strings.TrimPrefix(p[len(side):], "/")
		if rest == d.dir || strings.HasPrefix(rest, d.dir+"/") {
			return m.to + "/" + rest, true
		}
		return "", true
	}
	return "", false
}
