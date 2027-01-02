package main

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

var jobSteps = map[string][]string{
	"deploy":             {"pull_image", "create_volume", "write_config", "create_container", "start", "health_check"},
	"import":             {"pull_image", "create_volume", "unpack", "write_config", "create_container", "start", "health_check"},
	"start":              {"start", "health_check"},
	"stop":               {"warn_players", "save_world", "stop"},
	"restart":            {"warn_players", "save_world", "stop", "start", "health_check"},
	"kill":               {"kill"},
	"remove":             {"warn_players", "save_world", "stop", "remove_container"},
	"configure_instance": {"warn_players", "save_world", "stop", "write_config", "create_container", "start", "health_check"},
	"configure_proxy":    {"write_config", "stop", "start", "health_check"},
	"sync_plugins":       {"check_files"},
	"manage_players":     {"run_commands"},
	"delete_volume":      {"delete_volume"},
	"backup":             {"pause_saving", "copy_files", "resume_saving"},
	"upload_backup":      {"upload"},
	"restore_backup":     {"unpack_backup", "warn_players", "save_world", "stop", "restore_files", "write_config", "start", "health_check"},
	"restore_files":      {"unpack_backup"},
	"replace_world":      {"unpack", "warn_players", "save_world", "stop", "replace_world", "start", "health_check"},
}

var failAt = map[string]string{
	"image_pull_failed": "pull_image", "port_unavailable": "create_container", "start_failed": "start",
	"health_check_failed": "health_check", "stop_timeout": "stop", "archive_invalid": "unpack", "config_rolled_back": "health_check",
	"plugin_file_missing": "check_files", "plugin_file_conflict": "check_files",
}

func nameOf(user obj) string {
	if user == nil {
		return "system"
	}
	return user["username"].(string)
}

// newJob records a job without starting it. done runs after success.
func (m *mock) newJob(kind string, inst, vol obj, by string, state string, done func()) obj {
	steps := []obj{}
	for _, s := range jobSteps[kind] {
		steps = append(steps, obj{"name": s, "state": "pending", "message": nil})
	}
	j := obj{"id": newID(), "type": kind, "state": state, "progress": 0, "steps": steps, "host_id": nil,
		"instance_id": nil, "volume_id": nil, "batch_id": nil, "requested_by": by, "error": nil,
		"created_at": now(), "started_at": nil, "finished_at": nil}
	if inst != nil {
		j["instance_id"], j["host_id"], j["volume_id"] = inst["id"], inst["host_id"], inst["volume_id"]
	}
	if vol != nil {
		j["volume_id"], j["host_id"] = vol["id"], vol["host_id"]
	}
	m.add("jobs", j)
	if m.onDone == nil {
		m.onDone = map[string]func(){}
	}
	m.onDone[j["id"].(string)] = done
	return j
}

// available stops the request if the instance cannot take a job now.
func (m *mock) available(inst obj) {
	if inst["state"] == "removed" {
		stop(409, "wrong_state", "The instance was removed")
	}
	if inst["active_job_id"] != nil {
		stop(409, "instance_busy", "Another job is running on "+inst["name"].(string))
	}
	if m.find("hosts", inst["host_id"].(string))["status"] != "online" {
		stop(409, "host_offline", "The host is not reachable")
	}
}

// single starts one job on an instance.
func (m *mock) single(q *req, kind string, inst obj, done func()) obj {
	m.available(inst)
	j := m.newJob(kind, inst, nil, nameOf(q.user), "queued", done)
	inst["active_job_id"] = j["id"]
	m.audit("user", q.user, q.op, "instance", inst, "accepted")
	go m.runJob(j)
	return j
}

func (m *mock) setState(inst obj, state string) {
	inst["state"], inst["observed_at"], inst["players"], inst["usage"] = state, now(), nil, nil
	if p := m.players[inst["id"].(string)]; p != nil {
		p.Online = nil
	}
	if state == "running" {
		inst["players"] = obj{"online": 0, "max": 20}
		inst["usage"] = obj{"cpu_cores": 0.8, "memory_mb": 1900, "disk_used_mb": 850}
	}
	m.publish("instance", inst)
}

