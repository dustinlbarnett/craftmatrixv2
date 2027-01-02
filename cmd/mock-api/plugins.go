package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"craftmatrix/internal/plugins/categories"
	"craftmatrix/internal/worldmap"
	"craftmatrix/lobby"
	"craftmatrix/protect"
)

const mockBadKey = "bad-key" // the mock refuses this key and accepts any other

// project is one entry in the mock catalog. Real sources have their own ids.
type project struct {
	source, id, name, summary string
	software                  []string
	needs                     string // id of a required project
	manual                    bool
	category                  string
	downloads                 int
}

var catalog = []project{
	{"hangar", "ViaVersion/ViaVersion", "ViaVersion", "Lets newer clients join older servers", []string{"paper", "velocity"}, "", false, "gameplay", 9000},
	{"hangar", "ViaVersion/ViaBackwards", "ViaBackwards", "Lets older clients join newer servers", []string{"paper", "velocity"}, "ViaVersion/ViaVersion", false, "gameplay", 8000},
	{"hangar", "mock/ExternalOnly", "ExternalOnly", "Hosted on the author's own site", []string{"paper"}, "", true, "chat-and-social", 300},
	{"modrinth", "mock-luckperms", "LuckPerms", "Permissions", []string{"paper", "fabric", "forge", "neoforge", "velocity"}, "", false, "admin-tools", 20000},
	{"modrinth", "mock-lithium", "Lithium", "Server performance", []string{"fabric"}, "", false, "performance", 15000},
	{"curseforge", "100001", "WorldEdit", "Edits many blocks at once", []string{"paper", "fabric", "forge", "neoforge"}, "", false, "world-management", 30000},
	{"curseforge", "100002", "NoThirdParty", "The author does not allow other tools to distribute it", []string{"paper"}, "", true, "economy", 500},
	{"modrinth", "mock-voice", "Voices Nearby", "Talk to players who are close", []string{"fabric", "forge", "neoforge"}, "", false, "social", 12000},
	{"modrinth", "mock-machines", "Mighty Machines", "Belts, gears and engines", []string{"fabric", "forge", "neoforge"}, "", false, "technology", 11000},
	{"modrinth", "mock-veinminer", "VeinMiner", "Mines a whole vein of ore at once", []string{dataPack}, "", false, "game-mechanics", 9000},
	{"modrinth", "mock-terralith", "Terralith", "New landscapes made of vanilla blocks", []string{dataPack}, "", false, "world-generation", 8000},
	{"modrinth", "mock-villages", "Better Villages", "Larger villages", []string{dataPack}, "mock-terralith", false, "world-generation", 700},
	{"modrinth", "mock-fresh", "Fresh Animations", "Livelier creatures", []string{resourcePack}, "", false, "entities", 9500},
	{"modrinth", "mock-leaves", "Better Leaves", "Bushier leaves", []string{resourcePack}, "", false, "blocks", 4000},
	{"curseforge", "100003", "Faithful 32x", "Vanilla with twice the detail", []string{resourcePack}, "", false, "32x", 20000},
	{"modrinth", "mock-complementary", "Complementary", "Soft light that keeps the look of the game", []string{"shader"}, "", false, "bloom", 25000},
	{"modrinth", "mock-potato", "Potato Light", "Shadows and little else, for old computers", []string{"shader"}, "", false, "very-little", 3000},
	{"curseforge", "100004", "Better Recipes", "Scripts that make recipes harder", []string{"customization"}, "", false, "recipes", 1200},
	{"curseforge", "100005", "Heroes of the Block", "New suits for a mod about heroes", []string{"mod_addon"}, "", false, "scenarios", 2200},
	{"curseforge", "100006", "Lost Temple", "A map with puzzles for four", []string{"bedrock_world"}, "", false, "puzzle", 5100},
	{"curseforge", "100007", "Plain Blocks", "Calm colors at 16x", []string{"bedrock_resource_pack"}, "", false, "simplistic", 6100},
	{"curseforge", "100008", "Quick Commands", "Short commands for operators", []string{"bedrock_script"}, "", false, "utility", 700},
	{"curseforge", "100009", "Knights", "Ten skins with armor", []string{"bedrock_skin"}, "", false, "skin-packs", 4300},
}

