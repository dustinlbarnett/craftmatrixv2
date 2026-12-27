package main

import (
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
	{"curseforge", "200001", "Sky Factory Mock", "Start with one tree on an island in the sky", "forge", "1.21.4", 700000},
}

func (p pack) url() string { return "https://example.invalid/" + p.source + "/" + p.id }

func (p pack) loader() string {
	return map[string]string{"fabric": "0.20.1", "forge": "54.1.0"}[p.software]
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
	return []obj{
		mod(p.source, "mod-creatures", "Creatures", true, nil),
		mod(p.source, "mod-library", "Useful Library", true, nil),
		mod(p.source, "mod-shaders", "Pretty Shaders", false, nil),
		mod("manual", "Handmade-1.0.0.jar", "Handmade", true, "https://example.invalid/handmade"),
	}
}

func (m *mock) findPack(source, id any) pack {
	m.usable(source.(string))
	i := slices.IndexFunc(packs, func(p pack) bool { return p.source == source && p.id == id })
	if i < 0 {
		stop(404, "not_found", "No such modpack")
	}
	return packs[i]
}

func usablePack(version any) {
	if version == "neo" {
		stop(409, "unsupported_software", "This version is made for NeoForge, which cannot run here. Packs for Fabric and Forge can")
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
		for i, p := range packs {
			src := m.find("sources", p.source)
			if only != "" && only != p.source || src["enabled"] != true || keyMissing(src) || !strings.Contains(strings.ToLower(p.name), strings.ToLower(v.Get("q"))) ||
				v.Get("minecraft_version") != "" && v.Get("minecraft_version") != p.minecraft {
				continue
			}
			items = append(items, obj{"source": p.source, "project_id": p.id, "name": p.name, "summary": p.summary, "url": p.url(), "downloads": p.downloads,
				"picture_url": "/api/v1/plugin-pictures?" + url.Values{"address": {p.url() + ".png"}}.Encode(), "updated_at": time.Now().UTC().AddDate(0, 0, -i)})
		}
		if v.Get("sort") != "updated" {
			slices.SortStableFunc(items, func(a, b obj) int { return b["downloads"].(int) - a["downloads"].(int) })
		}
		return obj{"items": items, "next_cursor": nil, "unavailable": unavailable}
	}
	h["listModpackVersions"] = func(q *req) any {
		p, items := m.findPack(q.URL.Query().Get("source"), q.URL.Query().Get("project_id")), []obj{}
		loader := map[string]string{"fabric": "Fabric", "forge": "Forge"}[p.software]
		for _, id := range []string{"neo", "2.0", "1.0"} {
			v := obj{"version_id": id, "name": id, "channel": "release", "published_at": now(), "size_bytes": 40 << 20, "minecraft_version": p.minecraft, "loader": loader, "problem": nil}
			if id == "neo" {
				v["name"], v["loader"], v["problem"] = "3.0", "NeoForge", "loader"
			}
			items = append(items, v)
		}
		return obj{"items": items}
	}
	h["getModpackContents"] = func(q *req) any {
		version := q.URL.Query().Get("version_id")
		p := m.findPack(q.URL.Query().Get("source"), q.URL.Query().Get("project_id"))
		usablePack(version)
		return obj{"source": p.source, "project_id": p.id, "version_id": version, "name": p.name, "version_name": version, "url": p.url(), "software": p.software,
			"minecraft_version": p.minecraft, "loader_version": p.loader(), "image": "docker.io/itzg/minecraft-server:java21", "new_image": false, "memory_mb": 6144, "disk_mb": 2300, "mods": p.mods()}
	}
	h["deployModpack"] = func(q *req) any {
		p := m.findPack(q.in["source"], q.in["project_id"])
		usablePack(q.in["version_id"])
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
		job["steps"] = slices.Insert(job["steps"].([]obj), 0, obj{"name": "get_files", "state": "pending", "message": nil})
		job["steps"] = slices.Insert(job["steps"].([]obj), 3, obj{"name": "unpack", "state": "pending", "message": nil})
		return out
	}
}