// runJob plays a job step by step and reports whether it succeeded.
func (m *mock) runJob(j obj) bool {
	m.mu.Lock()
	kind := j["type"].(string)
	var inst obj
	before := ""
	if id, ok := j["instance_id"].(string); ok {
		inst = m.find("instances", id)
		inst["active_job_id"] = j["id"]
		before = inst["state"].(string)
	}
	code := m.failNext[kind]
	delete(m.failNext, kind)
	j["state"], j["started_at"] = "running", now()
	if kind != "restore_backup" { // it drops what waits
		m.addPluginStep(j, inst)
		m.addSettingsSteps(j, inst)
	}
	steps := j["steps"].([]obj)
	target, found := failAt[code], false
	for _, s := range steps {
		found = found || s["name"] == target
	}
	m.publish("job", j)
	for i, s := range steps {
		skip := inst != nil && inst["kind"] == "proxy" && (s["name"] == "warn_players" || s["name"] == "save_world")
		if kind == "backup" || kind == "restore_backup" || kind == "restore_files" || kind == "replace_world" {
			running := []string{"warn_players", "save_world", "stop", "start", "health_check", "pause_saving", "resume_saving"}
			skip = skip || before == "stopped" && slices.Contains(running, s["name"].(string)) || inst["kind"] == "proxy" && strings.HasSuffix(s["name"].(string), "_saving")
		}
		if kind == "configure_instance" && before == "stopped" && slices.Contains([]string{"warn_players", "save_world", "stop"}, s["name"].(string)) {
			skip = true
		}
		if skip {
			s["state"] = "skipped"
			continue
		}
		s["state"] = "running"
		if inst != nil && s["name"] == "stop" {
			m.setState(inst, "stopping")
		} else if inst != nil && s["name"] == "start" {
			m.setState(inst, "starting")
		}
		m.publish("job", j)
		m.mu.Unlock()
		time.Sleep(m.step)
		for m.held.Load() {
			time.Sleep(5 * time.Millisecond)
		}
		m.mu.Lock()
		if code != "" && (s["name"] == target || !found) {
			s["state"] = "failed"
			j["state"], j["finished_at"] = "failed", now()
			j["error"] = obj{"code": code, "message": "Simulated failure: " + code,
				"log_tail": []string{"[Server thread/INFO]: Starting minecraft server", "[Server thread/ERROR]: Simulated failure"}}
			if inst != nil {
				if code == "config_rolled_back" && kind != "restore_backup" {
					m.pluginsFailed(inst)
					m.settingsDone(inst, steps, false)
				}
				inst["active_job_id"] = nil
				switch {
				case (kind == "deploy" || kind == "import") && before == "creating":
					m.discard(inst)
				case kind == "deploy": // a move, so it is still on its old host
					m.setState(inst, before)
				case kind == "backup":
					m.publish("instance", inst)
				case code == "stop_timeout" || code == "config_rolled_back":
					m.setState(inst, "running")
				case kind == "configure_instance" && before == "stopped":
					m.setState(inst, "stopped")
				case s["name"] == "health_check":
					m.setState(inst, "unhealthy")
				default:
					m.setState(inst, before)
				}
			}
			m.finished(j, "failed")
			m.mu.Unlock()
			return false
		}
		s["state"], j["progress"] = "succeeded", (i+1)*100/len(steps)
	}
	j["state"], j["finished_at"], j["progress"] = "succeeded", now(), 100
	if inst != nil {
		inst["active_job_id"] = nil
		switch kind {
		case "stop", "kill":
			m.setState(inst, "stopped")
		case "remove":
		case "backup": // nobody notices
			m.publish("instance", inst)
		case "restore_files":
			if inst["state"] != before { // or else nobody notices
				m.setState(inst, before)
			}
			m.publish("instance", inst)
		case "sync_plugins", "manage_players":
			m.setState(inst, before) // a stopped instance stays stopped
		case "restore_backup", "replace_world":
			m.setState(inst, map[bool]string{true: "stopped", false: "running"}[before == "stopped"])
		default:
			m.setState(inst, "running")
		}
	}
	if done := m.onDone[j["id"].(string)]; done != nil {
		done()
	}
	if inst != nil && slices.ContainsFunc(steps, func(s obj) bool { return s["name"] == "write_plugins" }) {
		m.pluginsApplied(inst)
	}
	if inst != nil && kind != "restore_backup" {
		m.settingsDone(inst, steps, true)
	}
	if inst != nil && slices.ContainsFunc(steps, func(s obj) bool { return s["name"] == "start" && s["state"] == "succeeded" }) {
		delete(m.oldBuild, inst["id"].(string))
	}
	m.finished(j, "succeeded")
	m.publish("updates", m.updates())
	m.mu.Unlock()
	return true
}

