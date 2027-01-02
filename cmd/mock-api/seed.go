package main

import (
	"time"

	"craftmatrix/internal/mocklog"
)

func user(name, role string, mfa bool) obj {
	return obj{"id": newID(), "username": name, "role": role, "servers": []obj{}, "mfa_enabled": mfa, "disabled": false, "created_at": now()}
}

func online() obj {
	return obj{"status": "online", "enrollment": nil, "agent_outdated": false, "agent_updatable": true, "agent_update": nil, "checks": []obj{{"name": "engine", "result": "pass", "message": nil},
		{"name": "memory_limits", "result": "warn", "message": "Memory limits cannot be enforced. Turn on cgroups v2 delegation for the agent's user."}}, "usage": obj{"cpu_cores": 2.1, "memory_mb": 12288, "disk_used_mb": 112000}, "last_seen_at": now(), "agent_version": "0.1.0-mock",
		"engine": obj{"name": "podman", "version": "4.9.3", "rootless": true},
		"capacity": obj{"cpu_count": 8, "memory_total_mb": 32768, "memory_free_mb": 20480, "memory_allocated_mb": 0, "memory_reserved_mb": 400,
			"disk_total_mb": 512000, "disk_free_mb": 400000, "used_ports": []int{22, 9443}}}
}

// Fixed ids, so that UI tests can refer to them.
const (
	hostA     = "00000000-0000-4000-8000-0000000000a1"
	hostB     = "00000000-0000-4000-8000-0000000000b1"
	imgServer = "00000000-0000-4000-8000-000000000101"
	imgProxy  = "00000000-0000-4000-8000-000000000102"
	tplPaper  = "00000000-0000-4000-8000-000000000201"
	tplFabric = "00000000-0000-4000-8000-000000000202"
	tplProxy  = "00000000-0000-4000-8000-000000000203"
	instProxy = "00000000-0000-4000-8000-000000000301"
	instLobby = "00000000-0000-4000-8000-000000000302"
	instSurv  = "00000000-0000-4000-8000-000000000303"
	groupAll  = "00000000-0000-4000-8000-000000000401"
	schedule  = "00000000-0000-4000-8000-000000000501"
	storageB2 = "00000000-0000-4000-8000-000000000601"
)

