package main

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"craftmatrix/internal/mocklog"
)

// newBackup lists a backup and returns the job that makes it.
func (m *mock) newBackup(inst obj, by, state, origin string, note, scheduleID any, to obj) obj {
	b := m.add("backups", merge(obj{"id": newID(), "host_id": inst["host_id"], "instance_id": inst["id"], "volume_id": inst["volume_id"], "name": inst["name"],
		"kind": inst["kind"], "software": inst["software"], "minecraft_version": inst["minecraft_version"], "origin": origin, "note": note,
		"state": "creating", "size_bytes": nil, "delete_after": nil, "created_by": by, "created_at": now()}, to))
	id := b["id"].(string)
	j := m.newJob("backup", inst, nil, by, state, func() {
		b["state"], b["size_bytes"] = "ready", 412<<20
		if origin == "before_restore" || origin == "before_version_change" || origin == "before_world_change" {
			b["delete_after"] = ts(time.Now().AddDate(0, 0, 7))
		}
		m.backedUp[id] = slices.Clone(m.plugins[inst["volume_id"].(string)])
		m.saved[id] = m.files[inst["id"].(string)].Saved()
		m.prune(scheduleID, inst["volume_id"])
		m.startCopy(b)
	})
	m.backupOf[j["id"].(string)] = id
	if scheduleID != nil {
		m.madeBy[id] = scheduleID
	}
	return j
}

// prune drops what a schedule keeps no longer.
func (m *mock) prune(scheduleID, volumeID any) {
	for _, s := range m.t["schedules"] {
		if s["id"] != scheduleID || s["keep"] == nil {
			continue
		}
		left := toInt(s["keep"])
		for _, b := range slices.Backward(slices.Clone(m.t["backups"])) {
			if m.madeBy[b["id"].(string)] != scheduleID || b["volume_id"] != volumeID || b["state"] != "ready" {
				continue
			}
			if left--; left < 0 {
				m.drop("backups", func(o obj) bool { return o["id"] == b["id"] })
			}
		}
	}
}

// dropBackup forgets a backup whose job did not succeed.
func (m *mock) dropBackup(j obj) {
	if id, ok := m.backupOf[j["id"].(string)]; ok {
		m.drop("backups", func(o obj) bool { return o["id"] == id })
	}
}

func canBackUp(inst obj) bool {
	return slices.Contains([]string{"running", "unhealthy", "stopped", "crashed"}, inst["state"].(string))
}

func (m *mock) groupBackup(g obj, by string, s obj) obj {
	jobs := []obj{}
	for _, id := range g["instance_ids"].([]any) {
		if inst := m.find("instances", id.(string)); inst["state"] != "creating" && inst["state"] != "missing" {
			jobs = append(jobs, m.newBackup(inst, by, "waiting", "scheduled", nil, s["id"], m.copyTo(s["storage_id"], s["keep_on_host"])))
		}
	}
	if len(jobs) == 0 {
		stop(409, "wrong_state", "The group has nothing to back up")
	}
	return m.batch("group_backup", g["name"].(string), by, jobs)
}

