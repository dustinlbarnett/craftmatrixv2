package main

import (
	"slices"
	"strings"
	"time"
)

// mockPushKey is a valid public key that nobody has the private one of.
const mockPushKey = "BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8"

func (m *mock) seedAlerts() {
	hours := func(n int) string { return ts(time.Now().Add(-time.Duration(n) * time.Hour)) }
	m.add("alerts", obj{"id": newID(), "kind": "server_down", "category": "offline", "subject_id": instSurv, "title": "survival has crashed", "detail": "The log shows why. It is on host-b.",
		"link": "/servers/" + instSurv, "opened_at": hours(30), "resolved_at": hours(29)})
	m.add("alerts", obj{"id": newID(), "kind": "host_memory", "category": "performance", "subject_id": hostA, "title": "High memory use on host-a", "detail": "93% of 32 GB on average for 5 minutes. If it runs out, Linux ends a server.",
		"link": "/hosts/" + hostA + "/performance", "opened_at": hours(1), "resolved_at": nil})
}

// hostAlert opens or ends the alert of a host.
func (m *mock) hostAlert(host obj) {
	m.setAlert(host["status"] == "offline", obj{"kind": "host_offline", "category": "offline", "subject_id": host["id"], "title": host["name"].(string) + " is offline",
		"detail": "The control plane cannot reach this host.", "link": "/hosts/" + host["id"].(string)})
}

// lagAlert opens or ends the alert about the speed of a server.
func (m *mock) lagAlert(server obj, lagging bool) {
	m.setAlert(lagging, obj{"kind": "server_lag", "category": "performance", "subject_id": server["id"], "title": server["name"].(string) + " is lagging",
		"detail": "It ran at 11.4 ticks per second on average for 5 minutes. Full speed is 20, so players notice this.", "link": "/servers/" + server["id"].(string) + "/performance"})
}

// setAlert opens an alert that is not open yet, or ends it.
func (m *mock) setAlert(problem bool, a obj) {
	i := slices.IndexFunc(m.t["alerts"], func(o obj) bool {
		return o["kind"] == a["kind"] && o["subject_id"] == a["subject_id"] && o["resolved_at"] == nil
	})
	switch {
	case problem && i < 0:
		m.publish("alert", m.add("alerts", merge(obj{"id": newID(), "opened_at": now(), "resolved_at": nil}, a)))
	case !problem && i >= 0:
		m.t["alerts"][i]["resolved_at"] = now()
		m.publish("alert", m.t["alerts"][i])
	}
}

func (m *mock) alertHandlers(h map[string]handlerFunc) {
	// Devices belong to a user. Discord channels are for Admins.
	mine := func(q *req, c obj) bool {
		return c["user_id"] == q.user["id"] || c["type"] == "discord" && q.user["role"] == "admin"
	}
	view := func(c obj) obj { v := merge(obj{}, c); delete(v, "user_id"); return v }
	own := func(q *req) obj {
		c := m.find("alert_channels", q.id())
		if !mine(q, c) {
			stop(404, "not_found", "There is no such device or channel")
		}
		return c
	}
	add := func(q *req, c obj) obj {
		all := []string{"offline", "performance", "failure"}
		c = m.add("alert_channels", merge(obj{"id": newID(), "name": q.in["name"], "categories": orDefault(q.in, "categories", all), "created_at": now(), "last_sent_at": nil, "error": nil}, c))
		m.audit("user", q.user, q.op, "alert_channel", c, "succeeded")
		return view(c)
	}
	h["listAlerts"] = func(*req) any {
		list := m.list("alerts", nil)
		slices.Reverse(list["items"].([]obj))
		return list
	}
	h["getAlertSettings"] = func(*req) any { return m.limits }
	h["updateAlertSettings"] = func(q *req) any {
		m.limits = q.in
		m.audit("user", q.user, q.op, "", nil, "succeeded")
		return m.limits
	}
	h["listAlertChannels"] = func(q *req) any {
		items := []obj{}
		for _, c := range m.t["alert_channels"] {
			if mine(q, c) {
				items = append(items, view(c))
			}
		}
		return obj{"items": items, "push_key": mockPushKey}
	}
	h["savePushDevice"] = func(q *req) any {
		for _, c := range m.t["alert_channels"] {
			if c["endpoint"] == q.in["endpoint"] {
				c["name"], c["user_id"], c["categories"] = q.in["name"], q.user["id"], orDefault(q.in, "categories", c["categories"])
				return view(c)
			}
		}
		return add(q, obj{"type": "push", "user_id": q.user["id"], "endpoint": q.in["endpoint"]})
	}
	h["addDiscordChannel"] = func(q *req) any {
		url := q.in["webhook_url"].(string)
		if !strings.HasPrefix(url, "https://discord.com/api/webhooks/") {
			stop(400, "invalid_request", "This is not the address of a Discord webhook. It starts with https://discord.com/api/webhooks/")
		}
		if strings.HasSuffix(url, "wrong") {
			stop(409, "alert_not_sent", "This did not work. Discord does not know this webhook. It may have been deleted")
		}
		return add(q, obj{"type": "discord", "endpoint": nil, "last_sent_at": now()})
	}
	h["updateAlertChannel"] = func(q *req) any {
		c := own(q)
		c["name"], c["categories"] = q.in["name"], q.in["categories"]
		m.audit("user", q.user, q.op, "alert_channel", c, "succeeded")
		return view(c)
	}
	h["deleteAlertChannel"] = func(q *req) any {
		c := own(q)
		m.drop("alert_channels", func(o obj) bool { return o["id"] == c["id"] })
		m.audit("user", q.user, q.op, "alert_channel", c, "succeeded")
		return nil
	}
	h["testAlertChannel"] = func(q *req) any { own(q)["last_sent_at"] = now(); return nil }
}
