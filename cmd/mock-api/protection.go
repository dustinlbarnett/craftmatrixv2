package main

import (
	"slices"

	"craftmatrix/lobby"
	"craftmatrix/protect"
)

func (m *mock) protectionHandlers(h map[string]handlerFunc) {
	ours := func(o obj) bool { return o["source"] == lobby.Source && o["project_id"] == protect.Project }
	protects := func(list []obj) bool {
		return slices.ContainsFunc(list, func(o obj) bool { return ours(o) && o["enabled"] == true })
	}
	next := func(vol string) []obj {
		if s := m.staged[vol]; s != nil && s["state"] == "staged" {
			return slices.Clone(s["items"].([]obj))
		}
		return slices.Clone(m.plugins[vol])
	}
	h["getProtection"] = func(q *req) any {
		inst := m.find("instances", q.id())
		vol, ok := inst["volume_id"].(string)
		if !ok || inst["software"] == "bedrock" {
			stop(409, "wrong_state", "This server has no plugins")
		}
		return obj{"supported": inst["software"] == "paper", "protected": protects(m.plugins[vol]), "after_restart": protects(next(vol))}
	}
	h["updateProtection"] = func(q *req) any {
		inst := m.find("instances", q.id())
		m.available(inst)
		list, on := next(inst["volume_id"].(string)), q.in["protected"] == true
		if protects(list) == on {
			stop(409, "wrong_state", "The server is like that already, or will be after the next restart")
		}
		change := obj{"action": "remove", "source": lobby.Source, "project_id": protect.Project}
		if on {
			change["action"], change["version_id"] = "install", protect.Version
			if slices.ContainsFunc(list, ours) {
				change["action"] = "enable"
			}
		}
		return m.changeTo(q, inst, m.change(inst, list, change))
	}
}
