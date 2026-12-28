package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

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
	h["installAddon"] = change(func(q *req, a *mocklog.Addons, running bool) {
		x := m.findAddon(q.in["project_id"])
		at := slices.IndexFunc(x.versions(), func(v obj) bool { return v["version_id"] == q.in["version_id"] })
		if at < 0 {
			stop(404, "not_found", "No such version")
		}
		v := x.versions()[at]
		if v["problem"] != nil {
			stop(409, "archive_invalid", "This file is neither a .mcaddon nor a .mcpack nor a .zip")
		}
		if v["manual_url"] != nil {
			stop(409, "plugin_manual_download", "The author of this add-on only allows downloads on CurseForge. Download it there, and then upload the file")
		}
		if err := a.Add(v["file_name"].(string), bytes.NewReader(x.file()), running); err != nil {
			panic(err)
		}
	})
	h["searchAddons"] = func(q *req) any {
		m.usable("curseforge")
		items := []obj{}
		for i, x := range catalogAddons {
			if strings.Contains(strings.ToLower(x.name), strings.ToLower(q.URL.Query().Get("q"))) {
				items = append(items, obj{"project_id": x.id, "name": x.name, "summary": x.summary, "url": x.url(), "downloads": x.downloads,
					"picture_url": "/api/v1/plugin-pictures?" + url.Values{"address": {x.url() + ".png"}}.Encode(), "updated_at": time.Now().UTC().AddDate(0, 0, -i)})
			}
		}
		return obj{"items": items, "next_cursor": nil}
	}
	h["listAddonVersions"] = func(q *req) any {
		return obj{"items": m.findAddon(q.URL.Query().Get("project_id")).versions()}
	}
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

// catalogAddon is an add-on in the mock catalog. Each has the same files.
type catalogAddon struct {
	id, name, summary, pack string
	downloads               int
	beta                    bool
}

var catalogAddons = []catalogAddon{
	{"400001", "Better Dragons", "Dragons to find, tame and ride", "44444444-4444-4444-8444-444444444401", 1200000, false},
	{"400002", "Tree Chopper", "Cut a whole tree by breaking one block", "44444444-4444-4444-8444-444444444402", 640000, true},
	{"400003", "Cozy Furniture", "Chairs, lamps and tables for every room", "44444444-4444-4444-8444-444444444403", 90000, false},
}

func (x catalogAddon) url() string { return "https://example.invalid/curseforge/" + x.id }

// versions are a file that works, one that has to be downloaded by hand, and
// one that is no add-on.
func (x catalogAddon) versions() []obj {
	version := func(id, number, end string, manual, problem any) obj {
		return obj{"version_id": id, "name": x.name + " " + number, "file_name": strings.ReplaceAll(x.name, " ", "-") + "-" + number + end, "channel": "release", "published_at": now(),
			"size_bytes": 3 << 20, "minecraft_versions": []string{"26.70", "26.60"}, "manual_url": manual, "problem": problem}
	}
	return []obj{
		version("3", "1.2.0", ".mcaddon", nil, nil),
		version("2", "1.1.0", ".mcaddon", x.url()+"/files/2", nil),
		version("1", "1.0.0", ".rar", nil, "not_an_addon"),
	}
}

func (x catalogAddon) file() []byte {
	module, needs := obj{"type": "data", "uuid": strings.Replace(x.pack, "4", "5", 1), "version": []int{1, 0, 0}}, []obj{}
	if x.beta {
		module["type"], module["language"], module["entry"] = "script", "javascript", "scripts/main.js"
		needs = append(needs, obj{"module_name": "@minecraft/server", "version": "2.1.0-beta"})
	}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, err := z.Create("manifest.json")
	if err == nil {
		err = json.NewEncoder(w).Encode(obj{"format_version": 2, "modules": []obj{module}, "dependencies": needs,
			"header": obj{"name": x.name, "description": x.summary, "uuid": x.pack, "version": []int{1, 2, 0}}})
	}
	if err := errors.Join(err, z.Close()); err != nil {
		panic(err)
	}
	return b.Bytes()
}

func (m *mock) findAddon(id any) catalogAddon {
	m.usable("curseforge")
	i := slices.IndexFunc(catalogAddons, func(x catalogAddon) bool { return x.id == id })
	if i < 0 {
		stop(404, "not_found", "No such add-on")
	}
	return catalogAddons[i]
}

func checkBedrock(settings obj) {
	if settings["pvp"] != nil || settings["hardcore"] != nil || settings["gamemode"] == "spectator" {
		stop(400, "invalid_request", "A Bedrock server does not have this setting")
	}
	if d := settings["view_distance"]; d != nil && toInt(d) < 5 {
		stop(400, "invalid_request", "The view distance of a Bedrock server is at least 5")
	}
}
