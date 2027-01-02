package main

import (
	"slices"
	"strings"
	"time"
)

// gameVersions are what the server software has, newest first. Paper has only
// test builds of the first one.
var gameVersions = []string{"26.4.1", "26.3", "26.2", "1.21.11", "1.21.4"}

func versionsOf(software any) []string {
	if software == "bedrock" {
		return []string{newestBedrock}
	}
	return gameVersions
}

func gameStable(software any, version string) bool {
	return !(software == "paper" && version == gameVersions[0])
}

// mockBuilds holds an old and the newest build of each software.
var mockBuilds = map[string][2]string{
	"paper": {"build 230", "build 232"}, "velocity": {"4.4.0 build 9", "4.4.1 build 1"},
	"fabric": {"loader 0.19.5", "loader 0.20.1"}, "forge": {"54.1.0", "54.1.3"}, "neoforge": {"21.4.150", "21.4.156"},
}

func (m *mock) seedUpdates() {
	m.oldBuild = map[string]bool{instProxy: true, instLobby: true}
	m.updatesAt, m.updatesBusy = ts(time.Now().Add(-2*time.Hour)), false
	m.image = map[string]string{}
}

func (m *mock) updates() obj {
	list := []obj{}
	for _, i := range m.t["instances"] {
		vol, ok := i["volume_id"].(string)
		if !ok {
			continue
		}
		v := obj{"instance_id": i["id"], "minecraft_version": nil, "software": nil, "plugins": 0, "modpack": nil}
		if version, ok := i["minecraft_version"].(string); ok && m.modpacks[vol] == nil {
			for _, g := range versionsOf(i["software"]) {
				if gameStable(i["software"], g) {
					if compareVersions(g, version) > 0 {
						v["minecraft_version"] = g
					}
					break
				}
			}
		}
		if m.oldBuild[i["id"].(string)] {
			b := mockBuilds[i["software"].(string)]
			v["software"] = obj{"current": b[0], "latest": b[1]}
		}
		if have := m.modpacks[vol]; have != nil {
			for _, p := range m.newerPacks(have) {
				if p["problem"] == nil {
					v["modpack"] = obj{"version_id": p["version_id"], "version_name": p["name"]}
					break
				}
			}
		}
		n := 0
		for _, p := range m.basePlugins(i) {
			if p["version_id"] == "1.0.0" {
				n++
			}
		}
		v["plugins"] = n
		if v["minecraft_version"] != nil || v["software"] != nil || v["modpack"] != nil || n > 0 {
			list = append(list, v)
		}
	}
	return obj{"checked_at": m.updatesAt, "checking": m.updatesBusy, "unavailable": []string{},
		"control_plane": obj{"version": "0.1.0-mock", "latest": "0.2.0"}, "instances": list}
}

func (m *mock) imageOf(inst obj) string {
	if inst["software"] == "bedrock" {
		return m.find("images", imgBedrock)["reference"].(string)
	}
	if i := m.image[inst["id"].(string)]; i != "" {
		return i
	}
	return m.find("images", imgServer)["reference"].(string)
}

// imageFor knows that Minecraft 26 needs Java 25.
func imageFor(image, version string) string {
	if !strings.Contains(image, "bedrock") && compareVersions(version, "26.0") >= 0 {
		return "docker.io/itzg/minecraft-server:java25"
	}
	return image
}

func checkTarget(inst obj, version string) {
	now, ok := inst["minecraft_version"].(string)
	switch {
	case !ok || compareVersions(version, now) == 0:
		stop(409, "wrong_state", "The server cannot get this version")
	case compareVersions(version, now) < 0:
		stop(409, "world_downgrade", "A world cannot go to an older version. Restore a backup from Minecraft "+version+" instead")
	case !slices.Contains(versionsOf(inst["software"]), version):
		stop(409, "unsupported_software", "There is no Minecraft "+version+" for this server")
	}
}

// basePlugins is the list that a server has after its next start.
func (m *mock) basePlugins(inst obj) []obj {
	vol := inst["volume_id"].(string)
	if s := m.staged[vol]; s != nil && s["state"] == "staged" {
		return s["items"].([]obj)
	}
	return m.plugins[vol]
}

// fits says for each plugin if it runs on a version.
func fits(list []obj, version string) []obj {
	out := []obj{}
	for _, p := range list {
		fit, update := "fits", any(nil)
		switch {
		case p["source"] == "manual":
			fit = "unknown"
		case p["name"] == "ViaBackwards" && compareVersions(version, "26.0") >= 0:
			fit = "missing"
		case p["version_id"] == "1.0.0":
			fit, update = "update", obj{"version_id": "1.1.0", "version_name": "1.1.0"}
		}
		out = append(out, obj{"source": p["source"], "project_id": p["project_id"], "name": p["name"], "enabled": p["enabled"], "locked": p["locked"],
			"fit": fit, "update": update})
	}
	return out
}

