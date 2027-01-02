package main

import (
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"craftmatrix/internal/mocklog"

	"github.com/robfig/cron/v3"
)

func orDefault(in obj, key string, def any) any {
	if v, ok := in[key]; ok && v != nil {
		return v
	}
	return def
}

func (m *mock) list(table string, keep func(obj) bool) obj {
	items := []obj{}
	for _, o := range m.t[table] {
		if keep == nil || keep(o) {
			items = append(items, o)
		}
	}
	return obj{"items": items}
}

// page returns newest first. The cursor is simply an offset.
func (m *mock) page(q *req, table string, keep func(obj) bool) obj {
	all := m.list(table, keep)["items"].([]obj)
	slices.Reverse(all)
	return paged(q, all)
}

func paged(q *req, all []obj) obj {
	limit, start := 50, 0
	if n, err := strconv.Atoi(q.URL.Query().Get("limit")); err == nil {
		limit = n
	}
	if n, err := strconv.Atoi(q.URL.Query().Get("cursor")); err == nil && n >= 0 {
		start = min(n, len(all))
	}
	end := min(start+limit, len(all))
	var next any
	if end < len(all) {
		next = strconv.Itoa(end)
	}
	return obj{"items": all[start:end], "next_cursor": next}
}

func matches(q *req, o obj, fields map[string]string) bool {
	for param, field := range fields {
		if v := q.URL.Query().Get(param); v != "" && fmt.Sprint(o[field]) != v {
			return false
		}
	}
	return true
}

func confirmName(q *req, want any) {
	if q.URL.Query().Get("confirm_name") != want {
		stop(409, "confirmation_mismatch", "The name does not match")
	}
}

func (m *mock) lastAdmin(u obj) {
	for _, o := range m.t["users"] {
		if o["id"] != u["id"] && o["role"] == "admin" && o["disabled"] == false {
			return
		}
	}
	if u["role"] == "admin" {
		stop(409, "last_admin", "This is the last active admin")
	}
}

func (m *mock) hostView(h obj) obj {
	if c, ok := h["capacity"].(obj); ok {
		sum := 0
		for _, i := range m.t["instances"] {
			if i["host_id"] == h["id"] && i["state"] != "removed" {
				sum += toInt(i["memory_mb"])
			}
		}
		c["memory_allocated_mb"] = sum
	}
	return h
}

func toInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	}
	return 0
}

func (m *mock) problems(h obj, memory int, port any, diskMB int) []string {
	out := []string{}
	if h["status"] != "online" {
		return append(out, "host_offline")
	}
	c := m.hostView(h)["capacity"].(obj)
	if toInt(c["memory_total_mb"])-toInt(c["memory_reserved_mb"])-toInt(c["memory_allocated_mb"]) < memory {
		out = append(out, "not_enough_memory")
	}
	if toInt(c["disk_free_mb"]) < diskMB {
		out = append(out, "not_enough_disk")
	}
	if port != nil {
		for _, i := range m.t["instances"] {
			if i["host_id"] == h["id"] && i["host_port"] != nil && toInt(i["host_port"]) == toInt(port) {
				return append(out, "port_used")
			}
			if b, ok := m.proxyBedrock(i); ok && i["host_id"] == h["id"] && toInt(b["port"]) == toInt(port) {
				return append(out, "port_used")
			}
		}
	}
	return out
}

// create handles both deployInstance and deployImport.
func (m *mock) create(q *req, hostID, kind, source string, vol obj) obj {
	inst, proxy := m.insert(q, q.in, hostID, source, vol)
	if proxy == nil {
		return obj{"instance": inst, "job": m.single(q, kind, inst, nil), "batch": nil}
	}
	by := nameOf(q.user)
	first := m.newJob(kind, inst, nil, by, "waiting", func() { m.lockForwardingMod(inst, true) })
	m.audit("user", q.user, q.op, "instance", inst, "accepted")
	second := m.proxyJob(proxy, by, func() { m.attach(proxy, inst, q.in["proxy"].(obj)) })
	b := m.batch("deploy_with_proxy", inst["name"].(string), by, []obj{first, second})
	return obj{"instance": inst, "job": first, "batch": b}
}