// setups are what players need for some of these.
var setups = map[string]obj{
	"LuckPerms": {"needs": "nothing", "loaders": []string{}}, "Lithium": {"needs": "nothing", "loaders": []string{}},
	"Voices Nearby": {"needs": "optional", "loaders": []string{"Fabric", "Forge", "NeoForge"}}, "Mighty Machines": {"needs": "required", "loaders": []string{"Fabric", "Forge", "NeoForge"}},
	"Complementary": {"needs": "required", "loaders": []string{"Iris", "OptiFine"}},
	"Cobble Valley": {"needs": "required", "loaders": []string{"Fabric"}}, "Hundred Nights": {"needs": "required", "loaders": []string{"Forge"}}, "Gearworks": {"needs": "required", "loaders": []string{"NeoForge"}}, "Quiet Hours": {"needs": "nothing", "loaders": []string{}},
	"Pebble Bay": {"needs": "required", "loaders": []string{"Fabric"}}, "Nightfall Online": {"needs": "required", "loaders": []string{"Forge"}},
}

func playerSetup(kind, name string) obj {
	if s := setups[name]; s != nil {
		return s
	}
	needs := map[string]string{"mod": "unknown", "modpack": "required", "server": "required", "shader": "required", "customization": "required", "mod_addon": "required"}[kind]
	return obj{"needs": cmp.Or(needs, "nothing"), "loaders": []string{}}
}

// wantedPlayers reports whether a project is what a search asks for.
func wantedPlayers(q *req, kind, name string) bool {
	wanted, needs := q.URL.Query().Get("players"), playerSetup(kind, name)["needs"]
	return wanted == "" || (wanted == "nothing") == (needs == "nothing" || needs == "optional")
}

func (m *mock) seedPlugins() {
	for _, s := range []string{"hangar", "modrinth", "curseforge"} {
		m.add("sources", obj{"id": s, "source": s, "enabled": true, "needs_key": s == "curseforge", "key_set": false})
	}
}

func (p project) url() string { return "https://example.invalid/" + p.source + "/" + p.id }

// picture leaves one project without a picture.
func (p project) picture() any {
	if p.name == "ExternalOnly" {
		return nil
	}
	return "/api/v1/plugin-pictures?" + url.Values{"address": {p.url() + ".png"}}.Encode()
}

// pluginPicture draws a square in a color made from the address.
func (m *mock) pluginPicture(w http.ResponseWriter, r *http.Request) {
	c := sha256.Sum256([]byte(r.URL.Query().Get("address")))
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{c[0], c[1], c[2], 255}), image.Point{}, draw.Src)
	w.Header().Set("Content-Type", "image/png")
	png.Encode(w, img)
}

func (p project) file(version string) string {
	if slices.Contains(p.software, dataPack) || slices.Contains(p.software, resourcePack) {
		return strings.ReplaceAll(p.name, " ", "-") + "-" + version + ".zip"
	}
	return p.name + "-" + version + ".jar"
}

func sourceView(o obj) obj {
	return obj{"source": o["source"], "enabled": o["enabled"], "needs_key": o["needs_key"], "key_set": o["key_set"]}
}

func keyMissing(o obj) bool { return o["needs_key"] == true && o["key_set"] != true }

func (m *mock) usable(source string) {
	o := m.find("sources", source)
	if o["enabled"] != true {
		stop(409, "source_unavailable", "This source is turned off")
	}
	if keyMissing(o) {
		stop(409, "source_key_missing", "This source needs an API key")
	}
}

func (m *mock) lookup(source, id any) project {
	m.usable(source.(string))
	p, ok := inCatalog(source, id)
	if !ok {
		stop(404, "not_found", "No such project")
	}
	return p
}

func has(list []obj, source, id string) bool {
	return slices.ContainsFunc(list, func(o obj) bool { return o["source"] == source && o["project_id"] == id })
}

// wantedCategory refuses an unknown category. Its zero value stands for all.
func wantedCategory(kind, id string) categories.Category {
	c, ok := categories.Find(kind, id)
	if !ok && id != "" {
		stop(400, "invalid_request", "There is no such category here")
	}
	return c
}