func (m *mock) finished(j obj, outcome string) {
	delete(m.onDone, j["id"].(string))
	if outcome == "failed" {
		m.dropBackup(j)
		m.returnImport(j)
		m.copyFailed(j)
	}
	if x := m.sharing[j["id"].(string)]; x != nil {
		delete(m.sharing, j["id"].(string))
		if outcome == "failed" {
			x.problem = j["error"].(obj)["message"]
		}
	} else if x, ok := m.shared[fmt.Sprint(j["instance_id"])]; ok && (j["type"] == "start" || j["type"] == "restart") {
		x.problem = nil
	}
	defer m.share()
	m.publish("job", j)
	var target obj
	kind := "instance"
	for _, i := range m.t["instances"] {
		if i["id"] == j["instance_id"] {
			target = i
		}
	}
	if j["volume_id"] == nil {
		kind = "host"
		for _, h := range m.t["hosts"] {
			if h["id"] == j["host_id"] {
				target = h
			}
		}
	} else if target == nil {
		kind = "volume"
		for _, v := range m.t["volumes"] {
			if v["id"] == j["volume_id"] {
				target = v
			}
		}
	}
	m.audit("system", nil, "job."+j["type"].(string), kind, target, outcome)
}

// discard forgets an instance whose deployment failed, with the volume it created.
func (m *mock) discard(inst obj) {
	for _, v := range m.t["volumes"] {
		if v["id"] == inst["volume_id"] {
			v["instance_id"], v["state"] = nil, "deleted"
			if inst["source"] == "existing_volume" {
				v["state"] = "retained"
			}
		}
	}
	m.removeInstance(inst)
}

func (m *mock) removeInstance(inst obj) {
	id := inst["id"]
	inst["volume_id"], inst["host_port"], inst["proxy_id"] = nil, nil, nil
	m.setState(inst, "removed")
	for _, p := range m.t["proxies"] {
		p["backends"] = without(p["backends"].([]obj), id)
	}
	m.drop("proxies", func(o obj) bool { return o["id"] == id })
	m.drop("schedules", func(o obj) bool { return o["target"].(obj)["id"] == id })
	for _, g := range m.t["groups"] {
		kept := []any{}
		for _, x := range g["instance_ids"].([]any) {
			if x != id {
				kept = append(kept, x)
			}
		}
		g["instance_ids"] = kept
	}
}

func without(backends []obj, id any) []obj {
	kept := []obj{}
	for _, b := range backends {
		if b["server_id"] != id {
			kept = append(kept, b)
		}
	}
	return kept
}