func (m *mock) backupHandlers(h map[string]handlerFunc) {
	ready := func(q *req) obj {
		b := m.find("backups", q.id())
		if b["state"] != "ready" {
			stop(409, "wrong_state", "This backup is not ready")
		}
		return b
	}
	h["listBackups"] = func(*req) any {
		out := m.list("backups", nil)
		slices.Reverse(out["items"].([]obj))
		return out
	}
	h["createBackup"] = func(q *req) any {
		inst := m.find("instances", q.id())
		m.available(inst)
		if !canBackUp(inst) {
			stop(409, "wrong_state", inst["name"].(string)+" cannot be backed up while it is "+inst["state"].(string))
		}
		var note any
		if s, _ := q.in["note"].(string); strings.TrimSpace(s) != "" {
			note = strings.TrimSpace(s)
		}
		j := m.newBackup(inst, nameOf(q.user), "queued", "manual", note, nil, m.copyTo(q.in["storage_id"], q.in["keep_on_host"]))
		inst["active_job_id"] = j["id"]
		m.audit("user", q.user, q.op, "instance", inst, "accepted")
		go m.runJob(j)
		return j
	}
	h["deleteBackup"] = func(q *req) any {
		b := ready(q)
		m.audit("user", q.user, q.op, "backup", b, "succeeded")
		if b["on_host"] != false && m.find("hosts", b["host_id"].(string))["status"] != "online" {
			b["state"] = "deleting"
			return nil
		}
		m.drop("backups", func(o obj) bool { return o["id"] == b["id"] })
		return nil
	}
	h["downloadBackup"] = func(*req) any { return nil } // served by m.downloadBackup
	h["restoreBackup"] = func(q *req) any {
		b, inst := ready(q), m.find("instances", q.in["instance_id"].(string))
		if q.in["confirm_name"] != inst["name"] {
			stop(409, "confirmation_mismatch", "The name does not match")
		}
		if b["on_host"] == false && !copyReady(b) {
			stop(409, "wrong_state", "The backup has no file that is ready")
		}
		if inst["host_id"] != b["host_id"] && !copyReady(b) && m.find("hosts", b["host_id"].(string))["status"] != "online" {
			stop(409, "host_offline", "The host that has the backup is not reachable")
		}
		if inst["software"] != b["software"] {
			stop(409, "unsupported_software", "The backup is of another kind of server")
		}
		from, ok := b["minecraft_version"].(string)
		if ok && q.in["use_backup_version"] == true && from != inst["minecraft_version"] {
			return m.changeVersion(q, inst, from, nil, b, nil)
		}
		if ok {
			switch c := compareVersions(from, inst["minecraft_version"].(string)); {
			case c > 0:
				stop(409, "world_downgrade", "The backup was made with a newer Minecraft version")
			case c < 0 && q.in["accept_world_upgrade"] != true:
				stop(409, "world_upgrade_not_confirmed", "The backup is from Minecraft "+from)
			}
		}
		m.available(inst)
		if !canBackUp(inst) {
			stop(409, "wrong_state", inst["name"].(string)+" is "+inst["state"].(string))
		}
		by, jobs := nameOf(q.user), []obj{}
		if q.in["backup_first"] != false {
			jobs = append(jobs, m.newBackup(inst, by, "waiting", "before_restore", nil, nil, m.copyTo(nil, nil)))
		}
		jobs = append(jobs, m.newJob("restore_backup", inst, nil, by, "waiting", m.restored(inst, m.backedUp[b["id"].(string)])))
		m.audit("user", q.user, q.op, "instance", inst, "accepted")
		return m.batch("restore_backup", inst["name"].(string), by, jobs)
	}
}

func (m *mock) partHandlers(h map[string]handlerFunc) {
	look := func(q *req) (b obj, saved mocklog.Files) {
		if b = m.find("backups", q.id()); b["state"] != "ready" {
			stop(409, "wrong_state", "This backup is not ready")
		}
		if saved = m.saved[q.id()]; saved == nil {
			stop(409, "wrong_state", "This backup is only in "+b["copy"].(obj)["storage_name"].(string)+", and it was made before CraftMatrix kept a list of the files in it. You can still restore all of it, or download it")
		}
		return b, saved
	}
	h["listBackupFiles"] = func(q *req) any {
		b, saved := look(q)
		out, problem := m.files[b["instance_id"].(string)].SavedFolder(saved, q.URL.Query().Get("path"), b["created_at"].(string))
		if problem != "" {
			stop(404, "not_found", "There is no such folder in this backup")
		}
		return out
	}
	java := func(b obj) {
		if b["kind"] != "server" || b["software"] == "bedrock" {
			stop(409, "unsupported_software", "Only Java servers keep a file for each player")
		}
	}
	h["listBackupPlayers"] = func(q *req) any {
		b, _ := look(q)
		java(b)
		made, _ := time.Parse(time.RFC3339, b["created_at"].(string))
		items := []obj{}
		for _, p := range mocklog.SavedPlayers {
			var name any
			if p.Name != "" {
				name = p.Name
			}
			items = append(items, obj{"uuid": p.UUID, "name": name, "saved_at": ts(made.Add(-p.Ago))})
		}
		return obj{"items": items}
	}
	h["restoreBackupFiles"] = func(q *req) any {
		b, saved := look(q)
		inst := m.find("instances", b["instance_id"].(string))
		paths, _ := q.in["paths"].([]any)
		player, _ := q.in["player"].(string)
		if (len(paths) > 0) == (player != "") {
			stop(400, "invalid_request", "Choose either files or a player")
		}
		m.available(inst)
		if !canBackUp(inst) {
			stop(409, "wrong_state", inst["name"].(string)+" is "+inst["state"].(string))
		}
		world, restart := player != "", player == "" && q.in["restart"] != false
		takes := map[string]string{}
		if player != "" {
			java(b)
			file := "world/playerdata/" + player + ".dat"
			if !saved.Has(file) {
				stop(404, "not_found", "There is no such player in this backup")
			}
			takes[file] = file
		}
		for _, x := range paths {
			p := x.(string)
			if !saved.Has(p) {
				stop(404, "not_found", "There is no such file "+p+" in this backup")
			}
			takes[p] = p
			if p == "world" || strings.HasPrefix(p, "world/") {
				world = true
				if !restart && inst["state"] != "stopped" {
					stop(409, "wrong_state", p+" belongs to a world. A running server would write over it, so this needs a restart")
				}
			}
		}
		if from, ok := b["minecraft_version"].(string); ok && world && compareVersions(from, inst["minecraft_version"].(string)) > 0 {
			stop(409, "world_downgrade", "The backup was made with Minecraft "+from+", which is newer than "+inst["name"].(string))
		}
		by, jobs := nameOf(q.user), []obj{}
		if q.in["backup_first"] != false {
			jobs = append(jobs, m.newBackup(inst, by, "waiting", "before_restore", nil, nil, m.copyTo(nil, nil)))
		}
		j := m.newJob("restore_files", inst, nil, by, "waiting", func() { m.files[inst["id"].(string)].PutBack(saved, takes) })
		steps := []string{"restore_files"}
		if restart {
			steps = []string{"warn_players", "save_world", "stop", "restore_files", "start", "health_check"}
		}
		for _, s := range steps {
			j["steps"] = append(j["steps"].([]obj), obj{"name": s, "state": "pending", "message": nil})
		}
		m.audit("user", q.user, q.op, "instance", inst, "accepted")
		return m.batch("restore_backup", inst["name"].(string), by, append(jobs, j))
	}
}

