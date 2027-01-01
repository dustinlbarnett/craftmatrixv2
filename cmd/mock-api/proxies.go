package main

import (
	"slices"
	"strings"
)

// backend finds an entry of a proxy. Names ignore upper and lower case.
func backend(proxy obj, field string, value any) obj {
	for _, b := range proxy["backends"].([]obj) {
		x, ok1 := b[field].(string)
		y, ok2 := value.(string)
		if ok1 && ok2 && strings.EqualFold(x, y) {
			return b
		}
	}
	return nil
}

func (m *mock) attach(proxy, inst, join obj) {
	inst["proxy_id"] = proxy["id"]
	if e, ok := join["entry"].(obj); ok { // an outside server that is now managed
		e["server_id"], e["address"], e["port"], e["host_id"] = inst["id"], nil, nil, nil
		return
	}
	var order any
	if join["landing"] == true {
		n := 1
		for _, b := range proxy["backends"].([]obj) {
			n = max(n, toInt(b["default_order"])+1)
		}
		order = n
	}
	proxy["backends"] = append(proxy["backends"].([]obj), obj{"id": newID(), "server_id": inst["id"], "alias": join["alias"], "default_order": order})
}

// addOutside lists the servers of an imported proxy.
func (m *mock) addOutside(proxyID any, info obj) {
	proxy := m.find("proxies", proxyID.(string))
	landing := info["landing"].([]string)
	list := []obj{}
	for _, b := range info["backends"].([]obj) {
		e := obj{"id": newID(), "alias": b["alias"], "server_id": nil, "address": b["address"], "port": b["port"], "host_id": nil, "default_order": nil}
		if at := slices.Index(landing, b["alias"].(string)); at >= 0 {
			e["default_order"] = at + 1
		}
		for _, h := range m.t["hosts"] {
			if h["agent_address"] == b["address"] || h["private_address"] == b["address"] {
				e["host_id"] = h["id"]
			}
		}
		list = append(list, e)
	}
	proxy["backends"], proxy["forced_hosts"] = list, info["forced_hosts"]
}

func (m *mock) proxyView(p obj) obj {
	list := []obj{}
	for _, b := range p["backends"].([]obj) {
		v := obj{"id": b["id"], "alias": b["alias"], "default_order": b["default_order"], "server_id": b["server_id"], "address": b["address"], "port": b["port"],
			"host_id": b["host_id"], "state": "managed", "online": nil, "version": nil, "known_server_id": nil}
		if b["server_id"] == nil {
			v["online"], v["version"] = true, "Paper 1.21.4"
			switch {
			case b["alias"] == "vanilla":
				v["state"], v["version"] = "not_supported", "1.21.4"
			case b["host_id"] == nil:
				v["state"] = "host_needed"
			default:
				v["state"] = "ready_to_import"
			}
			for _, i := range m.t["instances"] {
				if b["host_id"] != nil && i["kind"] == "server" && i["host_id"] == b["host_id"] && i["host_port"] != nil && toInt(i["host_port"]) == toInt(b["port"]) {
					v["known_server_id"] = i["id"]
				}
			}
		}
		list = append(list, v)
	}
	return obj{"proxy_id": p["id"], "revision": p["revision"], "applied_revision": p["applied_revision"], "backends": list, "forced_hosts": p["forced_hosts"], "bedrock": p["bedrock"]}
}

// change is a checked assignment.
type change struct {
	proxy, instance obj
	oldProxies      []obj
	joins, leaves   []obj // instances
	leaving         map[any]obj
	backends        []obj
	view            obj
}