func (m *mock) updateHandlers(h map[string]handlerFunc) {
	base := m.basePlugins
	h["listUpdates"] = func(*req) any { return m.updates() }
	h["checkUpdates"] = func(*req) any {
		m.updatesBusy = true
		m.publish("updates", m.updates())
		go func() {
			time.Sleep(2 * m.step)
			m.mu.Lock()
			defer m.mu.Unlock()
			m.updatesBusy, m.updatesAt = false, now()
			m.publish("updates", m.updates())
		}()
		return m.updates()
	}
	h["listInstanceVersions"] = func(q *req) any {
		inst, items := m.find("instances", q.id()), []obj{}
		if now, ok := inst["minecraft_version"].(string); ok && m.modpacks[inst["volume_id"].(string)] == nil {
			for _, v := range versionsOf(inst["software"]) {
				if compareVersions(v, now) > 0 {
					items = append(items, obj{"version": v, "stable": gameStable(inst["software"], v)})
				}
			}
		}
		return obj{"items": items}
	}
	h["checkInstanceVersion"] = func(q *req) any {
		inst, version := m.find("instances", q.id()), q.URL.Query().Get("minecraft_version")
		checkTarget(inst, version)
		now := m.imageOf(inst)
		return obj{"minecraft_version": version, "image": imageFor(now, version), "new_image": imageFor(now, version) != now, "plugins": fits(base(inst), version)}
	}
	h["changeInstanceVersion"] = func(q *req) any {
		inst, version := m.find("instances", q.id()), q.in["minecraft_version"].(string)
		checkTarget(inst, version)
		if q.in["accept_world_upgrade"] != true {
			stop(409, "world_upgrade_not_confirmed", "Loading the world on a newer version cannot be undone")
		}
		next := slices.Clone(base(inst))
		changes, _ := q.in["plugin_changes"].([]any)
		for _, c := range changes {
			next = m.change(inst, next, c.(obj))
		}
		if len(changes) == 0 {
			next = nil
		}
		return m.changeVersion(q, inst, version, next, nil, nil)
	}
}

// changeVersion also goes back to a backup, or to another version of the
// modpack, if one is given.
func (m *mock) changeVersion(q *req, inst obj, version string, plugins []obj, from, pack obj) obj {
	m.available(inst)
	if !canBackUp(inst) {
		stop(409, "wrong_state", inst["name"].(string)+" is "+inst["state"].(string))
	}
	by, jobs, vol, id := nameOf(q.user), []obj{}, inst["volume_id"].(string), inst["id"].(string)
	stopped, was, wasPlugins, wasPack := inst["state"] == "stopped", inst["minecraft_version"], slices.Clone(m.plugins[vol]), m.modpacks[vol]
	if !stopped {
		jobs = append(jobs, m.newJob("stop", inst, nil, by, "waiting", nil))
	}
	jobs = append(jobs, m.newBackup(inst, by, "waiting", "before_version_change", nil, nil, m.copyTo(nil, nil)))
	if from != nil {
		jobs = append(jobs, m.newJob("restore_backup", inst, nil, by, "waiting", m.restored(inst, m.backedUp[from["id"].(string)])))
	}
	if plugins != nil {
		j := m.newJob("sync_plugins", inst, nil, by, "waiting", func() { m.staged[vol] = obj{"state": "staged", "error": nil, "items": plugins} })
		j["steps"] = append(j["steps"].([]obj), obj{"name": "write_plugins", "state": "pending", "message": nil})
		jobs = append(jobs, j)
	}
	setVersion := func(v any) {
		inst["minecraft_version"] = v
		m.find("volumes", vol)["minecraft_version"] = v
	}
	jobs = append(jobs, m.newJob("configure_instance", inst, nil, by, "waiting", func() {
		setVersion(version)
		m.image[id] = imageFor(m.imageOf(inst), version)
		if pack != nil {
			m.modpacks[vol] = pack
		}
		m.publish("instance", inst)
	}))
	if pack != nil {
		first, last := jobs[0], jobs[len(jobs)-1]
		first["steps"] = slices.Insert(first["steps"].([]obj), 0, obj{"name": "get_files", "state": "pending", "message": nil})
		steps := last["steps"].([]obj)
		at := slices.IndexFunc(steps, func(s obj) bool { return s["name"] == "write_config" })
		last["steps"] = slices.Insert(steps, max(at, 0), obj{"name": "update_files", "state": "pending", "message": nil})
	}
	b := m.batch("change_version", inst["name"].(string), by, jobs)
	m.undoVersion[b["id"].(string)] = func() (back []obj) {
		did := map[any]any{}
		for _, j := range jobs {
			did[j["type"]] = j["state"]
		}
		add := func(kind string, done func()) {
			back = append(back, m.newJob(kind, inst, nil, "system", "waiting", done))
		}
		if did["backup"] == "succeeded" {
			add("restore_backup", func() { m.restored(inst, wasPlugins)(); setVersion(was); m.modpacks[vol] = wasPack })
		}
		if !stopped && did["stop"] == "succeeded" {
			add("start", nil)
		} else if stopped && did["backup"] == "succeeded" {
			add("stop", nil)
		}
		return back
	}
	m.audit("user", q.user, q.op, "instance", inst, "accepted")
	return b
}

// restored returns what happens once the files of a backup are in place.
func (m *mock) restored(inst obj, plugins []obj) func() {
	return func() {
		vol := inst["volume_id"].(string)
		m.plugins[vol] = slices.Clone(plugins)
		delete(m.staged, vol)
		files := m.files[inst["id"].(string)]
		for path := range files {
			files.Discard(path)
		}
	}
}