func (m *mock) downloadBackup(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Disposition", `attachment; filename="backup.tar.gz"`)
	mocklog.Archive(w)
}

func (m *mock) seedBackups() {
	add := func(instance string, days int, origin, by string, note, version any, mb int, to obj) {
		i := m.find("instances", instance)
		id := fmt.Sprintf("00000000-0000-4000-8000-%012d", 900+len(m.t["backups"]))
		b := m.add("backups", merge(obj{"id": id, "host_id": i["host_id"], "instance_id": i["id"], "volume_id": i["volume_id"], "name": i["name"],
			"kind": i["kind"], "software": i["software"], "minecraft_version": version, "origin": origin, "note": note, "state": "ready", "size_bytes": mb << 20,
			"delete_after": nil, "created_by": by, "created_at": ts(time.Now().AddDate(0, 0, -days))}, to))
		m.backedUp[b["id"].(string)] = slices.Clone(m.plugins[i["volume_id"].(string)])
		// Somebody has changed a few files since.
		saved := m.files[instance].Saved()
		saved["bukkit.yml"]["current"] = "settings:\n  allow-end: true\n  shutdown-message: See you soon\n"
		saved["plugins/Demo/config.yml"]["current"] = "greeting: Welcome back\nworlds:\n  - world\n"
		for p, text := range map[string]string{"plugins/Shop/config.yml": "currency: emerald\n", "plugins/Shop/prices.yml": "diamond: 12\nbread: 1\n"} {
			saved[p] = map[string]string{"current": text}
		}
		if b["on_host"] != false { // or else it is from before there were lists
			m.saved[b["id"].(string)] = saved
		}
	}
	m.add("backup_storage", obj{"id": storageB2, "name": "Backblaze", "provider": "backblaze", "endpoint": "https://s3.us-west-004.backblazeb2.com", "region": "us-west-004",
		"bucket": "example-backups", "prefix": "", "access_key_id": "004a1b2c3d4e5f60000000001", "upload_limit_mbit": 50, "created_at": now()})
	copied := func(onHost bool) obj {
		to := m.copyTo(storageB2, onHost)
		to["copy"].(obj)["state"], to["on_host"] = "ready", onHost
		return to
	}
	add(instLobby, 9, "manual", "admin", "Before the new spawn", "1.21.1", 388, m.copyTo(nil, nil))
	add(instProxy, 2, "scheduled", "Nightly backup", nil, nil, 24, copied(false))
	add(instSurv, 1, "scheduled", "Nightly backup", nil, "1.21.4", 2914, m.copyTo(nil, nil))
	add(instLobby, 1, "scheduled", "Nightly backup", nil, "1.21.4", 409, copied(true))
}