// createWithProxy also makes a proxy for the server. Everything that can fail
// is checked before the first of them is stored.
func (m *mock) createWithProxy(q *req, vol obj) obj {
	n, hostID := q.in["new_proxy"].(obj), q.in["host_id"].(string)
	host, tpl, server := m.find("hosts", hostID), m.find("templates", n["template_id"].(string)), m.find("templates", q.in["template_id"].(string))
	bedrock := n["bedrock"].(obj)
	switch {
	case q.in["proxy"] != nil:
		stop(400, "invalid_request", "Give either a proxy to join or a new one")
	case q.in["exposure"] != "proxy_only" || tpl["kind"] != "proxy" || server["kind"] != "server":
		stop(409, "wrong_state", "This needs a server behind a proxy, and the template of a proxy")
	case server["software"] == "bedrock":
		stop(409, "unsupported_software", "This server type and version cannot run behind a proxy")
	case q.in["eula_accepted"] != true:
		stop(409, "eula_not_accepted", "Accept the Minecraft EULA first")
	case host["agent_outdated"] == true:
		stop(409, "agent_outdated", "The agent on this host has to be updated before it can start a proxy for Bedrock players. Do that on the host's page")
	case n["name"] == q.in["name"]:
		stop(409, "name_taken", "The proxy needs another name than the server")
	case q.in["name"] == "try":
		stop(409, "name_taken", "Velocity uses the name try itself")
	}
	m.unique("instances", "name", q.in["name"], nil)
	memory := max(768, toInt(tpl["memory_mb"]))
	if slices.Contains(m.problems(host, 0, bedrock["port"], 0), "port_used") || toInt(bedrock["port"]) == toInt(n["host_port"]) {
		stop(409, "port_unavailable", "Another server has the port for Bedrock players")
	}
	if len(m.problems(host, memory+toInt(orDefault(q.in, "memory_mb", server["memory_mb"])), n["host_port"], 0)) > 0 {
		stop(409, "insufficient_capacity", "The host cannot fit both")
	}
	settings := obj{}
	own, _ := q.in["settings"].(obj)
	for _, name := range []string{"motd", "max_players"} {
		if own[name] != nil {
			settings[name] = own[name]
		}
	}
	if n["lan_visible"] == true {
		settings["lan_visible"] = true
	}
	front, _ := m.insert(q, obj{"name": n["name"], "template_id": tpl["id"], "exposure": "direct", "host_port": n["host_port"], "memory_mb": memory, "settings": settings}, hostID, "new", nil)
	proxy := m.find("proxies", front["id"].(string))
	proxy["bedrock"] = bedrock
	source := "new"
	if vol != nil {
		source = "existing_volume"
	}
	inst, _ := m.insert(q, q.in, hostID, source, vol)
	by := nameOf(q.user)
	first := m.newJob("deploy", front, nil, by, "waiting", func() {
		m.plugins[front["volume_id"].(string)] = geyserPlugins(bedrock["console_players"] == true)
	})
	second := m.newJob("deploy", inst, nil, by, "waiting", func() { m.lockForwardingMod(inst, true) })
	third := m.proxyJob(proxy, by, func() { m.attach(proxy, inst, obj{"proxy_id": front["id"], "alias": inst["name"], "landing": true}) })
	m.audit("user", q.user, q.op, "instance", front, "accepted")
	m.audit("user", q.user, q.op, "instance", inst, "accepted")
	b := m.batch("deploy_with_proxy", inst["name"].(string), by, []obj{first, second, third})
	return obj{"instance": inst, "job": second, "batch": b}
}

// insert stores a new instance. It also returns the proxy that it joins.
func (m *mock) insert(q *req, in obj, hostID, source string, vol obj) (obj, obj) {
	m.unique("instances", "name", in["name"], nil)
	tpl, host := m.find("templates", in["template_id"].(string)), m.find("hosts", hostID)
	if tpl["kind"] == "server" && in["eula_accepted"] != true {
		stop(409, "eula_not_accepted", "Accept the Minecraft EULA first")
	}
	direct := in["exposure"] == "direct"
	port := in["host_port"]
	if direct && port == nil {
		stop(400, "invalid_request", "Direct exposure needs host_port")
	}
	if !direct {
		port = nil
		if tpl["kind"] == "proxy" {
			stop(409, "wrong_state", "A proxy needs direct exposure")
		}
	}
	version := tpl["minecraft_version"]
	if tpl["software"] == "bedrock" {
		if version == nil {
			version = newestBedrock
		}
		if !direct {
			stop(409, "unsupported_software", "A Bedrock server needs direct exposure")
		}
		if host["agent_outdated"] == true {
			stop(409, "agent_outdated", "The agent on this host has to be updated before it can run Bedrock servers. Do that on the host's page")
		}
		if ops, _ := in["initial_operators"].([]any); len(ops) > 0 {
			stop(400, "invalid_request", "A Bedrock player has to join once before they can become an operator")
		}
		checkBedrock(orDefault(in, "settings", tpl["settings"]).(obj))
	}
	join, _ := in["proxy"].(obj)
	if join != nil && direct {
		stop(409, "wrong_state", "A server behind a proxy must be proxy_only")
	}
	memory := orDefault(in, "memory_mb", tpl["memory_mb"])
	for _, p := range m.problems(host, toInt(memory), port, 0) {
		code := map[string]string{"host_offline": "host_offline", "port_used": "port_unavailable"}[p]
		if code == "" {
			code = "insufficient_capacity"
		}
		stop(409, code, "The host cannot fit this instance: "+p)
	}
	var proxy obj
	if join != nil {
		proxy = m.find("proxies", join["proxy_id"].(string))
		m.available(m.find("instances", proxy["id"].(string)))
		if strings.EqualFold(join["alias"].(string), "try") {
			stop(409, "name_taken", "Velocity uses the name try itself")
		}
		if join["entry"] == nil && backend(proxy, "alias", join["alias"]) != nil {
			stop(409, "name_taken", "That name is already used on this proxy")
		}
	}
	inst := obj{"id": newID(), "name": in["name"], "kind": tpl["kind"], "software": tpl["software"],
		"minecraft_version": version, "host_id": hostID, "template_id": tpl["id"], "volume_id": nil,
		"source": source, "state": "creating", "observed_at": nil, "memory_mb": memory,
		"cpu_limit": orDefault(in, "cpu_limit", tpl["cpu_limit"]), "settings": orDefault(in, "settings", tpl["settings"]),
		"exposure": in["exposure"], "host_port": port, "proxy_id": nil, "players": nil, "usage": nil, "active_job_id": nil, "created_at": now()}
	if vol == nil {
		vol = m.add("volumes", obj{"id": newID(), "host_id": hostID, "label": in["name"], "created_at": now(),
			"template_id": tpl["id"], "minecraft_version": version, "size_mb": 850, "delete_after": nil})
	}
	vol["state"], vol["instance_id"], inst["volume_id"] = "attached", inst["id"], vol["id"]
	checkSettings(inst["settings"].(obj), tpl["kind"], nil)
	m.add("instances", inst)
	m.newConfig(inst, nameOf(q.user), tpl["stop_timeout_seconds"])
	m.players[inst["id"].(string)] = &mocklog.Players{Whitelist: mocklog.Strings(in["initial_whitelist"]), Operators: mocklog.Strings(in["initial_operators"])}
	if tpl["software"] == "bedrock" {
		m.addons[inst["id"].(string)] = &mocklog.Addons{}
	} else if tpl["kind"] == "server" {
		m.shared[inst["id"].(string)] = m.shareAll()
	}
	if tpl["kind"] == "proxy" {
		m.add("proxies", obj{"id": inst["id"], "revision": 1, "applied_revision": 1, "backends": []obj{}, "forced_hosts": []any{}})
	}
	return inst, proxy
}

