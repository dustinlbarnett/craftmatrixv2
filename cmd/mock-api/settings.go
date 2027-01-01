package main

import (
	"io"
	"mime"
	"net/http"
	"path"
	"reflect"
	"slices"
	"strings"

	"craftmatrix/internal/mocklog"
	"craftmatrix/internal/speccheck"
)

// newConfig records the settings of a new instance as revision 1.
func (m *mock) newConfig(inst obj, by string, stopTimeout any) {
	id := inst["id"].(string)
	m.files[id] = mocklog.NewFiles()
	m.revisions[id] = []obj{{"number": 1, "state": "active", "error": nil, "changed_by": by, "created_at": now(),
		"config": obj{"memory_mb": inst["memory_mb"], "cpu_limit": inst["cpu_limit"], "stop_timeout_seconds": stopTimeout, "settings": inst["settings"]}}}
}

func (m *mock) revision(inst obj, state string) obj {
	for _, r := range m.revisions[inst["id"].(string)] {
		if r["state"] == state {
			return r
		}
	}
	return nil
}

// ownField lists server.properties entries that have a field in the contract.
var ownField = []string{"motd", "max-players", "difficulty", "gamemode", "pvp", "hardcore", "white-list", "view-distance"}

// checkSettings refuses locked entries. old is nil for a new instance.
func checkSettings(s obj, kind any, old obj) {
	locked := func(name string) { stop(409, "locked_setting", name+" cannot be changed here") }
	if kind == "proxy" {
		for name := range s {
			if name != "motd" && name != "max_players" && name != "lan_visible" {
				locked(name)
			}
		}
	}
	if old != nil && !reflect.DeepEqual(s["seed"], old["seed"]) {
		locked("seed")
	}
	before, _ := old["properties"].(obj)
	props, _ := s["properties"].(obj)
	world := []string{"level-type", "generator-settings"}
	for name := range props {
		if slices.Contains(ownField, name) || slices.Contains([]string{"online-mode", "server-ip", "server-port", "enable-status", "level-name", "enable-rcon", "enable-query", "level-seed"}, name) ||
			strings.HasPrefix(name, "rcon.") || strings.HasPrefix(name, "query.") || strings.HasPrefix(name, "management-server-") {
			locked(name)
		}
	}
	for _, name := range world {
		if old != nil && !reflect.DeepEqual(props[name], before[name]) {
			locked(name)
		}
	}
}

func hasStep(steps []obj, name string) bool {
	return slices.ContainsFunc(steps, func(s obj) bool { return s["name"] == name })
}

// addSettingsSteps shows that a start also applies waiting settings and files.
func (m *mock) addSettingsSteps(j, inst obj) {
	if inst == nil {
		return
	}
	add := func(names ...string) {
		steps := j["steps"].([]obj)
		at := slices.IndexFunc(steps, func(s obj) bool { return s["name"] == "start" })
		for _, n := range names {
			if at >= 0 && !hasStep(steps, n) {
				steps = slices.Insert(steps, at, obj{"name": n, "state": "pending", "message": nil})
				at++
			}
		}
		j["steps"] = steps
	}
	if m.revision(inst, "pending") != nil && inst["kind"] != nil && j["type"] != "deploy" && j["type"] != "import" && j["type"] != "replace_world" {
		add("write_config", "create_container")
	}
	if m.files[inst["id"].(string)].Waiting() {
		add("write_files")
	}
}

func (m *mock) settingsDone(inst obj, steps []obj, worked bool) {
	if !hasStep(steps, "start") {
		return
	}
	m.files[inst["id"].(string)].Started(worked)
	if worked && inst["kind"] == "proxy" { // a restart also sends waiting proxy changes
		p := m.find("proxies", inst["id"].(string))
		p["applied_revision"] = p["revision"]
	}
	if a := m.addons[inst["id"].(string)]; a != nil && worked {
		a.Started()
	}
	p := m.revision(inst, "pending")
	if p == nil || hasStep(steps, "replace_world") { // it only starts the same container again
		return
	}
	if !worked {
		p["state"], p["error"] = "failed", "The server did not start with these settings"
		return
	}
	m.revision(inst, "active")["state"] = "replaced"
	p["state"] = "active"
	for _, k := range []string{"memory_mb", "cpu_limit", "settings"} {
		inst[k] = p["config"].(obj)[k]
	}
}

