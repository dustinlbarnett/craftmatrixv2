package main

import (
	"net/http"
	"slices"
	"strconv"

	"craftmatrix/internal/mocklog"
	"craftmatrix/internal/worldmap"
	"craftmatrix/lobby"
)

// mapHandlers show a live map with a sample world.
func (m *mock) mapHandlers(h map[string]handlerFunc) {
	is := func(o obj) bool {
		return o["source"] == lobby.Source && o["project_id"] == worldmap.Project && o["enabled"] == true
	}
	java := func(inst obj) bool { return inst["kind"] == "server" && inst["software"] != "bedrock" }
	// next is the list of plugins after a restart.
	next := func(inst obj) []obj {
		vol := inst["volume_id"].(string)
		if s := m.staged[vol]; s != nil && s["state"] == "staged" {
			return slices.Clone(s["items"].([]obj))
		}
		return slices.Clone(m.plugins[vol])
	}
	h["getMap"] = func(q *req) any {
		inst := m.find("instances", q.id())
		out := obj{"state": "off", "maps": []obj{}, "players": []obj{}}
		switch {
		case !java(inst):
			out["state"] = "not_supported"
		case slices.ContainsFunc(m.plugins[inst["volume_id"].(string)], is):
			out["state"], out["maps"] = "on", mocklog.MapWorlds()
			if inst["state"] == "running" {
				out["players"] = mocklog.MapPlayers()
			}
		case slices.ContainsFunc(next(inst), is):
			out["state"] = "waiting"
		}
		return out
	}
	h["updateMap"] = func(q *req) any {
		inst := m.find("instances", q.id())
		if !java(inst) {
			stop(409, "unsupported_software", "Only Java servers have a map")
		}
		m.available(inst)
		list := next(inst)
		on := slices.ContainsFunc(list, is)
		change := obj{"action": "remove", "source": lobby.Source, "project_id": worldmap.Project}
		switch {
		case q.in["enabled"] == on:
			stop(409, "wrong_state", "The map is like that already, or will be after the next restart")
		case !on && q.in["eula_accepted"] != true:
			stop(409, "eula_not_accepted", "The map needs files of the game, so accept the Minecraft EULA first")
		case !on:
			change["action"], change["version_id"] = "install", "mock-map"
			if slices.ContainsFunc(list, func(o obj) bool { return o["name"] == "BlueMap" }) {
				change["action"] = "enable"
			}
		}
		return m.changeTo(q, inst, m.change(inst, list, change))
	}
	h["getMapTile"] = func(*req) any { return nil } // see mapTile
}

func (m *mock) mapTile(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	n := func(name string) int { v, _ := strconv.Atoi(q.Get(name)); return v }
	b := mocklog.MapTile(q.Get("map"), n("level"), n("x"), n("z"))
	w.Header().Set("Cache-Control", "private, max-age=30")
	if b == nil {
		w.WriteHeader(204)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Write(b)
}