func (m *mock) plan(q *req) change {
	in := q.in
	c := change{proxy: m.find("proxies", q.id()), instance: m.find("instances", q.id()), leaving: map[any]obj{}, backends: []obj{}}
	if toInt(in["based_on"]) != toInt(c.proxy["revision"]) {
		stop(409, "stale_revision", "Someone else changed the server list")
	}
	problems, moves := []obj{}, []obj{}
	bad := func(alias, server any, code, msg string) {
		problems = append(problems, obj{"alias": alias, "server_id": server, "code": code, "message": msg})
	}
	reachable := func(alias any, inst obj) {
		if inst["active_job_id"] != nil {
			bad(alias, inst["id"], "instance_busy", "Another job is running on "+inst["name"].(string))
		} else if m.find("hosts", inst["host_id"].(string))["status"] != "online" {
			bad(alias, inst["id"], "host_offline", "The host of "+inst["name"].(string)+" is not reachable")
		}
	}
	reachable(nil, c.instance)
	names, stay := map[string]bool{}, map[any]bool{}
	for _, x := range in["backends"].([]any) {
		b := x.(obj)
		alias := b["alias"].(string)
		if strings.EqualFold(alias, "try") {
			bad(alias, b["server_id"], "name_taken", "Velocity uses the name try itself. Choose another one")
		} else if names[strings.ToLower(alias)] {
			bad(alias, b["server_id"], "name_taken", "Two servers have this name")
		}
		names[strings.ToLower(alias)] = true
		e := obj{"id": newID(), "alias": alias, "server_id": nil, "default_order": nil}
		if b["backend_id"] != nil {
			old := backend(c.proxy, "id", b["backend_id"])
			if old == nil || old["server_id"] != nil {
				bad(alias, nil, "unknown_entry", "That is not an outside entry of this proxy")
				continue
			}
			e = merge(obj{}, old)
			e["alias"], e["default_order"] = alias, nil
		} else if b["server_id"] == nil {
			bad(alias, nil, "unknown_entry", "Give server_id or backend_id")
			continue
		}
		if b["server_id"] != nil {
			inst := m.find("instances", b["server_id"].(string))
			if old := backend(c.proxy, "server_id", inst["id"]); old != nil {
				e["id"] = old["id"]
			}
			e["server_id"], e["address"], e["port"], e["host_id"] = inst["id"], nil, nil, nil
			if stay[inst["id"]] {
				bad(alias, inst["id"], "name_taken", inst["name"].(string)+" is in the list twice")
				continue
			}
			stay[inst["id"]] = true
			from := inst["proxy_id"]
			if inst["kind"] != "server" || inst["state"] == "removed" {
				bad(alias, inst["id"], "not_a_server", "Only servers can run behind a proxy")
			} else if inst["software"] == "bedrock" {
				bad(alias, inst["id"], "not_a_server", inst["name"].(string)+" is a Bedrock server, which cannot run behind a proxy")
			} else if from != q.id() {
				reachable(alias, inst)
				if from != nil {
					moves = append(moves, obj{"server_id": inst["id"], "from_proxy_id": from})
					if in["confirm_moves"] != true {
						bad(alias, inst["id"], "move_not_confirmed", inst["name"].(string)+" leaves its current proxy")
					}
					if !slices.ContainsFunc(c.oldProxies, func(o obj) bool { return o["id"] == from }) {
						reachable(nil, m.find("instances", from.(string)))
						c.oldProxies = append(c.oldProxies, m.find("proxies", from.(string)))
					}
				}
				c.joins = append(c.joins, inst)
			}
		}
		c.backends = append(c.backends, e)
	}
	for i, l := range in["landing"].([]any) {
		found := false
		for _, e := range c.backends {
			if strings.EqualFold(e["alias"].(string), l.(string)) {
				e["default_order"], found = i+1, true
			}
		}
		if !found {
			bad(l, nil, "unknown_name", "The landing list names a server that is not in the list")
		}
	}
	for _, f := range in["forced_hosts"].([]any) {
		for _, a := range f.(obj)["aliases"].([]any) {
			if !names[strings.ToLower(a.(string))] {
				bad(a, nil, "unknown_name", "A domain leads to a server that is not in the list")
			}
		}
	}
	for _, x := range in["removed"].([]any) {
		c.leaving[x.(obj)["server_id"]] = x.(obj)
	}
	for _, b := range c.proxy["backends"].([]obj) {
		if b["server_id"] == nil || stay[b["server_id"]] {
			continue
		}
		inst := m.find("instances", b["server_id"].(string))
		reachable(b["alias"], inst)
		to := c.leaving[inst["id"]]
		if to == nil || to["exposure"] == "direct" && to["host_port"] == nil {
			bad(b["alias"], inst["id"], "exposure_missing", "Choose how players reach "+inst["name"].(string)+" afterwards")
		} else if to["exposure"] == "direct" && slices.Contains(m.problems(m.find("hosts", inst["host_id"].(string)), 0, to["host_port"], 0), "port_used") {
			bad(b["alias"], inst["id"], "port_unavailable", "That port is used")
		}
		c.leaves = append(c.leaves, inst)
	}
	order := []obj{}
	for _, p := range c.oldProxies {
		order = append(order, m.find("instances", p["id"].(string)))
	}
	order = append(append(append(order, c.joins...), c.instance), c.leaves...)
	restarts := []obj{}
	for _, i := range order {
		online := 0
		if p, ok := i["players"].(obj); ok {
			online = toInt(p["online"])
		}
		restarts = append(restarts, obj{"instance_id": i["id"], "name": i["name"], "kind": i["kind"], "players_online": online})
	}
	c.view = obj{"restarts": restarts, "moves": moves, "problems": problems}
	return c
}

