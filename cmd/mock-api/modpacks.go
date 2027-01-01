package main

import (
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"time"
)

// pack is a modpack in the mock catalog. Each has the same versions and mods.
type pack struct {
	source, id, name, summary string
	software, minecraft       string
	downloads                 int
}

var packs = []pack{
	{"modrinth", "mockpack1", "Cobble Valley", "Catch and train creatures in a quiet valley with friends", "fabric", "1.21.4", 90000},
	{"modrinth", "mockpack2", "Hundred Nights", "Survive a hundred nights that get worse", "forge", "1.21.4", 40000},
	{"modrinth", "mockpack3", "Quiet Hours", "Only the server needs it, and it runs faster", "fabric", "1.21.4", 3000},
	{"modrinth", "mockpack4", "Gearworks", "Build machines that build machines", "neoforge", "1.21.4", 20000},
	{"curseforge", "200001", "Sky Factory Mock", "Start with one tree on an island in the sky", "forge", "1.21.4", 700000},
}

// inCategory gives what the mock lists outside of its catalog a category.
var inCategory = map[string]string{
	"Cobble Valley": "adventure-and-rpg", "Hundred Nights": "challenging", "Gearworks": "technology", "Sky Factory Mock": "skyblock", "Pebble Bay": "smp", "Nightfall Online": "pvp",
	"The Lost Lighthouse": "adventure", "Skyline City": "creation", "Dropper Classic": "game-map",
	"Better Dragons": "mobs", "Tree Chopper": "utility", "Cozy Furniture": "vanilla",
}

// packServers are servers that people list on Modrinth, by the pack that they run.
var packServers = []pack{
	{"modrinth", "mockpack1", "Pebble Bay", "A friendly town by the sea, with gyms and a weekly market", "fabric", "1.21.4", 5200},
	{"modrinth", "mockpack2", "Nightfall Online", "Teams against the dark, reset every season", "forge", "1.21.4", 8100},
}

// packFile is an uploaded server pack.
type packFile struct {
	name       string
	have, size int64
}

func (m *mock) findPackFile(id string) *packFile {
	f := m.packFiles[id]
	if f == nil {
		stop(404, "not_found", "The server pack is not here any more. Uploads are kept for 24 hours, so choose the file again")
	}
	return f
}

func (p pack) url() string { return "https://example.invalid/" + p.source + "/" + p.id }

func (p pack) loader() string {
	return map[string]string{"fabric": "0.20.1", "forge": "54.1.0", "neoforge": "21.4.150"}[p.software]
}

// mods are the ones of a pack: two for the server, one that only works in the
// game, and one that has to be downloaded by hand.
func (p pack) mods() []obj {
	mod := func(source, id, name string, install bool, manual any) obj {
		o := obj{"source": source, "project_id": id, "name": name, "url": "https://example.invalid/mod/" + id, "file_name": strings.ReplaceAll(name, " ", "-") + "-1.0.0.jar",
			"size_bytes": 1 << 20, "install": install, "reason": nil, "manual_url": manual}
		if !install {
			o["reason"] = "client_only"
		}
		return o
	}
	if p.source == "upload" {
		return []obj{mod("manual", "Creatures-1.0.0.jar", "Creatures", true, nil), mod("manual", "Useful-Library-1.0.0.jar", "Useful Library", true, nil)}
	}
	return []obj{
		mod(p.source, "mod-creatures", "Creatures", true, nil),
		mod(p.source, "mod-library", "Useful Library", true, nil),
		mod(p.source, "mod-shaders", "Pretty Shaders", false, nil),
		mod("manual", "Handmade-1.0.0.jar", "Handmade", true, "https://example.invalid/handmade"),
	}
}

func (m *mock) findPack(source, id any) pack {
	if source == "upload" {
		name := strings.TrimSuffix(id.(string), ".zip")
		return pack{source: "upload", id: id.(string), name: name, software: "forge", minecraft: "1.21.4"}
	}
	m.usable(source.(string))
	i := slices.IndexFunc(packs, func(p pack) bool { return p.source == source && p.id == id })
	if i < 0 {
		stop(404, "not_found", "No such modpack")
	}
	return packs[i]
}

