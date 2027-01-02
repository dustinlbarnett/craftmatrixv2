package main

import (
	"maps"
	"slices"
	"time"
)

// carried are the steps of a deploy whose files come from another server.
func carried(j obj) obj {
	j["steps"] = slices.Insert(j["steps"].([]obj), 2, obj{"name": "unpack", "state": "pending", "message": nil})
	return j
}

func (m *mock) moveHandlers(h map[string]handlerFunc) {
	source := func(q *req) obj {
		inst := m.find("instances", q.id())
		if inst["kind"] == "proxy" {
			stop(409, "wrong_state", "A proxy cannot be moved or copied yet")
		}
		m.available(inst)
		if !canBackUp(inst) {
			stop(409, "wrong_state", inst["name"].(string)+" is "+inst["state"].(string))
		}
		return inst
	}

	h["moveInstance"] = func(q *req) any {
		inst, host := source(q), m.find("hosts", q.in["host_id"].(string))
		if inst["host_id"] == host["id"] {
			stop(409, "wrong_state", inst["name"].(string)+" is on this host already")
		}
		direct, port := inst["exposure"] == "direct", q.in["host_port"]
		if direct && port == nil {
			stop(400, "invalid_request", "Direct access needs a port")
		} else if !direct {
			port = nil
		}
		for _, p := range m.problems(host, toInt(inst["memory_mb"]), port, 0) {
			code := map[string]string{"host_offline": "host_offline", "port_used": "port_unavailable"}[p]
			if code == "" {
				code = "insufficient_capacity"
			}
			stop(409, code, "The host cannot fit this server: "+p)
		}
		by, running := nameOf(q.user), inst["state"] != "stopped"
		var proxy obj
		if inst["proxy_id"] != nil {
			if q.in["confirm_restarts"] != true {
				stop(409, "confirmation_mismatch", "The proxy restarts too, so this needs a confirmation")
			}
			proxy = m.find("proxies", inst["proxy_id"].(string))
			m.available(m.find("instances", proxy["id"].(string)))
		}
		jobs := []obj{}
		if running {
			jobs = append(jobs, m.newJob("stop", inst, nil, by, "waiting", nil))
		}
		jobs = append(jobs, m.newJob("backup", inst, nil, by, "waiting", nil))
		deploy := carried(m.newJob("deploy", inst, nil, by, "waiting", func() {
			vol := m.find("volumes", inst["volume_id"].(string))
			m.add("volumes", merge(maps.Clone(vol), obj{"id": newID(), "instance_id": nil, "state": "pending_deletion", "delete_after": ts(time.Now().AddDate(0, 0, 7))}))
			vol["host_id"], inst["host_id"], inst["host_port"] = host["id"], host["id"], port
			if !running {
				m.setState(inst, "stopped")
			}
		}))
		deploy["host_id"] = host["id"]
		jobs = append(jobs, deploy)
		if proxy != nil {
			jobs = append(jobs, m.proxyJob(proxy, by, func() {}))
		}
		b := m.batch("move_server", inst["name"].(string), by, jobs)
		m.undoVersion[b["id"].(string)] = func() []obj {
			if !running || jobs[0]["state"] != "succeeded" || deploy["state"] == "succeeded" {
				return nil
			}
			return []obj{m.newJob("start", inst, nil, "system", "waiting", nil)}
		}
		m.audit("user", q.user, q.op, "instance", inst, "accepted")
		return b
	}

	h["copyInstance"] = func(q *req) any {
		from, by := source(q), nameOf(q.user)
		in := merge(maps.Clone(q.in), obj{"template_id": from["template_id"], "settings": from["settings"], "cpu_limit": from["cpu_limit"], "eula_accepted": true,
			"memory_mb": orDefault(q.in, "memory_mb", from["memory_mb"])})
		inst, proxy := m.insert(q, in, q.in["host_id"].(string), "new", nil)
		vol := m.find("volumes", inst["volume_id"].(string))
		inst["minecraft_version"], vol["minecraft_version"] = from["minecraft_version"], from["minecraft_version"]
		pack := m.newJob("backup", from, nil, by, "waiting", nil)
		deploy := carried(m.newJob("deploy", inst, nil, by, "waiting", func() {
			m.plugins[vol["id"].(string)] = slices.Clone(m.plugins[from["volume_id"].(string)])
			if proxy != nil {
				m.lockForwardingMod(inst, true)
			}
		}))
		jobs := []obj{pack, deploy}
		if proxy != nil {
			jobs = append(jobs, m.proxyJob(proxy, by, func() { m.attach(proxy, inst, q.in["proxy"].(obj)) }))
		}
		m.audit("user", q.user, q.op, "instance", inst, "accepted")
		return obj{"instance": inst, "job": deploy, "batch": m.batch("copy_server", inst["name"].(string), by, jobs)}
	}
}