func (m *mock) proxyHandlers(h map[string]handlerFunc) {
	h["getProxyConfig"] = func(q *req) any { return m.proxyView(m.find("proxies", q.id())) }
	h["previewProxyServers"] = func(q *req) any { return m.plan(q).view }
	h["assignProxyServers"] = func(q *req) any {
		c := m.plan(q)
		if p := c.view["problems"].([]obj); len(p) > 0 {
			stop(409, "conflict", p[0]["message"].(string))
		}
		if q.in["confirm_restarts"] != true {
			stop(409, "confirmation_mismatch", "Servers restart, so confirm_restarts is needed")
		}
		by, jobs, forced := nameOf(q.user), []obj{}, q.in["forced_hosts"]
		// The changes take effect together, after the last job.
		apply := func() {
			for _, p := range c.oldProxies {
				for _, i := range c.joins {
					p["backends"] = without(p["backends"].([]obj), i["id"])
				}
				p["applied_revision"] = p["revision"]
			}
			for _, i := range c.joins {
				i["proxy_id"], i["exposure"], i["host_port"] = q.id(), "proxy_only", nil
				m.lockForwardingMod(i, true)
			}
			for _, i := range c.leaves {
				to := c.leaving[i["id"]]
				i["proxy_id"], i["exposure"], i["host_port"] = nil, to["exposure"], nil
				if to["exposure"] == "direct" {
					i["host_port"] = to["host_port"]
				}
				m.lockForwardingMod(i, false)
			}
			c.proxy["backends"], c.proxy["forced_hosts"], c.proxy["applied_revision"] = c.backends, forced, c.proxy["revision"]
		}
		add := func(kind string, i obj) { jobs = append(jobs, m.newJob(kind, i, nil, by, "waiting", nil)) }
		for _, p := range c.oldProxies {
			p["revision"] = toInt(p["revision"]) + 1
			add("configure_proxy", m.find("instances", p["id"].(string)))
		}
		for _, i := range c.joins {
			if forwardingMod(i["software"]) != nil {
				add("sync_plugins", i)
			}
			add("configure_instance", i)
		}
		c.proxy["revision"] = toInt(c.proxy["revision"]) + 1
		add("configure_proxy", c.instance)
		for _, i := range c.leaves {
			add("configure_instance", i)
		}
		m.onDone[jobs[len(jobs)-1]["id"].(string)] = apply
		m.audit("user", q.user, q.op, "instance", c.instance, "accepted")
		return m.batch("proxy_assignment", c.instance["name"].(string), by, jobs)
	}
	h["setProxyBedrock"] = func(q *req) any {
		p, inst := m.find("proxies", q.id()), m.find("instances", q.id())
		m.available(inst)
		want, on := q.in["bedrock"].(obj)
		if !on && p["bedrock"] == nil {
			stop(409, "wrong_state", "Bedrock players cannot join now")
		}
		if q.in["confirm_restart"] != true && inst["state"] != "stopped" {
			stop(409, "confirmation_mismatch", "The proxy restarts, so confirm_restart is needed")
		}
		if old, _ := p["bedrock"].(obj); on && (old == nil || toInt(old["port"]) != toInt(want["port"])) &&
			slices.Contains(m.problems(m.find("hosts", inst["host_id"].(string)), 0, want["port"], 0), "port_used") {
			stop(409, "port_unavailable", "That port is used")
		}
		by, vol, jobs := nameOf(q.user), inst["volume_id"].(string), []obj{}
		added := []obj{}
		if on {
			added = geyserPlugins(want["console_players"] == true)
		}
		have := slices.DeleteFunc(slices.Clone(m.plugins[vol]), func(o obj) bool { return o["source"] != "geysermc" })
		if len(have) != len(added) {
			next := slices.DeleteFunc(slices.Clone(m.plugins[vol]), func(o obj) bool { return o["source"] == "geysermc" })
			next = append(next, added...)
			jobs = append(jobs, m.newJob("sync_plugins", inst, nil, by, "waiting", func() { m.plugins[vol] = next }))
		}
		jobs = append(jobs, m.newJob("configure_instance", inst, nil, by, "waiting", func() {
			if p["bedrock"] = q.in["bedrock"]; on {
				inst["memory_mb"] = max(toInt(inst["memory_mb"]), 768)
			}
			m.publish("instance", inst)
		}))
		m.audit("user", q.user, q.op, "instance", inst, "accepted")
		b, was := m.batch("bedrock_players", inst["name"].(string), by, jobs), m.plugins[vol]
		m.undoVersion[b["id"].(string)] = func() []obj {
			if len(jobs) < 2 || jobs[0]["state"] != "succeeded" {
				return nil
			}
			return []obj{m.newJob("sync_plugins", inst, nil, "system", "waiting", func() { m.plugins[vol] = was })}
		}
		return b
	}
	h["setProxyAddressHost"] = func(q *req) any {
		p, found := m.find("proxies", q.id()), false
		if id, ok := q.in["host_id"].(string); ok {
			m.find("hosts", id)
		}
		for _, b := range p["backends"].([]obj) {
			if b["server_id"] == nil && b["address"] == q.in["address"] {
				b["host_id"], found = q.in["host_id"], true
			}
		}
		if !found {
			stop(404, "not_found", "No outside server has that address")
		}
		p["revision"] = toInt(p["revision"]) + 1
		m.audit("user", q.user, q.op, "instance", m.find("instances", q.id()), "succeeded")
		return m.proxyView(p)
	}
}

// geyserPlugins let Bedrock players join a proxy.
func geyserPlugins(consoles bool) []obj {
	names, out := []string{"Geyser", "Floodgate"}, []obj{}
	if consoles {
		names = append(names, "MCXboxBroadcast")
	}
	for _, name := range names {
		out = append(out, obj{"source": "geysermc", "project_id": strings.ToLower(name), "name": name, "url": "https://geysermc.org/", "version_id": "2.13.0-b1358", "version_name": "2.13.0-b1358",
			"file_name": strings.ToLower(name) + ".jar", "enabled": true, "locked": true, "required_by": []string{}, "update": nil, "from_modpack": false, "installed_at": now()})
	}
	return out
}

// proxyBedrock is how Bedrock players join, if inst is a proxy that lets them.
func (m *mock) proxyBedrock(inst obj) (obj, bool) {
	for _, p := range m.t["proxies"] {
		if p["id"] == inst["id"] {
			b, ok := p["bedrock"].(obj)
			return b, ok
		}
	}
	return nil, false
}
