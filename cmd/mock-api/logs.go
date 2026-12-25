package main

import "craftmatrix/internal/mocklog"

const controlPlaneLogs = "00000000-0000-0000-0000-000000000000"

func (m *mock) logSets() []obj {
	set := func(id, source, name, host any, removed bool) obj {
		return merge(obj{"id": id, "source": source, "name": name, "host_id": host, "removed": removed}, mocklog.Summary())
	}
	items := []obj{set(controlPlaneLogs, "control_plane", "Control plane", nil, false)}
	for _, h := range m.t["hosts"] {
		items = append(items, set(h["id"], "agent", h["name"], h["id"], false))
	}
	for _, i := range m.t["instances"] {
		items = append(items, set(i["id"], "instance", i["name"], i["host_id"], i["state"] == "removed"))
	}
	return items
}

func (m *mock) logHandlers(h map[string]handlerFunc) {
	h["listLogSets"] = func(*req) any { return obj{"items": m.logSets()} }
	h["readLogLines"] = func(q *req) any {
		for _, s := range m.logSets() {
			if s["id"] != q.id() {
				continue
			}
			if host, ok := s["host_id"].(string); ok && m.find("hosts", host)["status"] != "online" {
				stop(409, "host_offline", "The host is not reachable")
			}
			return mocklog.Page(q.URL.Query())
		}
		stop(404, "not_found", "No such log set")
		return nil
	}
	h["downloadLogs"] = func(*req) any { return nil } // served by m.downloadLogs
	h["streamLogs"] = func(*req) any { return nil }   // served by m.followLogs
	h["getHostMetrics"] = func(q *req) any {
		limits := obj{"cpu_cores": nil, "memory_mb": nil, "disk_mb": nil}
		if c, ok := m.find("hosts", q.id())["capacity"].(obj); ok {
			limits = obj{"cpu_cores": c["cpu_count"], "memory_mb": c["memory_total_mb"], "disk_mb": c["disk_total_mb"]}
		}
		return mocklog.Series(q.URL.Query(), limits, 112000)
	}
	h["getInstanceMetrics"] = func(q *req) any {
		i := m.find("instances", q.id())
		return mocklog.Series(q.URL.Query(), obj{"cpu_cores": i["cpu_limit"], "memory_mb": i["memory_mb"], "disk_mb": nil}, 850)
	}
	h["getRetention"] = func(*req) any { return m.keep }
	h["updateRetention"] = func(q *req) any {
		m.keep = q.in
		m.audit("user", q.user, q.op, "", nil, "succeeded")
		return m.keep
	}
}