func (m *mock) proxyJob(proxy obj, by string, apply func()) obj {
	proxy["revision"] = toInt(proxy["revision"]) + 1
	rev := proxy["revision"]
	return m.newJob("configure_proxy", m.find("instances", proxy["id"].(string)), nil, by, "waiting", func() {
		apply()
		proxy["applied_revision"] = rev
	})
}

func forwardingMod(software any) any {
	switch software {
	case "fabric":
		return "fabricproxy-lite"
	case "forge", "neoforge":
		return "proxy-compatible-forge"
	}
	return nil
}

func (m *mock) template(in obj) obj {
	m.find("images", in["image_id"].(string))
	if in["software"] == "bedrock" {
		checkBedrock(orDefault(in, "settings", obj{}).(obj))
	} else if in["kind"] == "server" && orDefault(in, "minecraft_version", nil) == nil {
		stop(400, "invalid_request", "Servers need minecraft_version")
	}
	if (in["kind"] == "proxy") != (in["software"] == "velocity") {
		stop(400, "invalid_request", "The software does not match the kind")
	}
	oldest := map[string]string{"paper": "1.13", "fabric": "1.13", "forge": "1.14", "neoforge": "1.20.1"}[in["software"].(string)]
	if oldest != "" && compareVersions(in["minecraft_version"].(string), oldest) < 0 {
		stop(409, "unsupported_software", "The oldest supported version is "+oldest)
	}
	return obj{"name": in["name"], "kind": in["kind"], "software": in["software"],
		"minecraft_version": orDefault(in, "minecraft_version", nil), "image_id": in["image_id"], "memory_mb": in["memory_mb"],
		"cpu_limit": orDefault(in, "cpu_limit", nil), "stop_timeout_seconds": orDefault(in, "stop_timeout_seconds", 120),
		"settings": orDefault(in, "settings", obj{}), "forwarding_mod": forwardingMod(in["software"])}
}

func (m *mock) schedule(q *req) obj {
	in, t := q.in, q.in["target"].(obj)
	m.find(t["type"].(string)+"s", t["id"].(string))
	loc, err := time.LoadLocation(in["timezone"].(string))
	if err != nil {
		stop(400, "invalid_request", "Unknown time zone")
	}
	c, err := cron.ParseStandard(in["cron"].(string))
	if err != nil {
		stop(400, "invalid_request", "Bad cron expression: "+err.Error())
	}
	action, keep := orDefault(in, "action", "restart"), in["keep"]
	if action != "backup" {
		keep = nil
	} else if keep == nil {
		stop(400, "invalid_request", "Say how many backups to keep")
	}
	storage, onHost := in["storage_id"], in["keep_on_host"] != false
	if action != "backup" {
		storage = nil
	}
	command := in["command"]
	if action != "command" {
		command = nil
	} else if !m.sees(q.user, rank["admin"], "schedule", in) {
		stop(403, "forbidden", "Only Admins can schedule commands")
	} else if command == nil {
		stop(400, "invalid_request", "Say which command to send")
	} else if t["type"] == "instance" && m.find("instances", t["id"].(string))["kind"] != "server" {
		stop(400, "invalid_request", "Only servers take commands, not proxies")
	}
	if storage == nil {
		onHost = true
	} else {
		m.find("backup_storage", storage.(string))
	}
	enabled := orDefault(in, "enabled", true)
	var next any
	if enabled == true {
		next = ts(c.Next(time.Now().In(loc)))
	}
	return obj{"name": in["name"], "action": action, "command": command, "keep": keep, "storage_id": storage, "keep_on_host": onHost, "target": t, "cron": in["cron"], "timezone": in["timezone"], "enabled": enabled,
		"warning_seconds": orDefault(in, "warning_seconds", 300), "next_run_at": next, "updated_by": nameOf(q.user)}
}

func (m *mock) group(in obj) obj {
	for _, id := range in["instance_ids"].([]any) {
		if m.find("instances", id.(string))["state"] == "removed" {
			stop(409, "wrong_state", "A member was removed")
		}
	}
	return obj{"name": in["name"], "instance_ids": in["instance_ids"]}
}