// saveRevision stores new settings, and applies them now if the request says so.
func (m *mock) saveRevision(q *req, inst, config obj) (rev obj, job any) {
	if q.in["restart"] == true {
		m.available(inst)
	}
	all := m.revisions[q.id()]
	last := all[len(all)-1]
	if last["state"] == "pending" {
		last["state"] = "replaced"
	}
	rev = obj{"number": toInt(last["number"]) + 1, "state": "pending", "config": config, "error": nil, "changed_by": nameOf(q.user), "created_at": now()}
	m.revisions[q.id()] = append(all, rev)
	if q.in["restart"] == true {
		return rev, m.single(q, "configure_instance", inst, nil)
	}
	m.audit("user", q.user, q.op, "instance", inst, "succeeded")
	return rev, nil
}

func (m *mock) settingsHandlers(h map[string]handlerFunc) {
	h["getInstanceSettings"] = func(q *req) any {
		m.find("instances", q.id())
		all := m.revisions[q.id()]
		last := all[len(all)-1]
		out := obj{"latest": last["number"], "active": nil, "waiting": nil}
		if last["state"] == "pending" || last["state"] == "failed" {
			out["waiting"] = last
		}
		for _, r := range all {
			if r["state"] == "active" {
				out["active"] = r
			}
		}
		return out
	}
	h["saveInstanceSettings"] = func(q *req) any {
		inst := m.find("instances", q.id())
		all, config := m.revisions[q.id()], q.in["config"].(obj)
		last := all[len(all)-1]
		if toInt(q.in["based_on"]) != last["number"] {
			stop(409, "stale_revision", "Someone else changed the settings")
		}
		active := m.revision(inst, "active")["config"].(obj)
		checkSettings(config["settings"].(obj), inst["kind"], active["settings"].(obj))
		if inst["software"] == "bedrock" {
			checkBedrock(config["settings"].(obj))
		}
		more := toInt(config["memory_mb"]) - toInt(inst["memory_mb"])
		if more > 0 && slices.Contains(m.problems(m.find("hosts", inst["host_id"].(string)), more, nil, 0), "not_enough_memory") {
			stop(409, "insufficient_capacity", "The host does not have that much memory left")
		}
		rev, job := m.saveRevision(q, inst, config)
		return obj{"revision": rev, "job": job}
	}
	h["discardInstanceSettings"] = func(q *req) any {
		p := m.revision(m.find("instances", q.id()), "pending")
		if p == nil {
			stop(409, "wrong_state", "No settings are waiting")
		}
		p["state"] = "replaced"
		return nil
	}
	h["listSettingsRevisions"] = func(q *req) any {
		m.find("instances", q.id())
		items := slices.Clone(m.revisions[q.id()])
		slices.Reverse(items)
		return obj{"items": items}
	}
	h["listPlayers"] = func(q *req) any {
		m.find("instances", q.id())
		return m.players[q.id()].View()
	}
	h["changePlayers"] = func(q *req) any {
		inst := m.find("instances", q.id())
		if inst["state"] != "running" || inst["kind"] != "server" {
			stop(409, "wrong_state", "This needs a running server")
		}
		changes := q.in["changes"].([]any)
		for _, c := range changes {
			if inst["software"] == "bedrock" {
				if a := c.(obj)["action"]; a == "ban" || a == "unban" {
					stop(409, "unsupported_software", "Bedrock servers have no bans")
				}
				continue
			}
			if list, removes := sharedList(c.(obj)["action"]); removes && m.sharedEntry(list, c.(obj)["name"]) != nil {
				stop(409, "wrong_state", c.(obj)["name"].(string)+" is on the list for all servers. Remove the name there")
			}
		}
		return m.single(q, "manage_players", inst, func() { m.players[inst["id"].(string)].Apply(changes) })
	}
	playing := func(q *req) (obj, *mocklog.Players) {
		inst := m.find("instances", q.id())
		switch {
		case inst["state"] != "running" || inst["kind"] != "server":
			stop(409, "wrong_state", "This only works for a server that is running")
		case m.find("hosts", inst["host_id"].(string))["status"] != "online":
			stop(409, "host_offline", "The host is not reachable")
		}
		return inst, m.players[q.id()]
	}
	h["listOnlinePlayers"] = func(q *req) any {
		_, p := playing(q)
		return p.OnlineView()
	}
	h["kickPlayer"] = func(q *req) any {
		inst, p := playing(q)
		name := q.in["name"].(string)
		if !p.Kick(name) {
			stop(404, "not_found", name+" is not online")
		}
		m.audit("user", q.user, q.op, "instance", inst, "succeeded")
		inst["players"] = obj{"online": len(p.Online), "max": 20}
		m.publish("instance", inst)
		return nil
	}
	file := func(q *req) (mocklog.Files, string) {
		m.find("instances", q.id())
		p := q.URL.Query().Get("path")
		if !mocklog.Allowed(p) && (q.Method != "GET" || !mocklog.Readable(p)) {
			stop(403, "file_not_allowed", "This file cannot be edited")
		}
		if m.files[q.id()][p] == nil {
			stop(404, "not_found", "No such file")
		}
		if !m.files[q.id()].Text(p) {
			stop(403, "file_not_allowed", "This is not a text file")
		}
		return m.files[q.id()], p
	}
	h["listConfigFiles"] = func(q *req) any {
		m.find("instances", q.id())
		return m.files[q.id()].List()
	}
	h["readConfigFile"] = func(q *req) any {
		f, p := file(q)
		v, ok := f.Read(p, q.URL.Query().Get("version"))
		if !ok {
			stop(404, "not_found", "No such version")
		}
		return v
	}
	h["saveConfigFile"] = func(q *req) any {
		f, p := file(q)
		save, version := f.Stage, "waiting"
		if q.in["when"] == "now" {
			save, version = f.Save, "current"
		}
		if !save(p, q.in["based_on"].(string), q.in["content"].(string)) {
			stop(409, "stale_revision", "The file has changed")
		}
		m.audit("user", q.user, q.op, "instance", m.find("instances", q.id()), "succeeded")
		v, _ := f.Read(p, version)
		return v
	}
	h["discardConfigFile"] = func(q *req) any {
		f, p := file(q)
		f.Discard(p)
		return nil
	}

	refuse := func(p mocklog.Problem) {
		switch p {
		case "not_found":
			stop(404, "not_found", "There is no such file or folder")
		case "file_exists":
			stop(409, "name_taken", "Something with this name exists already")
		case "file_not_allowed":
			stop(403, "file_not_allowed", "This file is managed by the platform")
		case "archive_invalid":
			stop(409, "archive_invalid", "This is not a valid .zip file")
		}
	}
	h["listFiles"] = func(q *req) any {
		m.find("instances", q.id())
		out, p := m.files[q.id()].Folder(q.URL.Query().Get("path"))
		refuse(p)
		return out
	}
	h["unzipFile"] = func(q *req) any {
		inst := m.find("instances", q.id())
		refuse(m.files[q.id()].Unzip(q.in["path"].(string), q.in["to"].(string)))
		m.audit("user", q.user, q.op, "instance", inst, "succeeded")
		return nil
	}
	h["changeFiles"] = func(q *req) any {
		inst := m.find("instances", q.id())
		refuse(m.files[q.id()].Change(q.in["changes"].([]any)))
		m.audit("user", q.user, q.op, "instance", inst, "succeeded")
		return nil
	}
	h["downloadFile"] = func(*req) any { return nil } // served by m.downloadFile
	h["uploadFile"] = func(q *req) any {
		inst, v := m.find("instances", q.id()), q.URL.Query()
		b, err := io.ReadAll(q.Body)
		if err != nil {
			stop(400, "invalid_request", "The upload broke off")
		}
		refuse(m.files[q.id()].Put(v.Get("path"), string(b), v.Get("replace") == "true"))
		m.audit("user", q.user, q.op, "instance", inst, "succeeded")
		return nil
	}
}

func (m *mock) downloadFile(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, p := m.files[r.PathValue("id")], r.URL.Query().Get("path")
	name := path.Base(p)
	if i := m.find("instances", r.PathValue("id")); p == "" && i != nil {
		name = i["name"].(string)
	}
	if _, file := f[p]; !file {
		name += ".zip"
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	if problem := f.Get(w, p); problem != "" {
		speccheck.WriteError(w, map[mocklog.Problem]int{"not_found": 404}[problem]+map[mocklog.Problem]int{"file_not_allowed": 403}[problem], string(problem), "This file cannot be downloaded")
	}
}
