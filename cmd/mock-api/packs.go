package main

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"

	"craftmatrix/internal/speccheck"
)

const (
	dataPack     = "data_pack"
	resourcePack = "resource_pack"
	packFolder   = "world/datapacks"
	packOff      = ".disabled"
	packHost     = "http://panel.example.invalid"
)

// packsOf returns what the mock knows about the packs of a server.
func (m *mock) packsOf(inst obj, kind string) []obj {
	if inst["kind"] != "server" {
		stop(409, "wrong_state", "Only servers have packs")
	}
	if kind == dataPack {
		return m.dataPacks(inst)["items"].([]obj)
	}
	out := []obj{}
	for _, state := range []string{"active", "pending"} {
		if p := m.packIn(m.revision(inst, state)); p != nil {
			out = append(out, p)
		}
	}
	return out
}

func packUpdate(o obj) any {
	if o["version_id"] == "1.0.0" {
		return obj{"version_id": "1.1.0", "version_name": "1.1.0"}
	}
	return nil
}

func (m *mock) dataPacks(inst obj) obj {
	id, items := inst["id"].(string), []obj{}
	folder, problem := m.files[id].Folder(packFolder)
	if problem != "" {
		return obj{"folder": packFolder, "items": items}
	}
	for _, f := range folder["items"].([]obj) {
		name, off := strings.CutSuffix(f["name"].(string), packOff)
		if f["type"] == "file" && !strings.HasSuffix(name, ".zip") {
			continue
		}
		o := obj{"file_name": name, "type": f["type"], "size_bytes": f["size_bytes"], "enabled": !off, "source": nil, "project_id": nil, "name": name, "url": nil,
			"version_id": nil, "version_name": nil, "update": nil, "added_at": f["modified_at"]}
		if known := m.packs[id][name]; known != nil {
			merge(o, known)
			o["update"] = packUpdate(o)
		}
		items = append(items, o)
	}
	return obj{"folder": packFolder, "items": items}
}

// published checks a version as the real API does, and describes it.
func (m *mock) published(kind string, in obj) (project, obj) {
	p, v := m.lookup(in["source"], in["project_id"]), in["version_id"]
	switch {
	case v != "1.0.0" && v != "1.1.0":
		stop(404, "not_found", "No such version")
	case !slices.Contains(p.software, kind):
		stop(409, "plugin_incompatible", p.name+" does not fit this server")
	}
	return p, obj{"source": p.source, "project_id": p.id, "name": p.name, "url": p.url(), "version_id": v, "version_name": v}
}

// packIn returns the resource pack that a settings revision offers, or nil.
func (m *mock) packIn(rev obj) obj {
	if rev == nil {
		return nil
	}
	props, _ := rev["config"].(obj)["settings"].(obj)["properties"].(obj)
	address, _ := props["resource-pack"].(string)
	if address == "" {
		return nil
	}
	o := obj{"address": address, "hosted": strings.HasPrefix(address, packHost), "required": props["require-resource-pack"] == "true", "prompt": nil,
		"source": nil, "project_id": nil, "name": address, "url": nil, "version_id": nil, "version_name": nil, "size_bytes": nil}
	var prompt struct{ Text string }
	if s, _ := props["resource-pack-prompt"].(string); json.Unmarshal([]byte(s), &prompt) == nil {
		o["prompt"] = prompt.Text
	}
	merge(o, m.offered[address])
	o["update"] = packUpdate(o)
	return o
}

func (m *mock) resourcePackView(inst obj) obj {
	if inst["kind"] != "server" {
		stop(409, "wrong_state", "Only servers have packs")
	}
	orNil := func(o obj) any {
		if o == nil {
			return nil
		}
		return o
	}
	active := m.packIn(m.revision(inst, "active"))
	out := obj{"active": orNil(active), "waiting": nil, "upload_address": packHost}
	all := m.revisions[inst["id"].(string)]
	last := all[len(all)-1]
	if last["state"] != "pending" && last["state"] != "failed" {
		return out
	}
	next := m.packIn(last)
	text := func(o obj) string { b, _ := json.Marshal(o); return string(b) }
	if text(next) != text(active) {
		out["waiting"] = obj{"state": last["state"], "error": last["error"], "pack": orNil(next)}
	}
	return out
}

func (m *mock) setPack(q *req, set obj) (view obj, job any) {
	inst := m.find("instances", q.id())
	base := m.revision(inst, "pending")
	if base == nil {
		base = m.revision(inst, "active")
	}
	config := maps.Clone(base["config"].(obj))
	settings := maps.Clone(config["settings"].(obj))
	props, _ := settings["properties"].(obj)
	settings["properties"] = merge(merge(obj{}, props), set)
	config["settings"] = settings
	_, job = m.saveRevision(q, inst, config)
	return m.resourcePackView(inst), job
}

