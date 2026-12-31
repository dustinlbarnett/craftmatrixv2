package main

import (
	"net/url"
	"slices"
	"strings"
	"time"

	"craftmatrix/internal/mocklog"
)

// worldMap is a world in the mock catalog. Each has the same files.
type worldMap struct {
	id, name, summary, minecraft string
	downloads                    int
}

var worldMaps = []worldMap{
	{"300001", "The Lost Lighthouse", "An adventure map with puzzles, for one to four players", "1.21.4", 850000},
	{"300002", "Skyline City", "A finished city to explore or to live in", "1.20.4", 320000},
	{"300003", "Dropper Classic", "Fall past forty levels without touching anything", "1.21.4", 60000},
}

func (w worldMap) url() string { return "https://example.invalid/curseforge/" + w.id }

// versions are a file that works, one that has to be downloaded by hand, and
// one that no host can read.
func (w worldMap) versions() []obj {
	version := func(id, name, file string, manual, problem any) obj {
		return obj{"version_id": id, "name": name, "file_name": file, "channel": "release", "published_at": now(), "size_bytes": 180 << 20,
			"minecraft_versions": []string{w.minecraft}, "manual_url": manual, "problem": problem}
	}
	file := strings.ReplaceAll(w.name, " ", "-")
	return []obj{
		version("3", w.name+" 1.2", file+"-1.2.zip", nil, nil),
		version("2", w.name+" 1.1", file+"-1.1.zip", w.url()+"/files/2", nil),
		version("1", w.name+" 1.0", file+"-1.0.rar", nil, "not_an_archive"),
	}
}

func (m *mock) findWorld(id any) worldMap {
	m.usable("curseforge")
	i := slices.IndexFunc(worldMaps, func(w worldMap) bool { return w.id == id })
	if i < 0 {
		stop(404, "not_found", "No such world")
	}
	return worldMaps[i]
}

func (m *mock) worldHandlers(h map[string]handlerFunc) {
	h["searchWorlds"] = func(q *req) any {
		m.usable("curseforge")
		v, items := q.URL.Query(), []obj{}
		category := wantedCategory("world", v.Get("category")).ID
		for i, w := range worldMaps {
			if strings.Contains(strings.ToLower(w.name), strings.ToLower(v.Get("q"))) && (v.Get("minecraft_version") == "" || v.Get("minecraft_version") == w.minecraft) && (category == "" || category == inCategory[w.name]) {
				items = append(items, obj{"project_id": w.id, "name": w.name, "summary": w.summary, "url": w.url(), "downloads": w.downloads,
					"players": playerSetup("world", w.name), "picture_url": "/api/v1/plugin-pictures?" + url.Values{"address": {w.url() + ".png"}}.Encode(), "updated_at": time.Now().UTC().AddDate(0, 0, -i)})
			}
		}
		return obj{"items": items, "next_cursor": nil}
	}
	h["listWorldVersions"] = func(q *req) any {
		return obj{"items": m.findWorld(q.URL.Query().Get("project_id")).versions()}
	}
	h["replaceWorld"] = func(q *req) any {
		i, inst := m.find("imports", q.id()), m.find("instances", q.in["instance_id"].(string))
		if i["state"] != "ready" {
			stop(409, "wrong_state", "The archive is not ready")
		}
		worlds := i["inspection"].(obj)["worlds"].([]obj)
		if len(worlds) == 0 || inst["kind"] == "proxy" || inst["host_id"] != i["host_id"] {
			stop(409, "wrong_state", "The files do not fit this server")
		}
		if q.in["confirm_name"] != inst["name"] {
			stop(409, "confirmation_mismatch", "The name does not match")
		}
		if inst["software"] == "bedrock" {
			stop(409, "unsupported_software", "The world of a Bedrock server cannot be replaced yet")
		}
		checkVersion(worlds[0]["minecraft_version"], inst["minecraft_version"], q.in["accept_world_upgrade"])
		m.available(inst)
		if !canBackUp(inst) {
			stop(409, "wrong_state", inst["name"].(string)+" is "+inst["state"].(string))
		}
		by, jobs := nameOf(q.user), []obj{}
		if q.in["backup_first"] != false {
			jobs = append(jobs, m.newBackup(inst, by, "waiting", "before_world_change", nil, nil, m.copyTo(nil, nil)))
		}
		j := m.newJob("replace_world", inst, nil, by, "waiting", nil)
		m.worldFrom[j["id"].(string)] = i
		i["state"], i["instance_id"] = "consumed", inst["id"]
		m.publish("import", i)
		m.audit("user", q.user, q.op, "instance", inst, "accepted")
		return m.batch("replace_world", inst["name"].(string), by, append(jobs, j))
	}
}

// returnImport lets the files be used again after a job that did not work.
func (m *mock) returnImport(j obj) {
	if i := m.worldFrom[j["id"].(string)]; i != nil {
		i["state"], i["instance_id"] = "ready", nil
		m.publish("import", i)
	}
}

// fetchWorld plays the download of an import from CurseForge.
func (m *mock) fetchWorld(i obj, from obj) {
	w := m.findWorld(from["project_id"])
	at := slices.IndexFunc(w.versions(), func(v obj) bool { return v["version_id"] == from["version_id"] })
	if at < 0 {
		stop(404, "not_found", "No such version")
	}
	v := w.versions()[at]
	if v["problem"] != nil {
		stop(409, "archive_invalid", "This file is neither a .zip nor a .tar.gz")
	}
	if v["manual_url"] != nil {
		stop(409, "plugin_manual_download", "The author of this world only allows downloads on CurseForge. Download it there, and then import the file")
	}
	size := int64(v["size_bytes"].(int))
	i["source"], i["filename"], i["size_bytes"] = "curseforge", v["file_name"], size
	go func() {
		for part := range int64(4) {
			time.Sleep(m.step)
			m.mu.Lock()
			if i["state"] == "uploading" {
				i["received_bytes"] = size * (part + 1) / 4
				if part == 3 {
					m.inspect(i, size)
					m.versionOf[i["id"].(string)] = w.minecraft
				}
				m.publish("import", i)
			}
			m.mu.Unlock()
		}
	}()
}

// inspection is that of every upload, with the version of a known world.
func (m *mock) inspection(i obj, size int64) obj {
	out := mocklog.Inspection(i["content"].(string), size)
	if v := m.versionOf[i["id"].(string)]; v != "" {
		out["worlds"].([]obj)[0]["minecraft_version"] = v
	}
	return out
}

// ownTemplate is for a server that runs the version of its world.
func (m *mock) ownTemplate(i obj) obj {
	worlds := i["inspection"].(obj)["worlds"].([]obj)
	if i["content"] != "world" || len(worlds) == 0 {
		stop(400, "invalid_request", "Pick a template")
	}
	t := m.add("templates", obj{"id": newID(), "name": "Paper " + worlds[0]["minecraft_version"].(string), "kind": "server", "software": "paper", "minecraft_version": worlds[0]["minecraft_version"],
		"image_id": m.t["images"][0]["id"], "memory_mb": 4096, "cpu_limit": nil, "stop_timeout_seconds": 120, "settings": obj{}, "forwarding_mod": forwardingMod("paper")})
	m.archived[t["id"].(string)] = true
	return t
}
