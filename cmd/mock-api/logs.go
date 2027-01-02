package main

import (
	"strings"
	"time"

	"craftmatrix/internal/mocklog"
)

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
			page := mocklog.Page(q.URL.Query())
			if s["source"] == "instance" {
				if b, _ := m.proxyBedrock(s); b != nil && b["console_players"] == true {
					page["items"] = append(page["items"].([]obj), m.consoleLines(q.URL.Query().Get("q"))...)
				}
			}
			return page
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
		return mocklog.Series(q.URL.Query(), limits, 112000, false)
	}
	h["getInstanceMetrics"] = func(q *req) any {
		i := m.find("instances", q.id())
		return mocklog.Series(q.URL.Query(), obj{"cpu_cores": i["cpu_limit"], "memory_mb": i["memory_mb"], "disk_mb": nil}, 850, i["kind"] == "server" && i["software"] != "bedrock")
	}
	h["getRetention"] = func(*req) any { return m.keep }
	h["updateRetention"] = func(q *req) any {
		m.keep = q.in
		m.audit("user", q.user, q.op, "", nil, "succeeded")
		return m.keep
	}
}

// consoleLines are what MCXboxBroadcast writes about its account.
func (m *mock) consoleLines(find string) (out []obj) {
	texts := []string{"[Auth] To sign in, use a web browser to open the page https://www.microsoft.com/link and enter the code MOCK1234 to authenticate."}
	if m.signedIn {
		texts = append(texts, "[Primary Session] Successfully authenticated as MockLobby (2535400000000000) with 0/1000 friends")
	}
	for n, text := range texts {
		if find != "" && strings.Contains(text, find) {
			at := time.Now().Add(time.Duration(n-2) * time.Second).UTC()
			out = append(out, obj{"time": at.Format(time.RFC3339Nano), "stream": "stdout", "text": "[12:00:00 INFO] [geyser]: [mcxboxbroadcast] " + text})
		}
	}
	return out
}
