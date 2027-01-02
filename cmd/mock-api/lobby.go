package main

import (
	"slices"

	"craftmatrix/lobby"
)

// lobbyHandlers show a lobby in which somebody has marked one spot.
func (m *mock) lobbyHandlers(h map[string]handlerFunc) {
	hidden := map[string][]any{} // by server
	view := func(inst obj) obj {
		if inst["kind"] != "server" || inst["software"] == "bedrock" {
			stop(409, "wrong_state", "Only Java servers can be a lobby")
		}
		is := func(o obj) bool {
			return o["source"] == lobby.Source && o["project_id"] == lobby.Project && o["enabled"] == true
		}
		vol, state := inst["volume_id"].(string), "off"
		if inst["software"] != "paper" {
			state = "not_supported"
		} else if slices.ContainsFunc(m.plugins[vol], is) {
			state = "on"
		} else if s := m.staged[vol]; s != nil && s["state"] == "staged" && slices.ContainsFunc(s["items"].([]obj), is) {
			state = "waiting"
		}
		out := obj{"state": state, "plugin_version": lobby.Version, "proxy_id": inst["proxy_id"], "servers": []obj{}, "spots": nil, "proxy_answers": nil}
		if state == "on" {
			out["spots"] = 1
		}
		if inst["proxy_id"] == nil {
			return out
		}
		free := state == "on"
		for _, b := range m.find("proxies", inst["proxy_id"].(string))["backends"].([]obj) {
			if b["server_id"] == inst["id"] {
				continue
			}
			id, up := inst["id"].(string), "online"
			if b["server_id"] != nil && m.find("instances", b["server_id"].(string))["state"] != "running" {
				up = "offline"
			}
			x := obj{"backend_id": b["id"], "server_id": b["server_id"], "alias": b["alias"], "state": up, "hidden": slices.Contains(hidden[id], b["id"]), "spot": nil}
			if free && x["hidden"] == false {
				x["spot"], free = 1, false
			}
			out["servers"] = append(out["servers"].([]obj), x)
		}
		return out
	}
	h["getLobby"] = func(q *req) any { return view(m.find("instances", q.id())) }
	h["updateLobby"] = func(q *req) any {
		inst := m.find("instances", q.id())
		hidden[q.id()] = q.in["hidden"].([]any)
		m.audit("user", q.user, q.op, "instance", inst, "succeeded")
		return view(inst)
	}
}