func (m *mock) pluginHandlers(h map[string]handlerFunc) {
	installed := func(inst obj) []obj {
		if v, ok := inst["volume_id"].(string); ok {
			return m.plugins[v]
		}
		return nil
	}
	h["listPluginSources"] = func(*req) any {
		items := []obj{}
		for _, o := range m.t["sources"] {
			items = append(items, sourceView(o))
		}
		return obj{"items": items}
	}
	h["updatePluginSource"] = func(q *req) any {
		o := m.find("sources", q.PathValue("source"))
		if key := q.in["api_key"]; key != nil {
			if o["needs_key"] != true {
				stop(400, "invalid_request", "This source needs no key")
			}
			if key == mockBadKey {
				stop(409, "source_key_rejected", "The source refused this key")
			}
			o["key_set"] = true
		}
		o["enabled"] = q.in["enabled"]
		m.audit("user", q.user, q.op, "plugin_source", o, "succeeded")
		return sourceView(o)
	}
	h["listInstancePlugins"] = func(q *req) any {
		inst := m.find("instances", q.id())
		view := func(list []obj) []obj {
			items := []obj{}
			for _, p := range list {
				v := merge(obj{"update": nil, "from_modpack": false, "required_by": requiredBy(list, p)}, p)
				if p["version_id"] == "1.0.0" {
					v["update"] = obj{"version_id": "1.1.0", "version_name": "1.1.0"}
				}
				items = append(items, v)
			}
			return items
		}
		kind := "plugin"
		if runsMods(inst) {
			kind = "mod"
		}
		out := obj{"kind": kind, "modpack": nil, "items": view(installed(inst)), "staged": nil, "other_files": []string{}}
		if p := m.modpacks[inst["volume_id"].(string)]; p != nil {
			out["modpack"] = p
		}
		if s := m.staged[inst["volume_id"].(string)]; s != nil {
			out["staged"] = obj{"state": s["state"], "error": s["error"], "items": view(s["items"].([]obj))}
		}
		return out
	}
	search := func(q *req, kind string, runs []string, have []obj) any {
		items := []obj{}
		query, only := strings.ToLower(q.URL.Query().Get("q")), q.URL.Query().Get("source")
		category, sort := q.URL.Query().Get("category"), q.URL.Query().Get("sort")
		if only != "" {
			m.usable(only)
		}
		wanted := wantedCategory(kind, category)
		unavailable := []obj{}
		for _, o := range m.t["sources"] {
			if only == "" && o["enabled"] == true && keyMissing(o) {
				unavailable = append(unavailable, obj{"source": o["source"], "reason": "key_missing"})
			} else if (only == "" && o["enabled"] == true && (o["source"] != "hangar" || kind == "plugin") || only == o["source"]) && category != "" && !slices.Contains(wanted.Sources(), o["source"].(string)) {
				unavailable = append(unavailable, obj{"source": o["source"], "reason": "no_category"})
			}
		}
		for i, p := range catalog {
			src := m.find("sources", p.source)
			if category != "" && category != p.category || !wantedPlayers(q, kind, p.name) {
				continue
			}
			if only != "" && only != p.source || src["enabled"] != true || keyMissing(src) ||
				!slices.ContainsFunc(p.software, func(s string) bool { return slices.Contains(runs, s) }) || !strings.Contains(strings.ToLower(p.name+" "+p.summary), query) {
				continue
			}
			items = append(items, obj{"source": p.source, "project_id": p.id, "name": p.name, "summary": p.summary, "url": p.url(), "picture_url": p.picture(), "players": playerSetup(kind, p.name),
				"downloads": p.downloads, "updated_at": time.Now().UTC().AddDate(0, 0, -i), "installed": has(have, p.source, p.id)})
		}
		// The catalog already has the last updated first.
		if sort == "downloads" || query == "" && sort != "updated" {
			slices.SortStableFunc(items, func(a, b obj) int { return b["downloads"].(int) - a["downloads"].(int) })
		}
		return obj{"items": items, "next_cursor": nil, "unavailable": unavailable}
	}
	h["listProjectCategories"] = func(q *req) any {
		kind, items := q.URL.Query().Get("kind"), []obj{}
		orNil := func(s string) any {
			if s == "" {
				return nil
			}
			return s
		}
		for _, c := range categories.Of(kind) {
			items = append(items, obj{"id": c.ID, "name": c.Name, "group": orNil(c.Group), "sources": c.Sources(), "curseforge_url": orNil(c.CurseForgeURL(kind)), "mcpedl_url": orNil(c.MCPEDLURL(kind))})
		}
		return obj{"items": items}
	}
	h["searchPlugins"] = func(q *req) any {
		inst := m.find("instances", q.id())
		if kind := q.URL.Query().Get("content"); kind != "" {
			return search(q, kind, []string{kind}, m.packsOf(inst, kind))
		}
		kind := "plugin"
		if runsMods(inst) {
			kind = "mod"
		}
		return search(q, kind, []string{inst["software"].(string)}, installed(inst))
	}
	h["browseProjects"] = func(q *req) any {
		v := q.URL.Query()
		kind, only := v.Get("kind"), v.Get("software")
		runs := map[string][]string{"plugin": {"paper", "velocity"}, "mod": {"fabric", "forge", "neoforge"}}[kind]
		if only != "" {
			if !slices.Contains(runs, only) {
				stop(400, "invalid_request", "This software does not run what you are looking for")
			}
			return search(q, kind, []string{only}, nil)
		}
		if runs == nil {
			runs = []string{kind}
		}
		return search(q, kind, runs, nil)
	}
	h["listPluginVersions"] = func(q *req) any {
		inst, p := m.find("instances", q.id()), m.lookup(q.URL.Query().Get("source"), q.URL.Query().Get("project_id"))
		items, software, have := []obj{}, inst["software"].(string), installed(inst)
		if kind := q.URL.Query().Get("content"); kind != "" {
			software, have = kind, m.packsOf(inst, kind)
		}
		if slices.Contains(p.software, software) {
			for _, v := range []string{"1.1.0", "1.0.0"} {
				deps := []obj{}
				if p.needs != "" {
					d := m.lookup(p.source, p.needs)
					deps = append(deps, obj{"source": d.source, "project_id": d.id, "name": d.name, "required": true, "installed": has(have, d.source, d.id)})
				}
				var manual any
				if p.manual {
					manual = p.url()
				}
				items = append(items, obj{"version_id": v, "name": v, "channel": "release", "published_at": now(), "size_bytes": 1 << 20,
					"manual_url": manual, "dependencies": deps})
			}
		}
		return obj{"items": items}
	}
	h["getPluginPicture"] = func(*req) any { return nil } // see pluginPicture
	h["uploadPluginFile"] = func(q *req) any {
		h := sha256.New()
		n, _ := io.Copy(h, io.LimitReader(q.Body, 100<<20+1))
		if n > 100<<20 {
			stop(413, "too_large", "The file is over 100 MB")
		}
		name, sum := q.URL.Query().Get("file_name"), hex.EncodeToString(h.Sum(nil))
		m.uploads[name+sum] = true
		return obj{"project_id": name, "version_id": sum, "size_bytes": n}
	}
	h["discardPluginChanges"] = func(q *req) any {
		inst := m.find("instances", q.id())
		vol := inst["volume_id"].(string)
		if m.staged[vol] == nil {
			stop(409, "wrong_state", "There is no staged change")
		}
		return m.single(q, "sync_plugins", inst, func() { delete(m.staged, vol) })
	}
	h["changePlugins"] = func(q *req) any {
		inst := m.find("instances", q.id())
		m.available(inst)
		vol := inst["volume_id"].(string)
		next := slices.Clone(installed(inst))
		if s := m.staged[vol]; s != nil && s["state"] == "staged" {
			next = slices.Clone(s["items"].([]obj))
		}
		for _, c := range q.in["changes"].([]any) {
			if c := c.(obj); c["action"] == "install" && c["source"] == lobby.Source && c["project_id"] == worldmap.Project {
				stop(409, "wrong_state", "Turn the map on under Map instead")
			}
			next = m.change(inst, next, c.(obj))
		}
		for _, o := range next {
			if p, ok := inCatalog(o["source"], o["project_id"]); ok && p.needs != "" && !has(next, p.source, p.needs) {
				stop(409, "missing_dependency", p.name+" needs "+p.needs)
			}
		}
		return m.changeTo(q, inst, next)
	}
}