func (m *mock) seed() {
	m.t = map[string][]obj{}
	m.sessions, m.failNext, m.subs = map[string]*session{}, map[string]string{}, map[chan string]obj{}
	m.packs, m.offered = map[string]map[string]obj{}, map[string]obj{}
	m.packFiles = map[string]*packFile{}
	m.plugins, m.modpacks, m.staged, m.uploads = map[string][]obj{}, map[string]obj{}, map[string]obj{}, map[string]bool{}
	m.revisions, m.files, m.players = map[string][]obj{}, map[string]mocklog.Files{}, map[string]*mocklog.Players{}
	m.addons, m.newAddons = map[string]*mocklog.Addons{}, map[string][]byte{}
	m.saved = map[string]mocklog.Files{}
	m.backedUp, m.backupOf, m.madeBy = map[string][]obj{}, map[string]string{}, map[string]any{}
	m.copyOf, m.undoVersion = map[string]obj{}, map[string]func() []obj{}
	m.shared, m.sharing = map[string]*shared{}, map[string]*shared{}
	m.subnet, m.panel = "10.213.0.0/24", ""
	m.keep = obj{"log_days": 30, "metric_days": 30}
	m.limits = obj{"cpu_percent": 90, "memory_percent": 90, "disk_percent": 90, "min_tps": 15, "minutes": 5}
	m.temporary = map[string]bool{}
	m.trusted = map[string]any{}
	m.worldFrom, m.versionOf = map[string]obj{}, map[string]string{}
	m.archived, m.onDone, m.auditSeq = map[string]bool{}, map[string]func(){}, 0
	for _, r := range []string{"admin", "operator", "viewer"} {
		m.add("users", user(r, r, true))
	}
	// Runs one server, and sees nothing else.
	m.add("users", merge(user("friend", "limited", true), obj{"servers": []obj{{"instance_id": instSurv, "role": "admin"}}}))
	for i, id := range []string{hostA, hostB} {
		m.add("hosts", merge(obj{"id": id, "name": []string{"host-a", "host-b"}[i], "agent_address": []string{"192.0.2.10", "192.0.2.11"}[i],
			"agent_port": 9443, "private_address": []string{"10.8.0.10", "10.8.0.11"}[i], "backend_port_min": 25600, "backend_port_max": 25699,
			"network": obj{"mode": "shared", "public_key": nil, "endpoint": nil, "behind_firewall": false, "up_to_date": true}}, online()))
		m.t["hosts"][i]["agent_outdated"] = id == hostB
	}
	m.add("images", obj{"id": imgServer, "reference": "docker.io/itzg/minecraft-server:java21", "kind": "server"})
	m.add("images", obj{"id": imgProxy, "reference": "docker.io/itzg/mc-proxy:java21", "kind": "proxy"})
	m.add("images", obj{"id": imgBedrock, "reference": "docker.io/itzg/minecraft-bedrock-server:latest", "kind": "server"})
	tpl := func(id, name, kind, software string, version any, image string, mem int) {
		m.add("templates", obj{"id": id, "name": name, "kind": kind, "software": software, "minecraft_version": version, "image_id": image,
			"memory_mb": mem, "cpu_limit": nil, "stop_timeout_seconds": 120, "settings": obj{"max_players": 20}, "forwarding_mod": forwardingMod(software)})
	}
	tpl(tplPaper, "Paper 1.21.4", "server", "paper", "1.21.4", imgServer, 4096)
	tpl(tplFabric, "Fabric 1.21.4", "server", "fabric", "1.21.4", imgServer, 6144)
	tpl(tplBedrock, "Bedrock", "server", "bedrock", nil, imgBedrock, 2048)
	tpl(tplProxy, "Velocity", "proxy", "velocity", nil, imgProxy, 512)

	inst := func(id, name, tplID, host, exposure string, port, proxy any) {
		t, vol := m.find("templates", tplID), newID()
		m.add("volumes", obj{"id": vol, "host_id": host, "label": name, "state": "attached", "template_id": tplID,
			"minecraft_version": t["minecraft_version"], "size_mb": 850, "instance_id": id, "delete_after": nil, "created_at": now()})
		m.add("instances", obj{"id": id, "name": name, "kind": t["kind"], "software": t["software"], "minecraft_version": t["minecraft_version"],
			"host_id": host, "template_id": tplID, "volume_id": vol, "source": "new", "state": "running", "observed_at": now(),
			"memory_mb": t["memory_mb"], "cpu_limit": nil, "settings": t["settings"], "exposure": exposure, "host_port": port,
			"proxy_id": proxy, "players": obj{"online": 3, "max": 20}, "usage": obj{"cpu_cores": 0.8, "memory_mb": 1900, "disk_used_mb": 850}, "active_job_id": nil, "created_at": now()})
		m.newConfig(m.find("instances", id), "admin", 120)
		m.players[id] = &mocklog.Players{Operators: []string{"Alex"}, Online: []string{"Alex", ".Pocket_Sam", "Steve"}}
	}
	inst(instProxy, "main-proxy", tplProxy, hostA, "direct", 25565, nil)
	inst(instLobby, "lobby", tplPaper, hostA, "proxy_only", nil, instProxy)
	inst(instSurv, "survival", tplPaper, hostB, "proxy_only", 25600, instProxy)
	m.add("proxies", obj{"id": instProxy, "revision": 1, "applied_revision": 1, "forced_hosts": []any{}, "backends": []obj{
		{"id": newID(), "server_id": instLobby, "alias": "lobby", "default_order": 1}, {"id": newID(), "server_id": instSurv, "alias": "survival", "default_order": nil}}})
	m.seedPlugins()
	m.seedBackups()
	m.seedUpdates()
	m.seedAlerts()
	m.add("groups", obj{"id": groupAll, "name": "Everything", "instance_ids": []any{instLobby, instSurv, instProxy}})
	m.add("schedules", obj{"id": schedule, "name": "Nightly restart", "action": "restart", "command": nil, "keep": nil, "storage_id": nil, "keep_on_host": true, "target": obj{"type": "group", "id": groupAll}, "cron": "0 4 * * *",
		"timezone": "America/Chicago", "warning_seconds": 300, "enabled": true, "next_run_at": ts(time.Now().Add(12 * time.Hour)), "updated_by": "admin"})
}
