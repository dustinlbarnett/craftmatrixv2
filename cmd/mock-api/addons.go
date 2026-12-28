package main

import (
	"errors"

	"craftmatrix/internal/agent/ops/addon"
	"craftmatrix/internal/mocklog"
)

const (
	imgBedrock = "00000000-0000-4000-8000-000000000103"
	tplBedrock = "00000000-0000-4000-8000-000000000204"
	// newestBedrock is what a template without a version deploys.
	newestBedrock = "1.26.71.1"
)

func (m *mock) addonHandlers(h map[string]handlerFunc) {
	// change runs f on the add-ons of the server and answers with all of them.
	change := func(f func(q *req, a *mocklog.Addons, running bool)) handlerFunc {
		return func(q *req) any {
			inst := m.find("instances", q.id())
			if inst["software"] != "bedrock" {
				stop(409, "wrong_state", "Only Bedrock servers have add-ons")
			}
			a := m.addons[q.id()]
			if f != nil {
				f(q, a, inst["state"] == "running")
				m.audit("user", q.user, q.op, "instance", inst, "succeeded")
			}
			return a.View()
		}
	}
	h["listAddons"] = change(nil)
	h["uploadAddon"] = change(func(q *req, a *mocklog.Addons, running bool) {
		err := a.Add(q.URL.Query().Get("file_name"), q.Body, running)
		if invalid := addon.Invalid(""); errors.As(err, &invalid) {
			stop(409, "archive_invalid", invalid.Error())
		} else if err != nil {
			stop(400, "invalid_request", "The upload broke off")
		}
	})
	h["updateAddon"] = change(func(q *req, a *mocklog.Addons, running bool) {
		if !a.Turn(q.PathValue("addon_id"), q.in["enabled"] == true, running) {
			stop(404, "not_found", "No such add-on")
		}
	})
	h["removeAddon"] = change(func(q *req, a *mocklog.Addons, running bool) {
		if !a.Remove(q.PathValue("addon_id"), running) {
			stop(404, "not_found", "No such add-on")
		}
	})
	h["turnOnBetaApis"] = change(func(_ *req, a *mocklog.Addons, running bool) { a.TurnOnBeta(running) })
}

func checkBedrock(settings obj) {
	if settings["pvp"] != nil || settings["hardcore"] != nil || settings["gamemode"] == "spectator" {
		stop(400, "invalid_request", "A Bedrock server does not have this setting")
	}
	if d := settings["view_distance"]; d != nil && toInt(d) < 5 {
		stop(400, "invalid_request", "The view distance of a Bedrock server is at least 5")
	}
}