// changeTo brings a new list of plugins into use.
func (m *mock) changeTo(q *req, inst obj, next []obj) obj {
	more := []string{}
	if inst["state"] == "stopped" {
		more = []string{"write_plugins"}
	} else if q.in["restart"] == true {
		more = []string{"warn_players", "save_world", "stop", "write_plugins", "start", "health_check"}
	}
	m.staged[inst["volume_id"].(string)] = obj{"state": "staged", "error": nil, "items": next}
	j := m.single(q, "sync_plugins", inst, nil)
	for _, n := range more {
		j["steps"] = append(j["steps"].([]obj), obj{"name": n, "state": "pending", "message": nil})
	}
	return j
}

func inCatalog(source, id any) (project, bool) {
	i := slices.IndexFunc(catalog, func(p project) bool { return p.source == source && p.id == id })
	if i < 0 {
		return project{}, false
	}
	return catalog[i], true
}

func requiredBy(list []obj, item obj) []string {
	names := []string{}
	for _, o := range list {
		if p, ok := inCatalog(o["source"], o["project_id"]); ok && p.needs != "" && p.source == item["source"] && p.needs == item["project_id"] {
			names = append(names, p.name)
		}
	}
	return names
}

func (m *mock) change(inst obj, next []obj, in obj) []obj {
	source, id := in["source"].(string), in["project_id"].(string)
	action, v := in["action"].(string), ""
	at := slices.IndexFunc(next, func(o obj) bool { return o["source"] == source && o["project_id"] == id })
	if (action == "install") != (at < 0) {
		stop(409, "wrong_state", "Cannot "+action+" "+id)
	}
	if at >= 0 && next[at]["locked"] == true && (action == "remove" || action == "disable") {
		stop(409, "plugin_locked", "The proxy needs this mod")
	}
	switch action {
	case "remove":
		return slices.Delete(next, at, at+1)
	case "enable", "disable":
		next[at] = merge(merge(obj{}, next[at]), obj{"enabled": action == "enable"})
		return next
	}
	if v, _ = in["version_id"].(string); v == "" {
		stop(400, "invalid_request", "version_id is needed")
	}
	o := obj{"source": source, "project_id": id, "version_id": v, "enabled": true, "locked": false, "installed_at": now()}
	if source == "manual" {
		if !m.uploads[id+v] {
			stop(404, "not_found", "Upload the file first")
		}
		merge(o, obj{"name": id, "url": nil, "version_name": nil, "file_name": id})
	} else if source == lobby.Source && id == worldmap.Project {
		merge(o, obj{"name": "BlueMap", "url": "https://modrinth.com/project/bluemap", "version_name": "5.16-paper", "file_name": worldmap.FileName})
	} else if source == lobby.Source {
		name, version := "CraftMatrix Lobby", lobby.Version
		if id == protect.Project {
			name, version = "CraftMatrix Protect", protect.Version
		}
		if id != lobby.Project && id != protect.Project || v != version {
			stop(404, "not_found", "No such version")
		} else if inst["software"] != "paper" {
			stop(409, "plugin_incompatible", "The plugin needs Paper")
		}
		merge(o, obj{"name": name, "url": "https://github.com/dustinlbarnett/craftmatrixv2/tree/main/" + id, "version_name": v, "file_name": "craftmatrix-" + id + ".jar"})
	} else {
		p := m.lookup(source, id)
		switch {
		case v != "1.0.0" && v != "1.1.0":
			stop(404, "not_found", "No such version")
		case !slices.Contains(p.software, inst["software"].(string)):
			stop(409, "plugin_incompatible", p.name+" does not support this server type")
		case p.manual:
			stop(409, "plugin_manual_download", p.name+" has to be downloaded from its own page")
		}
		merge(o, obj{"name": p.name, "url": p.url(), "version_name": v, "file_name": p.file(v)})
	}
	if at < 0 {
		return append(next, o)
	}
	o["enabled"], o["locked"] = next[at]["enabled"], next[at]["locked"]
	next[at] = o
	return next
}