func (m *mock) packHandlers(h map[string]handlerFunc) {
	server := func(q *req) (obj, string) {
		inst := m.find("instances", q.id())
		if inst["kind"] != "server" {
			stop(409, "wrong_state", "Only servers have packs")
		}
		return inst, inst["id"].(string)
	}
	changed := func(q *req, inst obj) any {
		m.audit("user", q.user, q.op, "instance", inst, "succeeded")
		return m.dataPacks(inst)
	}
	// place adds a file, and takes away another version of the same project.
	place := func(inst, known obj, name, content string) {
		id, end := inst["id"].(string), ""
		for old, k := range m.packs[id] {
			if k["source"] != known["source"] || k["project_id"] != known["project_id"] {
				continue
			}
			// A pack that was off stays off.
			if at := packFolder + "/" + old + packOff; m.files[id].Has(at) {
				end = packOff
				delete(m.files[id], at)
			}
			delete(m.files[id], packFolder+"/"+old)
			delete(m.packs[id], old)
		}
		if m.packs[id] == nil {
			m.packs[id] = map[string]obj{}
		}
		m.packs[id][name] = known
		m.files[id].Put(packFolder+"/"+name+end, content, true)
	}
	path := func(id, name string) string {
		for _, end := range []string{"", packOff} {
			if m.files[id].Has(packFolder + "/" + name + end) {
				return packFolder + "/" + name + end
			}
		}
		stop(404, "not_found", "No such data pack")
		return ""
	}
	h["listDataPacks"] = func(q *req) any { inst, _ := server(q); return m.dataPacks(inst) }
	h["installDataPack"] = func(q *req) any {
		inst, _ := server(q)
		m.available(inst)
		p, known := m.published(dataPack, q.in)
		place(inst, known, p.file(q.in["version_id"].(string)), "PK mock")
		return changed(q, inst)
	}
	h["uploadDataPack"] = func(q *req) any {
		inst, _ := server(q)
		m.available(inst)
		b, _ := io.ReadAll(q.Body)
		if !strings.HasPrefix(string(b), "PK") {
			stop(400, "invalid_request", "This is not a .zip file")
		}
		name := q.URL.Query().Get("file_name")
		place(inst, obj{"source": "manual", "project_id": name, "version_id": "mock"}, name, string(b))
		return changed(q, inst)
	}
	h["updateDataPack"] = func(q *req) any {
		inst, id := server(q)
		m.available(inst)
		name := q.in["file_name"].(string)
		from, to := path(id, name), packFolder+"/"+name
		if m.files[id][from] == nil {
			stop(409, "wrong_state", "A folder cannot be turned off")
		}
		if q.in["enabled"] == false {
			to += packOff
		}
		if from != to {
			m.files[id][to] = m.files[id][from]
			delete(m.files[id], from)
		}
		return changed(q, inst)
	}
	h["removeDataPack"] = func(q *req) any {
		inst, id := server(q)
		m.available(inst)
		name := q.URL.Query().Get("file_name")
		m.files[id].Change([]any{obj{"action": "delete", "path": path(id, name)}})
		delete(m.packs[id], name)
		return changed(q, inst)
	}

	h["getResourcePack"] = func(q *req) any { inst, _ := server(q); return m.resourcePackView(inst) }
	h["saveResourcePack"] = func(q *req) any {
		server(q)
		set := obj{"require-resource-pack": "false", "resource-pack-prompt": ""}
		if q.in["required"] == true {
			set["require-resource-pack"] = "true"
		}
		if s, _ := q.in["prompt"].(string); s != "" {
			b, _ := json.Marshal(obj{"text": s})
			set["resource-pack-prompt"] = string(b)
		}
		if in, ok := q.in["pack"].(obj); ok {
			address, known := "", obj{"source": "manual", "project_id": in["project_id"], "name": in["project_id"], "version_id": in["version_id"], "size_bytes": 1 << 20}
			if in["source"] == "manual" {
				sha := in["version_id"].(string)
				if !m.uploads["pack"+sha] {
					stop(404, "not_found", "Upload the file first")
				}
				address = packHost + "/api/v1/resource-packs/" + sha + ".zip"
			} else {
				p, k := m.published(resourcePack, in)
				known = merge(k, obj{"size_bytes": 1 << 20})
				address = p.url() + "/" + p.file(in["version_id"].(string))
				if p.source == "curseforge" {
					address = packHost + "/api/v1/resource-packs/" + sha1Of(address) + ".zip"
				}
			}
			m.offered[address] = known
			set["resource-pack"], set["resource-pack-sha1"] = address, sha1Of(address)
		}
		view, job := m.setPack(q, set)
		return obj{"resource_pack": view, "job": job}
	}
	h["removeResourcePack"] = func(q *req) any {
		server(q)
		view, _ := m.setPack(q, obj{"resource-pack": "", "resource-pack-sha1": "", "require-resource-pack": "false", "resource-pack-prompt": ""})
		return view
	}
	h["uploadResourcePack"] = func(q *req) any {
		b, _ := io.ReadAll(q.Body)
		if !strings.HasPrefix(string(b), "PK") {
			stop(400, "invalid_request", "This is not a .zip file")
		}
		sha := sha1Of(string(b))
		m.uploads["pack"+sha] = true
		return obj{"project_id": q.URL.Query().Get("file_name"), "version_id": sha, "size_bytes": len(b)}
	}
	h["downloadResourcePack"] = func(*req) any { return nil } // see resourcePackFile
}

func (m *mock) resourcePackFile(w http.ResponseWriter, _ *http.Request) {
	speccheck.WriteError(w, 404, "not_found", "The mock keeps no files")
}

func sha1Of(s string) string {
	h := sha1.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}