func merge(dst, src obj) obj {
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

// forgetDevices makes the devices of a user ask for a code again, except one.
func (m *mock) forgetDevices(user obj, except string) {
	maps.DeleteFunc(m.trusted, func(token string, id any) bool { return id == user["id"] && token != except })
}

func (m *mock) handlers() map[string]handlerFunc {
	h := map[string]handlerFunc{}

	// Identity and audit
	h["getSetupStatus"] = func(*req) any { return obj{"needed": false} }
	h["createFirstAdmin"] = func(*req) any { stop(409, "conflict", "An admin already exists"); return nil }
	h["login"] = func(q *req) any {
		for _, u := range m.t["users"] {
			if u["username"] == q.in["username"] && u["disabled"] == false && q.in["password"] == mockPassword {
				return m.startSession(q, u)
			}
		}
		stop(401, "unauthenticated", "Wrong user name or password")
		return nil
	}
	h["verifyMfa"] = func(q *req) any {
		if q.in["code"] != mockCode {
			stop(401, "unauthenticated", "Wrong code")
		}
		s := m.sessionOf(q.Request)
		if q.user["mfa_enabled"] != true {
			stop(409, "wrong_state", "Set up multi-factor authentication first")
		}
		s.mfa = true
		if q.in["trust_device"] == true {
			token := newID()
			m.trusted[token] = q.user["id"]
			http.SetCookie(q.w, &http.Cookie{Name: "cm_trusted_device", Value: token, Path: "/api/v1/auth", MaxAge: 30 * 24 * 60 * 60, HttpOnly: true, SameSite: http.SameSiteStrictMode})
		}
		m.audit("user", q.user, "login", "user", q.user, "succeeded")
		return m.view(s)
	}
	h["startMfaEnrollment"] = func(q *req) any {
		return obj{"secret": "JBSWY3DPEHPK3PXP", "otpauth_uri": "otpauth://totp/CraftMatrix:" + nameOf(q.user) + "?secret=JBSWY3DPEHPK3PXP&issuer=CraftMatrix"}
	}
	h["confirmMfaEnrollment"] = func(q *req) any {
		if q.in["code"] != mockCode {
			stop(401, "unauthenticated", "Wrong code")
		}
		q.user["mfa_enabled"] = true
		m.sessionOf(q.Request).mfa = true
		return obj{"recovery_codes": []string{"mock-aaaa-1111", "mock-bbbb-2222"}}
	}
	h["forgetTrustedDevices"] = func(q *req) any {
		m.forgetDevices(q.user, "")
		m.audit("user", q.user, q.op, "user", q.user, "succeeded")
		return nil
	}
	h["getSession"] = func(q *req) any { return m.view(m.sessionOf(q.Request)) }
	h["logout"] = func(q *req) any {
		c, _ := q.Cookie("cm_session")
		delete(m.sessions, c.Value)
		return nil
	}
	h["changeOwnPassword"] = func(q *req) any {
		if q.in["current_password"] != mockPassword {
			stop(401, "unauthenticated", "Wrong password")
		}
		delete(m.temporary, q.user["id"].(string))
		this := ""
		if c, err := q.Cookie("cm_trusted_device"); err == nil {
			this = c.Value
		}
		m.forgetDevices(q.user, this)
		return nil // the mock keeps its fixed password
	}
	h["listUsers"] = func(*req) any { return m.list("users", nil) }
	h["createUser"] = func(q *req) any {
		m.unique("users", "username", q.in["username"], nil)
		servers := m.servers(q.in, q.in["role"])
		u := m.add("users", merge(user(q.in["username"].(string), q.in["role"].(string), false), obj{"servers": servers}))
		m.temporary[u["id"].(string)] = true
		m.audit("user", q.user, q.op, "user", u, "succeeded")
		return u
	}
	h["updateUser"] = func(q *req) any {
		u := m.find("users", q.id())
		if q.in["disabled"] == true || q.in["role"] != nil && q.in["role"] != "admin" {
			m.lastAdmin(u)
		}
		if q.in["disabled"] == true {
			m.forgetDevices(u, "")
		}
		if role := orDefault(q.in, "role", u["role"]); q.in["servers"] != nil || role == "admin" {
			q.in["servers"] = m.servers(q.in, role)
		}
		m.audit("user", q.user, q.op, "user", u, "succeeded")
		return merge(u, q.in)
	}
	h["deleteUser"] = func(q *req) any {
		u := m.find("users", q.id())
		m.lastAdmin(u)
		m.audit("user", q.user, q.op, "user", u, "succeeded")
		m.drop("users", func(o obj) bool { return o["id"] == q.id() })
		return nil
	}
	h["resetUserCredentials"] = func(q *req) any {
		u := m.find("users", q.id())
		if q.in["clear_mfa"] == true {
			u["mfa_enabled"] = false
		}
		m.temporary[q.id()] = true
		m.forgetDevices(u, "")
		maps.DeleteFunc(m.sessions, func(_ string, s *session) bool { return s.user["id"] == u["id"] })
		m.audit("user", q.user, q.op, "user", u, "succeeded")
		return nil
	}
	h["listAuditEvents"] = func(q *req) any {
		from, to := q.URL.Query().Get("from"), q.URL.Query().Get("to")
		m.auditResults()
		return m.page(q, "audit", func(o obj) bool {
			at, _ := time.Parse(time.RFC3339Nano, o["occurred_at"].(string))
			if t, err := time.Parse(time.RFC3339, from); err == nil && at.Before(t) {
				return false
			}
			if t, err := time.Parse(time.RFC3339, to); err == nil && at.After(t) {
				return false
			}
			return matches(q, o, map[string]string{"actor_id": "actor_id", "target_id": "target_id", "action": "action"})
		})
	}

	// Hosts
	h["listHosts"] = func(*req) any {
		for _, o := range m.t["hosts"] {
			m.hostView(o)
		}
		return m.list("hosts", nil)
	}
	h["createHost"] = func(q *req) any {
		m.unique("hosts", "name", q.in["name"], nil)
		host := m.newHost(q)
		m.audit("user", q.user, q.op, "host", host, "succeeded")
		return m.openEnrollment(q, host)
	}
	h["getHost"] = func(q *req) any { return m.hostView(m.find("hosts", q.id())) }
	h["updateHost"] = func(q *req) any {
		host := m.find("hosts", q.id())
		if q.in["name"] != nil {
			m.unique("hosts", "name", q.in["name"], q.id())
		}
		if n := host["network"].(obj); n["mode"] == "wireguard" && q.in["private_address"] != nil {
			stop(400, "invalid_request", "The control plane picks the address for WireGuard")
		} else if e, ok := q.in["wireguard_endpoint"]; ok {
			if n["mode"] != "wireguard" {
				stop(400, "invalid_request", "This host does not use WireGuard")
			}
			if n["endpoint"] = e; e == nil {
				n["endpoint"] = fmt.Sprintf("%s:51820", orDefault(q.in, "agent_address", host["agent_address"]))
			}
			delete(q.in, "wireguard_endpoint")
		}
		if v, ok := q.in["behind_firewall"].(bool); ok {
			n := host["network"].(obj)
			if v && n["mode"] != "wireguard" {
				stop(400, "invalid_request", "A host behind a firewall needs WireGuard")
			}
			if n["behind_firewall"] = v; v {
				n["endpoint"] = nil
			}
			delete(q.in, "behind_firewall")
		}
		return merge(host, q.in)
	}
	h["deleteHost"] = func(q *req) any {
		host := m.find("hosts", q.id())
		for _, i := range m.t["instances"] {
			if i["host_id"] == q.id() && i["state"] != "removed" {
				stop(409, "host_not_empty", "The host still has instances")
			}
		}
		for _, v := range m.t["volumes"] {
			if v["host_id"] == q.id() && v["state"] != "deleted" && q.URL.Query().Get("abandon_volumes") != "true" {
				stop(409, "host_not_empty", "The host still has retained volumes")
			}
		}
		for _, b := range m.t["backups"] {
			if b["host_id"] == q.id() && !copyReady(b) && q.URL.Query().Get("abandon_volumes") != "true" {
				stop(409, "host_not_empty", "The host still has backups")
			}
		}
		m.audit("user", q.user, q.op, "host", host, "succeeded")
		m.drop("backups", func(o obj) bool { return o["host_id"] == q.id() && !copyReady(o) })
		for _, b := range m.t["backups"] {
			if b["host_id"] == q.id() {
				b["on_host"] = false
			}
		}
		m.drop("hosts", func(o obj) bool { return o["id"] == q.id() })
		m.drop("volumes", func(o obj) bool { return o["host_id"] == q.id() })
		return nil
	}
	h["renewEnrollmentToken"] = func(q *req) any { return m.openEnrollment(q, m.find("hosts", q.id())) }
	m.wireguardHandlers(h)
	h["getInstallCommand"] = func(q *req) any { return m.installCommand(q.Request, m.find("hosts", q.id())) }
	h["updateAgent"] = m.updateAgent
	h["downloadInstallFile"] = func(*req) any { return nil } // served by m.installFile
	h["enrollHost"] = func(q *req) any {
		host := m.find("hosts", q.id())
		if code := m.tryEnroll(host); code != "" {
			stop(409, code, "Simulated failure: "+code)
		}
		m.audit("user", q.user, q.op, "host", host, "succeeded")
		return m.hostView(host)
	}

	// Catalog
	h["listImages"] = func(*req) any { return m.list("images", nil) }
	h["approveImage"] = func(q *req) any {
		m.unique("images", "reference", q.in["reference"], nil)
		return m.add("images", obj{"id": newID(), "reference": q.in["reference"], "kind": q.in["kind"]})
	}
	h["deleteImage"] = func(q *req) any {
		m.find("images", q.id())
		for _, t := range m.t["templates"] {
			if t["image_id"] == q.id() {
				stop(409, "in_use", "A template uses this image")
			}
		}
		m.drop("images", func(o obj) bool { return o["id"] == q.id() })
		return nil
	}
	h["listTemplates"] = func(*req) any {
		return m.list("templates", func(o obj) bool { return !m.archived[o["id"].(string)] })
	}
	h["createTemplate"] = func(q *req) any {
		m.unique("templates", "name", q.in["name"], nil)
		return m.add("templates", merge(obj{"id": newID()}, m.template(q.in)))
	}
	h["replaceTemplate"] = func(q *req) any {
		t := m.find("templates", q.id())
		m.unique("templates", "name", q.in["name"], q.id())
		return merge(t, m.template(q.in))
	}
	h["archiveTemplate"] = func(q *req) any {
		m.find("templates", q.id())
		m.archived[q.id()] = true
		return nil
	}
	h["checkPlacement"] = func(q *req) any {
		items := []obj{}
		for _, host := range m.t["hosts"] {
			p := m.problems(host, toInt(q.in["memory_mb"]), q.in["host_port"], toInt(q.in["disk_mb"]))
			items = append(items, obj{"host_id": host["id"], "fits": len(p) == 0, "problems": p})
		}
		return obj{"items": items}
	}

	// Instances
	h["listInstances"] = func(q *req) any {
		return m.list("instances", func(o obj) bool {
			return o["state"] != "removed" && matches(q, o, map[string]string{"host_id": "host_id", "kind": "kind"})
		})
	}
	h["getInstance"] = func(q *req) any { return m.find("instances", q.id()) }
	h["deployInstance"] = func(q *req) any {
		id, ok := q.in["volume_id"].(string)
		if !ok {
			list, _ := q.in["addons"].([]any)
			for _, a := range list {
				if m.newAddons[a.(obj)["sha256"].(string)] == nil {
					stop(409, "wrong_state", a.(obj)["file_name"].(string)+" is no longer here, because files are only kept for a day. Choose it again")
				}
			}
			if len(list) > 0 && m.find("templates", q.in["template_id"].(string))["software"] != "bedrock" {
				stop(409, "unsupported_software", "Only Bedrock servers have add-ons")
			}
			if q.in["new_proxy"] != nil {
				return m.createWithProxy(q, nil)
			}
			out := m.create(q, q.in["host_id"].(string), "deploy", "new", nil)
			m.firstAddons(q.in, out["job"].(obj), m.addons[out["instance"].(obj)["id"].(string)])
			return out
		}
		v, tpl := m.find("volumes", id), m.find("templates", q.in["template_id"].(string))
		if v["state"] != "retained" || v["host_id"] != q.in["host_id"] {
			stop(409, "wrong_state", "The volume is not free on this host")
		}
		checkVersion(v["minecraft_version"], tpl["minecraft_version"], q.in["accept_world_upgrade"])
		if q.in["new_proxy"] != nil {
			return m.createWithProxy(q, v)
		}
		return m.create(q, q.in["host_id"].(string), "deploy", "existing_volume", v)
	}
	h["removeInstance"] = func(q *req) any {
		inst := m.find("instances", q.id())
		confirmName(q, inst["name"])
		m.available(inst)
		for _, p := range m.t["proxies"] {
			if p["id"] == q.id() && len(p["backends"].([]obj)) > 0 {
				stop(409, "in_use", "The proxy still has servers")
			}
		}
		vol := m.find("volumes", inst["volume_id"].(string))
		done := func() {
			vol["state"], vol["instance_id"] = "retained", nil
			m.removeInstance(inst)
		}
		if inst["proxy_id"] == nil {
			return obj{"instance": inst, "job": m.single(q, "remove", inst, done), "batch": nil}
		}
		if q.URL.Query().Get("confirm_restarts") != "true" {
			stop(409, "confirmation_mismatch", "The proxy restarts too, so confirm_restarts is needed")
		}
		proxy, by := m.find("proxies", inst["proxy_id"].(string)), nameOf(q.user)
		m.available(m.find("instances", proxy["id"].(string)))
		first := m.proxyJob(proxy, by, func() {
			proxy["backends"], inst["proxy_id"] = without(proxy["backends"].([]obj), inst["id"]), nil
		})
		second := m.newJob("remove", inst, nil, by, "waiting", done)
		m.audit("user", q.user, q.op, "instance", inst, "accepted")
		return obj{"instance": inst, "job": second, "batch": m.batch("remove_with_proxy", inst["name"].(string), by, []obj{first, second})}
	}
	action := func(kind string, from ...string) handlerFunc {
		return func(q *req) any {
			inst := m.find("instances", q.id())
			if !slices.Contains(from, inst["state"].(string)) {
				stop(409, "wrong_state", fmt.Sprintf("Cannot %s an instance that is %s", kind, inst["state"]))
			}
			return m.single(q, kind, inst, nil)
		}
	}
	h["startInstance"] = action("start", "stopped", "crashed")
	h["stopInstance"] = action("stop", "running", "unhealthy", "starting", "crashed")
	h["restartInstance"] = action("restart", "running", "unhealthy")
	h["killInstance"] = action("kill", "running", "unhealthy", "starting", "stopping", "crashed")
	h["sendCommand"] = func(q *req) any {
		inst := m.find("instances", q.id())
		command := strings.TrimPrefix(strings.TrimSpace(q.in["command"].(string)), "/")
		switch {
		case inst["kind"] != "server":
			stop(409, "wrong_state", "A proxy takes no commands")
		case m.find("hosts", inst["host_id"].(string))["status"] != "online":
			stop(409, "host_offline", "The host is not reachable")
		case inst["state"] != "running":
			stop(409, "wrong_state", "The server takes commands only while it is running")
		case command == "stop":
			stop(400, "invalid_request", "Use the Stop button of the server instead of this command")
		}
		m.audit("user", q.user, q.op, "instance", inst, "succeeded")["details"] = obj{"command": command}
		return mocklog.Answer(inst["software"], command)
	}
	h["setInstanceExposure"] = func(q *req) any {
		inst := m.find("instances", q.id())
		direct := q.in["exposure"] == "direct"
		switch {
		case inst["kind"] != "server":
			stop(409, "wrong_state", "Only servers have this setting")
		case inst["software"] == "bedrock" && !direct:
			stop(409, "unsupported_software", "A Bedrock server cannot be behind a proxy, so players have to reach it directly")
		case direct && inst["proxy_id"] != nil:
			stop(409, "already_behind_proxy", "Take the server out from behind its proxy first")
		case direct && q.in["host_port"] == nil:
			stop(400, "invalid_request", "Direct exposure needs host_port")
		case direct && slices.Contains(m.problems(m.find("hosts", inst["host_id"].(string)), 0, q.in["host_port"], 0), "port_used"):
			stop(409, "port_unavailable", "That port is used")
		}
		exposure, port := q.in["exposure"], q.in["host_port"]
		if !direct {
			port = nil
		}
		return m.single(q, "configure_instance", inst, func() { inst["exposure"], inst["host_port"] = exposure, port })
	}

	// Volumes
	h["listVolumes"] = func(q *req) any {
		return m.list("volumes", func(o obj) bool { return matches(q, o, map[string]string{"state": "state"}) })
	}
	h["deleteVolume"] = func(q *req) any {
		v := m.find("volumes", q.id())
		confirmName(q, v["label"])
		if q.URL.Query().Get("immediately") == "true" {
			if v["state"] != "pending_deletion" {
				stop(409, "wrong_state", "Mark the volume for deletion first")
			}
			v["delete_after"] = now()
			go m.runJob(m.newJob("delete_volume", nil, v, nameOf(q.user), "queued", func() { v["state"] = "deleted" }))
		} else {
			if v["state"] != "retained" {
				stop(409, "wrong_state", "Only retained volumes can be deleted")
			}
			v["state"], v["delete_after"] = "pending_deletion", ts(time.Now().AddDate(0, 0, 7))
		}
		m.audit("user", q.user, q.op, "volume", v, "accepted")
		return v
	}
	h["restoreVolume"] = func(q *req) any {
		v := m.find("volumes", q.id())
		if v["state"] != "pending_deletion" {
			stop(409, "wrong_state", "The volume is not waiting for deletion")
		}
		v["state"], v["delete_after"] = "retained", nil
		m.audit("user", q.user, q.op, "volume", v, "succeeded")
		return v
	}

	m.backupHandlers(h)
	m.partHandlers(h)
	m.storageHandlers(h)
	m.sharedHandlers(h)

	// Proxies
	m.proxyHandlers(h)

	// Groups and schedules
	h["listGroups"] = func(*req) any { return m.list("groups", nil) }
	h["createGroup"] = func(q *req) any {
		m.unique("groups", "name", q.in["name"], nil)
		return m.add("groups", merge(obj{"id": newID()}, m.group(q.in)))
	}
	h["replaceGroup"] = func(q *req) any {
		g := m.find("groups", q.id())
		m.unique("groups", "name", q.in["name"], q.id())
		return merge(g, m.group(q.in))
	}
	h["deleteGroup"] = func(q *req) any {
		m.find("groups", q.id())
		m.drop("groups", func(o obj) bool { return o["id"] == q.id() })
		m.drop("schedules", func(o obj) bool { return o["target"].(obj)["id"] == q.id() })
		return nil
	}
	h["restartGroup"] = func(q *req) any {
		g := m.find("groups", q.id())
		b := m.groupJobs("restart", g, nameOf(q.user))
		m.audit("user", q.user, q.op, "group", g, "accepted")
		return b
	}
	h["listSchedules"] = func(*req) any { return m.list("schedules", nil) }
	h["createSchedule"] = func(q *req) any {
		m.unique("schedules", "name", q.in["name"], nil)
		return m.add("schedules", merge(obj{"id": newID()}, m.schedule(q)))
	}
	h["replaceSchedule"] = func(q *req) any {
		s := m.find("schedules", q.id())
		m.unique("schedules", "name", q.in["name"], q.id())
		return merge(s, m.schedule(q))
	}
	h["deleteSchedule"] = func(q *req) any {
		m.find("schedules", q.id())
		m.drop("schedules", func(o obj) bool { return o["id"] == q.id() })
		return nil
	}
	h["listScheduleRuns"] = func(q *req) any {
		m.find("schedules", q.id())
		return m.list("runs", func(o obj) bool { return o["schedule_id_internal"] == q.id() })
	}

	// Jobs
	h["listJobs"] = func(q *req) any {
		return m.page(q, "jobs", func(o obj) bool {
			return matches(q, o, map[string]string{"instance_id": "instance_id", "batch_id": "batch_id", "state": "state"})
		})
	}
	h["getJob"] = func(q *req) any { return m.find("jobs", q.id()) }
	h["getBatch"] = func(q *req) any { return m.find("batches", q.id()) }
	h["cancelBatch"] = func(q *req) any {
		b := m.find("batches", q.id())
		if b["kind"] == "change_version" {
			stop(409, "wrong_state", "A change of the version cannot be stopped halfway")
		}
		for _, j := range b["jobs"].([]obj) {
			if j["state"] == "waiting" {
				j["state"], j["finished_at"] = "canceled", now()
			}
		}
		return b
	}
	h["streamEvents"] = func(*req) any { return nil } // served by m.events

	m.pluginHandlers(h)
	m.lobbyHandlers(h)
	m.mapHandlers(h)
	m.protectionHandlers(h)
	m.modpackHandlers(h)
	m.packHandlers(h)
	m.addonHandlers(h)
	m.worldHandlers(h)
	m.moveHandlers(h)
	m.updateHandlers(h)
	m.logHandlers(h)
	m.historyHandlers(h)
	m.settingsHandlers(h)
	m.alertHandlers(h)

	// Import
	h["listImports"] = func(*req) any { return m.list("imports", nil) }
	h["getImport"] = func(q *req) any { return m.find("imports", q.id()) }
	h["createImport"] = func(q *req) any {
		host := m.find("hosts", q.in["host_id"].(string))
		if host["status"] != "online" {
			stop(409, "host_offline", "The host is not reachable")
		}
		id := newID()
		i := obj{"id": id, "host_id": host["id"], "content": q.in["content"], "source": "folder", "filename": q.in["folder_item"],
			"size_bytes": nil, "received_bytes": int64(0), "state": "uploading", "upload_url": nil,
			"inspection": nil, "error": nil, "instance_id": nil, "created_at": now(), "expires_at": ts(time.Now().Add(24 * time.Hour))}
		if item, ok := q.in["folder_item"].(string); ok {
			if !mocklog.InFolder(item) {
				stop(404, "not_found", "That is not in the import folder")
			}
			m.inspect(m.add("imports", i), 1<<20)
			return i
		}
		if from, ok := q.in["curseforge"].(obj); ok {
			m.fetchWorld(i, from)
			return m.add("imports", i)
		}
		if q.in["filename"] == nil || q.in["size_bytes"] == nil {
			stop(400, "invalid_request", "Give filename and size_bytes, or folder_item")
		}
		if strings.HasSuffix(q.in["filename"].(string), ".mcworld") && host["agent_outdated"] == true {
			stop(409, "agent_outdated", "The agent on this host has to be updated before it can import Bedrock worlds. Do that on the host's page")
		}
		size, limit := int64(q.in["size_bytes"].(float64)), int64(20<<30)
		if q.in["content"] == "world" {
			limit = 4 << 30
		}
		if size > limit {
			stop(413, "too_large", "The archive is over the limit")
		}
		i["source"], i["filename"], i["size_bytes"], i["upload_url"] = "upload", q.in["filename"], size, "/api/v1/uploads/"+id
		return m.add("imports", i)
	}
	h["listImportFolder"] = func(q *req) any {
		if m.find("hosts", q.id())["status"] != "online" {
			stop(409, "host_offline", "The host is not reachable")
		}
		return mocklog.ImportFolder()
	}
	h["cancelImport"] = func(q *req) any {
		m.find("imports", q.id())
		m.drop("imports", func(o obj) bool { return o["id"] == q.id() })
		return nil
	}
	h["getUploadOffset"] = func(q *req) any {
		i := m.find("imports", q.id())
		head := q.w.Header()
		head.Set("Tus-Resumable", "1.0.0")
		head.Set("Cache-Control", "no-store")
		head.Set("Upload-Offset", fmt.Sprint(i["received_bytes"]))
		head.Set("Upload-Length", fmt.Sprint(i["size_bytes"]))
		return nil
	}
	h["uploadChunk"] = func(q *req) any {
		i := m.find("imports", q.id())
		have, size := i["received_bytes"].(int64), i["size_bytes"].(int64)
		if off, _ := strconv.ParseInt(q.Header.Get("Upload-Offset"), 10, 64); off != have {
			stop(409, "offset_mismatch", fmt.Sprintf("The upload is at %d", have))
		}
		// Reading must not block other requests, so the lock is released.
		m.mu.Unlock()
		n, _ := io.Copy(io.Discard, io.LimitReader(q.Body, size-have+1))
		m.mu.Lock()
		if have+n > size {
			stop(413, "too_large", "More bytes than announced")
		}
		i["received_bytes"] = have + n
		if have+n == size {
			m.inspect(i, size)
		}
		m.publish("import", i)
		q.w.Header().Set("Tus-Resumable", "1.0.0")
		q.w.Header().Set("Upload-Offset", fmt.Sprint(have+n))
		return nil
	}
	h["deployImport"] = func(q *req) any {
		i := m.find("imports", q.id())
		if i["state"] != "ready" {
			stop(409, "wrong_state", "The archive is not ready")
		}
		if q.in["template_id"] == nil {
			if isBedrock(i["inspection"].(obj)["worlds"].([]obj)) {
				stop(400, "invalid_request", "Pick a template for a Bedrock server")
			}
			q.in["template_id"] = m.ownTemplate(i)["id"]
		}
		tpl := m.find("templates", q.in["template_id"].(string))
		worlds := i["inspection"].(obj)["worlds"].([]obj)
		if tpl["kind"] != "proxy" {
			checkEdition(worlds, tpl["software"])
		}
		if len(worlds) > 0 {
			version := tpl["minecraft_version"]
			if tpl["software"] == "bedrock" && version == nil {
				version = newestBedrock
			}
			checkVersion(worlds[0]["minecraft_version"], version, q.in["accept_world_upgrade"])
		}
		if (i["content"] == "proxy") != (tpl["kind"] == "proxy") {
			stop(409, "wrong_state", "The template does not fit the imported files")
		}
		info, _ := i["inspection"].(obj)["proxy"].(obj)
		if info != nil && info["forwarding_mode"] != "modern" && q.in["accept_forwarding_change"] != true {
			stop(409, "forwarding_change_not_confirmed", "The servers behind this proxy must switch to modern forwarding first")
		}
		if to, ok := q.in["replaces_backend"].(obj); ok {
			entry := backend(m.find("proxies", to["proxy_id"].(string)), "id", to["backend_id"])
			if entry == nil || entry["server_id"] != nil || q.in["proxy"] != nil {
				stop(409, "wrong_state", "That is not an outside entry of this proxy")
			}
			q.in["proxy"] = obj{"proxy_id": to["proxy_id"], "alias": entry["alias"], "entry": entry}
		}
		out := m.create(q, i["host_id"].(string), "import", "imported", nil)
		if info != nil {
			m.addOutside(out["instance"].(obj)["id"], info)
		}
		i["state"], i["instance_id"] = "consumed", out["instance"].(obj)["id"]
		m.publish("import", i)
		return out
	}
	return h
}

func (m *mock) inspect(i obj, size int64) {
	i["state"] = "inspecting"
	code := m.failNext["inspect"]
	delete(m.failNext, "inspect")
	time.AfterFunc(m.step, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if code != "" {
			i["state"], i["error"] = "rejected", obj{"code": code, "message": "Simulated failure: " + code}
		} else {
			i["state"], i["size_bytes"], i["inspection"] = "ready", size, m.inspection(i, size)
		}
		m.publish("import", i)
	})
}

func isBedrock(worlds []obj) bool { return len(worlds) > 0 && worlds[0]["edition"] == "bedrock" }

func checkEdition(worlds []obj, software any) {
	if isBedrock(worlds) != (software == "bedrock") {
		stop(409, "unsupported_software", "The world is from the other edition of Minecraft than the server")
	}
}

func checkVersion(world, target, accepted any) {
	w, ok1 := world.(string)
	t, ok2 := target.(string)
	if !ok1 || !ok2 {
		return
	}
	switch c := compareVersions(w, t); {
	case c > 0:
		stop(409, "world_downgrade", "The world was saved by a newer Minecraft version")
	case c < 0 && accepted != true:
		stop(409, "world_upgrade_not_confirmed", "Loading the world on a newer version cannot be undone")
	}
}

// compareVersions compares dotted numbers such as 1.21.4.
func compareVersions(a, b string) int {
	parse := func(s string) (out [4]int) {
		fmt.Sscanf(s, "%d.%d.%d.%d", &out[0], &out[1], &out[2], &out[3])
		return
	}
	x, y := parse(a), parse(b)
	return slices.Compare(x[:], y[:])
}