// addPluginStep shows that a start also applies staged plugins.
func (m *mock) addPluginStep(j, inst obj) {
	if inst == nil || j["type"] == "sync_plugins" || inst["volume_id"] == nil {
		return
	}
	s := m.staged[inst["volume_id"].(string)]
	steps := j["steps"].([]obj)
	at := slices.IndexFunc(steps, func(o obj) bool { return o["name"] == "start" })
	if s != nil && s["state"] == "staged" && at >= 0 {
		j["steps"] = slices.Insert(steps, at, obj{"name": "write_plugins", "state": "pending", "message": nil})
	}
}

func (m *mock) pluginsApplied(inst obj) {
	vol := inst["volume_id"].(string)
	if s := m.staged[vol]; s != nil {
		m.plugins[vol] = s["items"].([]obj)
		delete(m.staged, vol)
	}
}

func (m *mock) pluginsFailed(inst obj) {
	if s := m.staged[inst["volume_id"].(string)]; s != nil {
		s["state"], s["error"] = "failed", "The server did not start with these plugins"
	}
}

func runsMods(inst obj) bool { return forwardingMod(inst["software"]) != nil }

// lockForwardingMod adds or unlocks the mod that modded servers need behind a
// proxy. It reports whether the server needs one.
func (m *mock) lockForwardingMod(inst obj, locked bool) bool {
	id, ok := forwardingMod(inst["software"]).(string)
	if !ok {
		return false
	}
	vol := inst["volume_id"].(string)
	list := slices.Clone(m.plugins[vol])
	at := slices.IndexFunc(list, func(o obj) bool { return o["project_id"] == id })
	if at >= 0 {
		list[at] = merge(merge(obj{}, list[at]), obj{"locked": locked, "enabled": true})
	} else if locked {
		list = append(list, obj{"source": "modrinth", "project_id": id, "name": id, "url": "https://example.invalid/modrinth/" + id,
			"version_id": "1.1.0", "version_name": "1.1.0", "file_name": id + "-1.1.0.jar", "enabled": true, "locked": true, "installed_at": now()})
	}
	m.plugins[vol] = list
	return true
}