func (m *mock) usablePack(source, version any) {
	if source == "upload" {
		m.findPackFile(version.(string))
		return
	}
	if version == "quilt" {
		stop(409, "unsupported_software", "This version is made for Quilt, which cannot run here. Packs for Fabric, Forge and NeoForge can")
	}
	if version != "2.0" && version != "1.0" {
		stop(404, "not_found", "No such version")
	}
}

func (m *mock) modpackHandlers(h map[string]handlerFunc) {
	h["searchModpacks"] = func(q *req) any {
		v := q.URL.Query()
		only, items, unavailable := v.Get("source"), []obj{}, []obj{}
		if only != "" {
			m.usable(only)
		}
		for _, o := range m.t["sources"] {
			if only == "" && o["source"] == "curseforge" && o["enabled"] == true && keyMissing(o) {
				unavailable = append(unavailable, obj{"source": o["source"], "reason": "key_missing"})
			}
		}
		list, kind := packs, "modpack"
		if v.Get("kind") == "server" {
			list, kind, unavailable = packServers, "server", []obj{}
		}
		category := v.Get("category")
		if wanted := wantedCategory(kind, category); category != "" && only == "" && !slices.Contains(wanted.Sources(), "modrinth") {
			unavailable = append(unavailable, obj{"source": "modrinth", "reason": "no_category"})
		}
		for i, p := range list {
			src := m.find("sources", p.source)
			if only != "" && only != p.source || src["enabled"] != true || keyMissing(src) || !strings.Contains(strings.ToLower(p.name), strings.ToLower(v.Get("q"))) ||
				category != "" && category != inCategory[p.name] || !wantedPlayers(q, kind, p.name) ||
				v.Get("minecraft_version") != "" && v.Get("minecraft_version") != p.minecraft {
				continue
			}
			items = append(items, obj{"source": p.source, "project_id": p.id, "name": p.name, "summary": p.summary, "url": p.url(), "downloads": p.downloads,
				"players": playerSetup(kind, p.name), "picture_url": "/api/v1/plugin-pictures?" + url.Values{"address": {p.url() + ".png"}}.Encode(), "updated_at": time.Now().UTC().AddDate(0, 0, -i)})
		}
		if v.Get("sort") != "updated" {
			slices.SortStableFunc(items, func(a, b obj) int { return b["downloads"].(int) - a["downloads"].(int) })
		}
		return obj{"items": items, "next_cursor": nil, "unavailable": unavailable}
	}
	h["createModpackFile"] = func(q *req) any {
		id := newID()
		m.packFiles[id] = &packFile{q.in["file_name"].(string), 0, int64(q.in["size_bytes"].(float64))}
		return obj{"id": id, "upload_url": "/api/v1/modpack-files/" + id}
	}
	h["getModpackFileOffset"] = func(q *req) any {
		f, head := m.findPackFile(q.id()), q.w.Header()
		head.Set("Tus-Resumable", "1.0.0")
		head.Set("Upload-Offset", fmt.Sprint(f.have))
		head.Set("Upload-Length", fmt.Sprint(f.size))
		return nil
	}
	h["uploadModpackFileChunk"] = func(q *req) any {
		f := m.findPackFile(q.id())
		if q.Header.Get("Upload-Offset") != fmt.Sprint(f.have) {
			stop(409, "offset_mismatch", fmt.Sprintf("The upload is at %d", f.have))
		}
		n, _ := io.Copy(io.Discard, io.LimitReader(q.Body, f.size-f.have))
		f.have += n
		q.w.Header().Set("Tus-Resumable", "1.0.0")
		q.w.Header().Set("Upload-Offset", fmt.Sprint(f.have))
		return nil
	}
	// The name of the file says what is in it.
	h["getModpackFile"] = func(q *req) any {
		f := m.findPackFile(q.id())
		switch {
		case f.have < f.size:
			stop(404, "not_found", "The upload is not complete")
		case strings.Contains(f.name, "client"):
			stop(409, "unsupported_software", "This is the file for players. It only lists its mods, but has none inside. On the page of the pack on CurseForge, open the same version and download its server pack")
		case strings.Contains(f.name, "unknown"):
			return obj{"complete": false, "software": "forge", "minecraft_version": nil, "loader_version": nil}
		}
		return obj{"complete": true, "software": "forge", "minecraft_version": "1.21.4", "loader_version": "54.1.0"}
	}
	h["listModpackVersions"] = func(q *req) any {
		p, items := m.findPack(q.URL.Query().Get("source"), q.URL.Query().Get("project_id")), []obj{}
		loader := map[string]string{"fabric": "Fabric", "forge": "Forge", "neoforge": "NeoForge"}[p.software]
		for _, id := range []string{"quilt", "2.0", "1.0"} {
			v := obj{"version_id": id, "name": id, "channel": "release", "published_at": now(), "size_bytes": 40 << 20, "minecraft_version": p.minecraft, "loader": loader, "problem": nil}
			if id == "quilt" {
				v["name"], v["loader"], v["problem"] = "3.0", "Quilt", "loader"
			}
			items = append(items, v)
		}
		return obj{"items": items}
	}
	h["getModpackContents"] = func(q *req) any {
		version := q.URL.Query().Get("version_id")
		p := m.findPack(q.URL.Query().Get("source"), q.URL.Query().Get("project_id"))
		m.usablePack(p.source, version)
		url, name := any(p.url()), version
		if p.source == "upload" {
			url, name = nil, ""
		}
		return obj{"source": p.source, "project_id": p.id, "version_id": version, "name": p.name, "version_name": name, "url": url, "software": p.software,
			"minecraft_version": p.minecraft, "loader_version": p.loader(), "image": "docker.io/itzg/minecraft-server:java21", "new_image": false, "memory_mb": 6144, "disk_mb": 2300, "mods": p.mods()}
	}
	h["deployModpack"] = func(q *req) any {
		p := m.findPack(q.in["source"], q.in["project_id"])
		m.usablePack(p.source, q.in["version_id"])
		named := func(list, key string, mod obj) (found obj) {
			all, _ := q.in[list].([]any)
			for _, x := range all {
				r := x.(obj)
				if key != "" {
					r = r[key].(obj)
				}
				if r["source"] == mod["source"] && r["project_id"] == mod["project_id"] {
					found = x.(obj)
				}
			}
			return found
		}
		mods := []obj{}
		for _, x := range p.mods() {
			if named("leave_out", "", x) != nil || x["install"] == false && named("add", "", x) == nil {
				continue
			}
			if x["manual_url"] != nil {
				up := named("uploads", "mod", x)
				if up == nil {
					stop(409, "plugin_manual_download", x["name"].(string)+" can only be downloaded from its own page. Upload the file, or leave the mod out")
				}
				if !m.uploads[up["file_name"].(string)+up["sha256"].(string)] {
					stop(404, "not_found", "Upload the file first")
				}
			}
			mods = append(mods, obj{"source": x["source"], "project_id": x["project_id"], "name": x["name"], "url": x["url"], "version_id": "pack-1", "version_name": "1.0", "file_name": x["file_name"],
				"enabled": true, "locked": false, "installed_at": now(), "from_modpack": true})
		}
		// Archived, so nobody can choose it.
		t := m.add("templates", obj{"id": newID(), "name": p.name, "kind": "server", "software": p.software, "minecraft_version": p.minecraft, "image_id": m.t["images"][0]["id"],
			"memory_mb": 6144, "cpu_limit": nil, "stop_timeout_seconds": 120, "settings": obj{}, "forwarding_mod": forwardingMod(p.software)})
		m.archived[t["id"].(string)] = true
		q.in["template_id"] = t["id"]
		out := m.create(q, q.in["host_id"].(string), "deploy", "new", nil)
		vol, job := out["instance"].(obj)["volume_id"].(string), out["job"].(obj)
		m.plugins[vol] = mods
		m.modpacks[vol] = obj{"source": p.source, "project_id": p.id, "version_id": q.in["version_id"], "name": p.name, "version_name": q.in["version_id"], "url": p.url(), "loader_version": p.loader()}
		if p.source == "upload" {
			m.modpacks[vol]["version_name"], m.modpacks[vol]["url"] = nil, nil
		}
		job["steps"] = slices.Insert(job["steps"].([]obj), 0, obj{"name": "get_files", "state": "pending", "message": nil})
		job["steps"] = slices.Insert(job["steps"].([]obj), 3, obj{"name": "unpack", "state": "pending", "message": nil})
		return out
	}
}