// batch runs jobs in order. All but a group backup stop at the first failure.
func (m *mock) batch(kind, label, by string, jobs []obj) obj {
	b := obj{"id": newID(), "kind": kind, "label": label, "state": "running", "jobs": jobs,
		"requested_by": by, "created_at": now(), "finished_at": nil, "rollback": nil}
	for _, j := range jobs {
		j["batch_id"] = b["id"]
	}
	m.add("batches", b)
	go func() {
		ok := true
		for _, j := range jobs {
			m.mu.Lock()
			skip := j["state"] == "canceled"
			if !ok && !skip && !slices.Contains([]string{"group_backup", "group_start", "group_stop"}, kind) {
				j["state"], j["finished_at"] = "skipped", now()
				skip = true
			}
			if skip {
				m.dropBackup(j)
				m.returnImport(j)
				if kind == "copy_server" && j["type"] == "deploy" {
					m.discard(m.find("instances", j["instance_id"].(string)))
				}
			}
			if !skip {
				inst := m.find("instances", j["instance_id"].(string))
				busy := inst["active_job_id"] != nil && inst["active_job_id"] != j["id"]
				code := map[bool]string{true: "instance_busy"}[busy]
				if m.find("hosts", j["host_id"].(string))["status"] != "online" {
					code = "host_offline"
				}
				if code != "" {
					j["state"], j["finished_at"] = "failed", now()
					j["error"] = obj{"code": code, "message": "Could not start: " + code, "log_tail": []string{}}
					m.finished(j, "failed")
					ok, skip = false, true
				} else {
					inst["active_job_id"] = j["id"]
				}
			}
			m.publish("batch", b)
			m.mu.Unlock()
			if !skip {
				ok = m.runJob(j)
			}
		}
		if !ok && (kind == "proxy_assignment" || kind == "change_version" || kind == "bedrock_players" || kind == "move_server") {
			m.undo(b, jobs)
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		b["finished_at"] = now()
		b["state"] = "succeeded"
		for _, j := range jobs {
			if j["state"] == "canceled" && b["state"] == "succeeded" {
				b["state"] = "canceled"
			} else if j["state"] == "failed" {
				b["state"] = "failed"
			}
		}
		m.publish("batch", b)
	}()
	return b
}

// groupJobs restarts, starts or stops the servers of a group.
func (m *mock) groupJobs(action string, g obj, by string) obj {
	ids := g["instance_ids"].([]any)
	if len(ids) == 0 {
		stop(409, "wrong_state", "The group is empty")
	}
	for _, b := range m.t["batches"] {
		if b["group_id_internal"] == g["id"] && b["state"] == "running" {
			stop(409, "instance_busy", "Another job is not finished on this group")
		}
	}
	jobs := []obj{}
	for _, id := range ids {
		inst := m.find("instances", id.(string))
		if off := inst["state"] == "stopped" || inst["state"] == "crashed"; off == (action == "start") || action == "restart" {
			jobs = append(jobs, m.newJob(action, inst, nil, by, "waiting", nil))
		}
	}
	if len(jobs) == 0 {
		stop(409, "wrong_state", "No server in the group needs this")
	}
	b := m.batch("group_"+action, g["name"].(string), by, jobs)
	b["group_id_internal"] = g["id"]
	return b
}

func (m *mock) runSchedule(s obj) {
	run := obj{"schedule_id_internal": s["id"], "due_at": now(), "outcome": "started", "reason": nil, "message": nil, "job_id": nil, "batch_id": nil}
	defer func() {
		if p := recover(); p != nil {
			e, ok := p.(problem)
			if !ok {
				panic(p)
			}
			run["outcome"], run["reason"] = "skipped", e.code
		}
		m.add("runs", run)
	}()
	t := s["target"].(obj)
	by := s["name"].(string)
	backup := s["action"] == "backup"
	m.audit("schedule", nil, s["action"].(string), "schedule", s, "accepted")
	if t["type"] == "group" && backup {
		run["batch_id"] = m.groupBackup(m.find("groups", t["id"].(string)), by, s)["id"]
		return
	}
	if s["action"] == "command" {
		ids := []any{t["id"]}
		if t["type"] == "group" {
			ids = m.find("groups", t["id"].(string))["instance_ids"].([]any)
		}
		ids = slices.DeleteFunc(slices.Clone(ids), func(id any) bool {
			inst := m.find("instances", id.(string))
			return inst["kind"] != "server" || inst["state"] != "running"
		})
		if len(ids) == 0 {
			stop(409, "wrong_state", "No server is running")
		}
		run["message"] = "There are 2 of a max of 20 players online"
		return
	}
	if t["type"] == "group" {
		run["batch_id"] = m.groupJobs(s["action"].(string), m.find("groups", t["id"].(string)), by)["id"]
		return
	}
	inst := m.find("instances", t["id"].(string))
	m.available(inst)
	if off := inst["state"] == "stopped" || inst["state"] == "crashed"; off && s["action"] == "stop" || !off && s["action"] == "start" {
		stop(409, "wrong_state", "There is nothing to do")
	}
	var j obj
	if backup {
		j = m.newBackup(inst, by, "queued", "scheduled", nil, s["id"], m.copyTo(s["storage_id"], s["keep_on_host"]))
	} else {
		j = m.newJob(s["action"].(string), inst, nil, by, "queued", nil)
	}
	inst["active_job_id"] = j["id"]
	run["job_id"] = j["id"]
	go m.runJob(j)
}

// undo puts everything back that a failed batch already changed.
func (m *mock) undo(b obj, jobs []obj) {
	m.mu.Lock()
	back := []obj{}
	if f := m.undoVersion[b["id"].(string)]; f != nil {
		if back = f(); len(back) == 0 {
			m.mu.Unlock()
			return
		}
	}
	b["rollback"] = "running"
	for _, j := range slices.Backward(jobs) {
		if b["kind"] == "change_version" || b["kind"] == "move_server" || j["state"] != "succeeded" || j["type"] == "sync_plugins" {
			continue
		}
		again := m.newJob(j["type"].(string), m.find("instances", j["instance_id"].(string)), nil, "system", "waiting", nil)
		back = append(back, again)
	}
	for _, j := range back {
		j["batch_id"] = b["id"]
	}
	b["jobs"] = append(slices.Clone(jobs), back...)
	m.publish("batch", b)
	m.mu.Unlock()
	result := "succeeded"
	for _, j := range back {
		if !m.runJob(j) {
			result = "failed"
		}
	}
	m.mu.Lock()
	b["rollback"] = result
	m.mu.Unlock()
}

// auditResults looks up what came of accepted requests that started a job. It
// is the job of the same server that was made at about the same time.
func (m *mock) auditResults() {
	at := func(o obj, field string) time.Time {
		t, _ := time.Parse(time.RFC3339Nano, o[field].(string))
		return t
	}
	for _, e := range m.t["audit"] {
		if e["outcome"] != "accepted" || e["target_type"] != "instance" {
			continue
		}
		for _, j := range m.t["jobs"] {
			if j["instance_id"] != e["target_id"] || at(e, "occurred_at").Sub(at(j, "created_at")).Abs() > 100*time.Millisecond {
				continue
			}
			e["result"] = "running"
			switch s := j["state"]; s {
			case "succeeded", "failed", "canceled":
				e["result"] = s
			case "skipped":
				e["result"] = "canceled"
			}
		}
	}
}
