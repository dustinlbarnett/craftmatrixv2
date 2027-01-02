package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"time"

	"craftmatrix/contracts"
	"craftmatrix/internal/mocklog"
	"craftmatrix/internal/platform/s3"
	"craftmatrix/internal/speccheck"
	"craftmatrix/internal/worldmap"
	"craftmatrix/pkg/enroll"
)

type obj = map[string]any

type instance struct {
	State, Desired string
	Spec           obj
	Volume         string
	Files          mocklog.Files
	Outside        []obj // servers of a proxy that the platform does not run
	Players        mocklog.Players
	Addons         mocklog.Addons
	Plugins        []any // in use
	Revision       int   // of Plugins
	Staged         obj   // the sync_plugins request that waits for a start
}

type operation struct {
	request obj
	view    obj
}

type upload struct {
	content, name  string
	size, received int64
	view           obj
}

// received is a backup from another host. It goes when something uses it.
type received struct{ size, here int64 }

type mock struct {
	mu         sync.Mutex
	hostID     string
	step       time.Duration
	network    any           // revision of the host list
	agent      *enroll.Agent // nil in plain HTTP mode
	instances  map[string]*instance
	volumes    map[string]bool
	ops        map[string]*operation
	uploads    map[string]*upload
	logged     map[string]bool          // instances that ever ran, also removed ones
	backups    map[string]obj           // what a restore brings back
	saved      map[string]mocklog.Files // what is in each backup that was made here
	received   map[string]*received
	files      map[string]bool   // SHA-256 of stored plugin files
	addonFiles map[string][]byte // by SHA-256
	failNext   map[string]string // action to error code
	offline    time.Time
	version    string
	update     any // the last update of the agent
}

func newMock(hostID string, step time.Duration) *mock {
	return &mock{hostID: hostID, step: step, version: "0.1.0-mock", instances: map[string]*instance{}, volumes: map[string]bool{},
		ops: map[string]*operation{}, uploads: map[string]*upload{}, files: map[string]bool{}, addonFiles: map[string][]byte{}, backups: map[string]obj{}, saved: map[string]mocklog.Files{}, received: map[string]*received{}, logged: map[string]bool{hostID: true}, failNext: map[string]string{}}
}

var steps = map[string][]string{
	"deploy":             {"pull_image", "create_volume", "write_config", "create_container", "start", "health_check"},
	"import":             {"pull_image", "create_volume", "unpack", "write_config", "create_container", "start", "health_check"},
	"start":              {"start", "health_check"},
	"stop":               {"warn_players", "save_world", "stop"},
	"restart":            {"warn_players", "save_world", "stop", "start", "health_check"},
	"kill":               {"kill"},
	"remove":             {"warn_players", "save_world", "stop", "remove_container"},
	"configure_instance": {"warn_players", "save_world", "stop", "write_config", "create_container", "start", "health_check"},
	"configure_proxy":    {"write_config", "stop", "start", "health_check"},
	"sync_plugins":       {"check_files"},
	"manage_players":     {"run_commands"},
	"delete_volume":      {"delete_volume"},
	"backup":             {"pause_saving", "copy_files", "resume_saving"},
	"upload_backup":      {"upload"},
	"restore_backup":     {"unpack_backup", "warn_players", "save_world", "stop", "restore_files", "write_config", "start", "health_check"},
	"restore_files":      {"unpack_backup"},
	"replace_world":      {"unpack", "warn_players", "save_world", "stop", "replace_world", "start", "health_check"},
}

// failAt is the step that shows a simulated error.
var failAt = map[string]string{
	"image_pull_failed": "pull_image", "port_unavailable": "create_container", "not_enough_disk": "create_volume",
	"start_failed": "start", "health_check_failed": "health_check", "stop_timeout": "stop",
	"archive_invalid": "unpack", "config_rolled_back": "health_check", "volume_missing": "create_volume",
	"volume_in_use": "delete_volume", "plugin_file_missing": "check_files", "plugin_file_conflict": "check_files",
	"backup_missing": "unpack_backup", "upload_failed": "upload", "download_failed": "fetch_backup",
}

func fail(w http.ResponseWriter, status int, code, msg string) {
	speccheck.WriteError(w, status, code, msg)
}

func (m *mock) handler() (http.Handler, error) {
	c, err := speccheck.New(contracts.Agent)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	lock := func(f http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { m.mu.Lock(); defer m.mu.Unlock(); f(w, r) }
	}
	// Like the real agent, it does other work while a file is on its way.
	receive := func(f http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			b, err := io.ReadAll(r.Body)
			if err != nil {
				fail(w, 400, "invalid_request", "The upload broke off")
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(b))
			lock(f)(w, r)
		}
	}
	mux.HandleFunc("POST /v1/enrollment/begin", lock(m.begin))
	mux.HandleFunc("POST /v1/enrollment/complete", lock(m.install))
	mux.HandleFunc("POST /v1/certificate", lock(m.renew))
	mux.HandleFunc("PUT /v1/certificate", lock(m.install))
	mux.HandleFunc("GET /v1/status", lock(m.status))
	mux.HandleFunc("PUT /v1/agent", lock(m.updateAgent))
	mux.HandleFunc("GET /v1/operations", lock(m.listOps))
	mux.HandleFunc("PUT /v1/operations/{id}", lock(m.startOp))
	mux.HandleFunc("GET /v1/operations/{id}", m.getOp)
	mux.HandleFunc("DELETE /v1/operations/{id}", lock(m.ackOp))
	mux.HandleFunc("GET /v1/instances/{id}/players", lock(m.forInstance(func(i *instance, w http.ResponseWriter, _ *http.Request) {
		speccheck.WriteJSON(w, 200, i.Players.View())
	})))
	mux.HandleFunc("GET /v1/instances/{id}/online-players", lock(m.forInstance(func(i *instance, w http.ResponseWriter, _ *http.Request) {
		if i.State != "running" {
			fail(w, 409, "not_running", "The server is not running")
			return
		}
		speccheck.WriteJSON(w, 200, i.Players.OnlineView())
	})))
	mux.HandleFunc("POST /v1/instances/{id}/kick", lock(m.forInstance(func(i *instance, w http.ResponseWriter, r *http.Request) {
		var in struct{ Name string }
		_ = json.NewDecoder(r.Body).Decode(&in) // checked by the contract
		switch {
		case i.State != "running":
			fail(w, 409, "not_running", "The server is not running")
		case !i.Players.Kick(in.Name):
			fail(w, 404, "not_found", in.Name+" is not online")
		default:
			w.WriteHeader(204)
		}
	})))
	mux.HandleFunc("POST /v1/instances/{id}/command", lock(m.forInstance(func(i *instance, w http.ResponseWriter, r *http.Request) {
		switch {
		case i.Spec["kind"] == "proxy":
			fail(w, 400, "invalid_request", "A proxy takes no commands")
		case i.State != "running":
			fail(w, 409, "not_running", "The server is not running")
		default:
			speccheck.WriteJSON(w, 200, mocklog.Answer(i.Spec["software"], body(r)["command"].(string)))
		}
	})))
	mux.HandleFunc("GET /v1/instances/{id}/config-files", lock(m.forInstance(func(i *instance, w http.ResponseWriter, _ *http.Request) {
		speccheck.WriteJSON(w, 200, i.Files.List())
	})))
	mux.HandleFunc("GET /v1/instances/{id}/config-files/content", lock(m.forInstance(readFile)))
	mux.HandleFunc("PUT /v1/instances/{id}/config-files/content", lock(m.forInstance(stageFile)))
	mux.HandleFunc("DELETE /v1/instances/{id}/config-files/content", lock(m.forInstance(discardFile)))
	mux.HandleFunc("GET /v1/instances/{id}/files", lock(m.forInstance(listFolder)))
	mux.HandleFunc("POST /v1/instances/{id}/files", lock(m.forInstance(changeFiles)))
	mux.HandleFunc("POST /v1/instances/{id}/files/unzip", lock(m.forInstance(unzipFile)))
	mux.HandleFunc("GET /v1/instances/{id}/files/content", lock(m.forInstance(downloadFile)))
	mux.HandleFunc("PUT /v1/instances/{id}/files/content", receive(m.forInstance(uploadFile)))
	mux.HandleFunc("GET /v1/instances/{id}/addons", lock(m.addons(nil)))
	mux.HandleFunc("POST /v1/instances/{id}/addons", receive(m.addons(func(a *mocklog.Addons, r *http.Request, running bool) bool {
		return a.Add(r.URL.Query().Get("file_name"), r.Body, running) == nil
	})))
	mux.HandleFunc("PUT /v1/instances/{id}/addons/{addon_id}", lock(m.addons(func(a *mocklog.Addons, r *http.Request, running bool) bool {
		return a.Turn(r.PathValue("addon_id"), body(r)["enabled"] == true, running)
	})))
	mux.HandleFunc("DELETE /v1/instances/{id}/addons/{addon_id}", lock(m.addons(func(a *mocklog.Addons, r *http.Request, running bool) bool {
		return a.Remove(r.PathValue("addon_id"), running)
	})))
	mux.HandleFunc("POST /v1/instances/{id}/beta-apis", lock(m.addons(func(a *mocklog.Addons, _ *http.Request, running bool) bool {
		a.TurnOnBeta(running)
		return true
	})))
	mux.HandleFunc("GET /v1/log-sets", lock(m.logSets))
	mux.HandleFunc("GET /v1/log-sets/{id}/lines", lock(m.logs))
	mux.HandleFunc("GET /v1/log-sets/{id}/download", lock(m.downloadLogs))
	mux.HandleFunc("GET /v1/log-sets/{id}/stream", m.followLogs)
	mux.HandleFunc("GET /v1/metrics", lock(m.metrics))
	mux.HandleFunc("PUT /v1/network", lock(func(w http.ResponseWriter, r *http.Request) {
		m.network = body(r)["revision"]
		w.WriteHeader(204)
	}))
	mux.HandleFunc("PUT /v1/settings", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	mux.HandleFunc("GET /v1/instances/{id}/plugin-files", lock(m.pluginFiles))
	mux.HandleFunc("GET /v1/instances/{id}/map", lock(m.forInstance(readMap)))
	mux.HandleFunc("GET /v1/instances/{id}/map/tile", lock(m.forInstance(readMapTile)))
	mux.HandleFunc("PUT /v1/plugin-files/{sha256}", lock(m.storePluginFile))
	mux.HandleFunc("PUT /v1/pack-files/{sha256}", lock(m.storePluginFile))
	mux.HandleFunc("PUT /v1/addon-files/{sha256}", lock(func(w http.ResponseWriter, r *http.Request) {
		var file bytes.Buffer
		r.Body = io.NopCloser(io.TeeReader(r.Body, &file))
		m.storePluginFile(w, r)
		m.addonFiles[r.PathValue("sha256")] = file.Bytes()
	}))
	mux.HandleFunc("DELETE /v1/backups/{id}", lock(func(w http.ResponseWriter, r *http.Request) {
		delete(m.backups, r.PathValue("id"))
		delete(m.saved, r.PathValue("id"))
		delete(m.received, r.PathValue("id"))
		w.WriteHeader(204)
	}))
	mux.HandleFunc("GET /v1/backups/{id}", lock(func(w http.ResponseWriter, r *http.Request) {
		if info := m.backup(r.PathValue("id")); info != nil {
			speccheck.WriteJSON(w, 200, obj{"size_bytes": len(mocklog.ArchiveFile()), "info": info})
			return
		}
		fail(w, 404, "not_found", "No such backup")
	}))
	mux.HandleFunc("GET /v1/backups/{id}/files", lock(func(w http.ResponseWriter, r *http.Request) {
		if m.backup(r.PathValue("id")) == nil {
			fail(w, 404, "not_found", "No such backup")
			return
		}
		speccheck.WriteJSON(w, 200, m.saved[r.PathValue("id")].Contents())
	}))
	mux.HandleFunc("PUT /v1/backups/{id}", lock(m.receiveBackup))
	mux.HandleFunc("PATCH /v1/backups/{id}/content", receive(m.writeBackup))
	mux.HandleFunc("GET /v1/backups/{id}/content", lock(func(w http.ResponseWriter, r *http.Request) {
		if m.backup(r.PathValue("id")) == nil {
			fail(w, 404, "not_found", "No such backup")
			return
		}
		w.Header().Set("Content-Type", "application/gzip")
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(mocklog.ArchiveFile()))
	}))
	mux.HandleFunc("GET /v1/import-folder", func(w http.ResponseWriter, _ *http.Request) { speccheck.WriteJSON(w, 200, mocklog.ImportFolder()) })
	mux.HandleFunc("GET /v1/uploads/{id}/forwarding-secret", lock(func(w http.ResponseWriter, r *http.Request) {
		if u := m.uploads[r.PathValue("id")]; u == nil || u.content != "proxy" || u.view["state"] != "ready" {
			fail(w, 404, "not_found", "No such proxy import")
			return
		}
		speccheck.WriteJSON(w, 200, obj{"secret": "mock-forwarding-secret"})
	}))
	mux.HandleFunc("PUT /v1/uploads/{id}", lock(m.createUpload))
	mux.HandleFunc("GET /v1/uploads/{id}", lock(m.getUpload))
	mux.HandleFunc("PATCH /v1/uploads/{id}", lock(m.chunk))
	mux.HandleFunc("DELETE /v1/uploads/{id}", lock(m.deleteUpload))
	checked := c.Wrap(mux)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		offline := time.Now().Before(m.offline)
		m.mu.Unlock()
		if offline {
			panic(http.ErrAbortHandler) // drops the connection without an answer
		}
		waiting := m.agent != nil && !m.agent.Enrolled()
		enrolling := r.URL.Path == "/v1/enrollment/begin" || r.URL.Path == "/v1/enrollment/complete"
		if waiting && !enrolling {
			fail(w, 403, "not_enrolled", "This agent waits for enrollment")
			return
		}
		if !waiting && enrolling {
			fail(w, 409, "already_enrolled", "This agent is already enrolled")
			return
		}
		checked.ServeHTTP(w, r)
	}), nil
}

func body(r *http.Request) obj {
	var o obj
	json.NewDecoder(r.Body).Decode(&o)
	return o
}

// mockKey is a random value with the shape of a WireGuard public key.
var mockKey = func() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}()

func (m *mock) begin(w http.ResponseWriter, r *http.Request) {
	in := body(r)
	nonce, err := base64.StdEncoding.DecodeString(in["nonce"].(string))
	if err != nil || len(nonce) != 32 || in["host_id"] != m.hostID {
		fail(w, 400, "invalid_request", "Wrong host id or nonce")
		return
	}
	csr, proof, err := m.agent.Begin(nonce)
	if err != nil {
		fail(w, 409, "already_enrolled", err.Error())
		return
	}
	speccheck.WriteJSON(w, 200, obj{"csr_pem": enroll.CSRPEM(csr), "proof": proof, "wireguard_public_key": mockKey})
}

func (m *mock) renew(w http.ResponseWriter, r *http.Request) {
	if m.agent == nil {
		fail(w, 403, "not_enrolled", "Plain HTTP mode has no certificate")
		return
	}
	csr, err := m.agent.Request()
	if err != nil {
		fail(w, 500, "internal", err.Error())
		return
	}
	speccheck.WriteJSON(w, 200, obj{"csr_pem": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csr}))})
}

func (m *mock) install(w http.ResponseWriter, r *http.Request) {
	if m.agent == nil {
		fail(w, 403, "not_enrolled", "Plain HTTP mode has no certificate")
		return
	}
	in := body(r)
	if err := m.agent.Install([]byte(in["certificate_pem"].(string)), []byte(in["ca_pem"].(string))); err != nil {
		fail(w, 400, "bad_certificate", err.Error())
		return
	}
	w.WriteHeader(204)
}

func (m *mock) usedPorts() []int {
	ports := []int{22, 9443}
	for _, i := range m.instances {
		if p, ok := i.Spec["network"].(obj)["host_port"].(float64); ok {
			ports = append(ports, int(p))
		}
		if b, ok := i.Spec["network"].(obj)["bedrock"].(obj); ok {
			ports = append(ports, int(b["port"].(float64)))
		}
	}
	return ports
}

func (m *mock) status(w http.ResponseWriter, r *http.Request) {
	list, used := []obj{}, 0
	for id, i := range m.instances {
		s := obj{"instance_id": id, "state": i.State, "desired_state": i.Desired, "players": nil, "volume_size_mb": 850, "plugins_revision": i.Revision, "outside_servers": i.Outside}
		if i.State == "running" {
			s["players"] = obj{"online": 2, "max": 20}
			used += int(i.Spec["memory_mb"].(float64))
		}
		list = append(list, s)
	}
	speccheck.WriteJSON(w, 200, obj{"host_id": m.hostID, "agent_version": m.version, "update": obj{"arch": "amd64", "last": m.update}, "network_revision": m.network, "passive_peers": true,
		"checks":    []obj{{"name": "engine", "result": "pass", "message": nil}, {"name": "memory_limits", "result": "pass", "message": nil}},
		"engine":    obj{"name": "podman", "version": "4.9.3", "rootless": true},
		"cpu_count": 8, "memory_total_mb": 32768, "memory_free_mb": 30000 - used,
		"disk_total_mb": 512000, "disk_free_mb": 400000 - 850*len(m.volumes), "used_ports": m.usedPorts(),
		"certificate_expires_at": nil, "instances": list})
}

// updateAgent checks what the root helper of a real agent checks.
func (m *mock) updateAgent(w http.ResponseWriter, r *http.Request) {
	sum := sha256.New()
	io.Copy(sum, r.Body)
	if m.agent != nil {
		ca := m.agent.CA()
		if _, err := enroll.CheckRelease(r.URL.Query(), ca.Raw, enroll.Fingerprint(ca), time.Now()); err != nil {
			fail(w, 409, "update_refused", err.Error())
			return
		}
	}
	if hex.EncodeToString(sum.Sum(nil)) != r.URL.Query().Get("sha256") {
		fail(w, 400, "hash_mismatch", "The program was damaged on its way to the host")
		return
	}
	code := m.failNext["update"]
	delete(m.failNext, "update")
	if code == "update_refused" {
		fail(w, 409, code, "Simulated failure: "+code)
		return
	}
	version := r.URL.Query().Get("version")
	last := obj{"id": r.URL.Query().Get("id"), "version": version, "state": "running", "message": nil}
	m.update = last
	go func() {
		time.Sleep(5 * m.step)
		m.mu.Lock()
		defer m.mu.Unlock()
		if code != "" {
			last["state"], last["message"] = "failed", "Simulated failure: "+code
			return
		}
		last["state"], m.version = "succeeded", version
	}()
	w.WriteHeader(202)
}

func (m *mock) listOps(w http.ResponseWriter, r *http.Request) {
	items := []obj{}
	for _, o := range m.ops {
		items = append(items, o.view)
	}
	speccheck.WriteJSON(w, 200, obj{"items": items})
}

func (m *mock) startOp(w http.ResponseWriter, r *http.Request) {
	id, in := r.PathValue("id"), body(r)
	if old := m.ops[id]; old != nil {
		if !reflect.DeepEqual(old.request, in) {
			fail(w, 409, "operation_mismatch", "This id was used for a different request")
			return
		}
		speccheck.WriteJSON(w, 200, old.view)
		return
	}
	action := in["action"].(string)
	target, _ := in["instance_id"].(string)
	inst := m.instances[target]
	for _, o := range m.ops {
		if target != "" && o.view["instance_id"] == target && o.view["state"] == "running" {
			fail(w, 409, "instance_busy", "Another operation is running on this instance")
			return
		}
	}
	creates := action == "deploy" || action == "import"
	if target != "" && !creates && inst == nil {
		fail(w, 404, "not_found", "This agent does not manage that instance")
		return
	}

	code := m.failNext[action]
	delete(m.failNext, action)
	spec, _ := in["spec"].(obj)
	switch {
	case code != "":
	case creates && inst != nil:
		fail(w, 409, "instance_busy", "The instance already exists")
		return
	case creates:
		vol := spec["volume_name"].(string)
		create := true
		if v, ok := in["volume"].(obj); ok {
			create = v["create"].(bool)
		}
		if !create && !m.volumes[vol] {
			code = "volume_missing"
		} else if p, ok := spec["network"].(obj)["host_port"].(float64); ok {
			for _, used := range m.usedPorts() {
				if used == int(p) {
					code = "port_unavailable"
				}
			}
		}
		if in["plugins"] != nil && !m.have(in["plugins"]) {
			code = "plugin_file_missing"
		}
		for _, name := range []string{"pack_files", "old_pack_files"} {
			if pack, ok := in[name].(string); ok && !m.files[pack] {
				code = "plugin_file_missing"
			}
		}
		if b, ok := in["backup"].(obj); ok && m.backup(b["id"].(string)) == nil {
			code = "backup_missing"
		}
		for _, a := range objects(in["addons"]) {
			if m.addonFiles[a["sha256"].(string)] == nil {
				code = "plugin_file_missing"
			}
		}
		if action == "import" {
			if u := m.uploads[in["upload_id"].(string)]; u == nil || u.view["state"] != "ready" {
				code = "archive_invalid"
			}
		}
	case action == "manage_players" && inst.State != "running":
		code = "not_running"
	case action == "upload_backup" && m.backups[in["backup_id"].(string)] == nil:
		code = "upload_failed"
	case (action == "restore_backup" || action == "restore_files") && in["download"] == nil && m.backup(in["backup_id"].(string)) == nil:
		code = "backup_missing"
	case action == "sync_plugins" && !m.have(slices.DeleteFunc(slices.Clone(in["plugins"].([]any)), func(p any) bool {
		return slices.ContainsFunc(inst.Plugins, func(q any) bool { return q.(obj)["sha256"] == p.(obj)["sha256"] }) // it is there
	})):
		code = "plugin_file_missing"
	case action == "replace_world":
		if u := m.uploads[in["upload_id"].(string)]; u == nil || u.view["state"] != "ready" {
			code = "archive_invalid"
		}
	case action == "delete_volume":
		vol := in["volume_name"].(string)
		if !m.volumes[vol] {
			code = "volume_missing"
		}
		for _, i := range m.instances {
			if i.Volume == vol {
				code = "volume_in_use"
			}
		}
	}

	stopped := inst != nil && inst.State == "stopped"
	names := slices.Clone(steps[action])
	if in["pack_files"] != nil && action == "configure_instance" {
		names = slices.Insert(names, 3, "update_files")
	} else if in["pack_files"] != nil || in["addons"] != nil || in["backup"] != nil {
		names = slices.Insert(names, 2, "unpack")
	}
	if in["beta_apis"] == true {
		names = append(names, "turn_on_beta_apis")
	}
	if action == "restore_files" && in["restart"] == true {
		names = append(names, "warn_players", "save_world", "stop", "restore_files", "start", "health_check")
	} else if action == "restore_files" {
		names = append(names, "restore_files")
	}
	if action == "sync_plugins" && stopped {
		names = append(names, "write_plugins")
	} else if action == "sync_plugins" && in["restart"] == true {
		names = append(names, "warn_players", "save_world", "stop", "write_plugins", "start", "health_check")
	} else if at := slices.Index(names, "start"); at >= 0 && inst != nil && inst.Staged != nil && action != "restore_backup" && !(stopped && (action == "replace_world" || action == "restore_files")) {
		names = slices.Insert(names, at, "write_plugins")
	}
	if at := slices.Index(names, "start"); at >= 0 && inst != nil && inst.Files.Waiting() && action != "restore_backup" && !(stopped && (action == "replace_world" || action == "restore_files")) {
		names = slices.Insert(names, at, "write_files")
	}
	if in["download"] != nil {
		names = slices.Insert(names, 0, "fetch_backup")
	}
	list := make([]any, len(names))
	isProxy := inst != nil && inst.Spec["kind"] == "proxy"
	for i, n := range names {
		state := "pending"
		restored := stopped && (action == "restore_backup" || action == "restore_files" || action == "replace_world") && (n == "start" || n == "health_check")
		configure := action == "configure_instance" && in["start"] != true || action == "configure_proxy"
		if (isProxy || stopped) && (n == "warn_players" || n == "save_world" || n == "pause_saving" || n == "resume_saving") || restored ||
			configure && stopped && (n == "stop" || n == "start" || n == "health_check" || n == "write_files" || n == "write_plugins") ||
			stopped && n == "stop" || creates && in["start"] == false && (n == "start" || n == "health_check") {
			state = "skipped"
		}
		list[i] = obj{"name": n, "state": state, "message": nil}
	}
	var instID any
	if target != "" {
		instID = target
	}
	o := &operation{request: in, view: obj{"id": id, "action": action, "instance_id": instID, "state": "running",
		"revision": 1, "progress": 0, "steps": list, "error": nil, "result": nil, "started_at": now(), "finished_at": nil}}
	m.ops[id] = o
	// A created volume or instance exists from here, so that status shows it.
	if creates {
		m.instances[target] = &instance{State: "creating", Desired: "running", Spec: spec, Volume: spec["volume_name"].(string), Files: mocklog.NewFiles(), Outside: []obj{},
			Players: mocklog.Players{Whitelist: mocklog.Strings(in["initial_whitelist"]), Operators: mocklog.Strings(in["initial_operators"]), Online: []string{"Alex", "Steve"}}}
	}
	go m.run(o, action, target, in, code, stopped)
	speccheck.WriteJSON(w, 202, o.view)
}

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func (m *mock) run(o *operation, action, target string, in obj, code string, wasStopped bool) {
	list := o.view["steps"].([]any)
	set := func(f func()) bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		if o.view["state"] != "running" { // the mock agent was "restarted"
			return false
		}
		f()
		o.view["revision"] = o.view["revision"].(int) + 1
		return true
	}
	failStep := failAt[code]
	known := false
	var tags []string
	for _, s := range list {
		known = known || s.(obj)["name"] == failStep && s.(obj)["state"] == "pending"
	}
	for i, s := range list {
		st := s.(obj)
		if st["state"] == "skipped" {
			continue
		}
		if !set(func() {
			st["state"] = "running"
			if in := m.instances[target]; in != nil {
				switch st["name"] {
				case "stop":
					in.State = "stopping"
				case "start":
					in.State = "starting"
				}
			}
		}) {
			return
		}
		time.Sleep(m.step)
		if code == "" && st["name"] == "upload" {
			if tags = sendCopy(in["urls"].([]any)); tags == nil {
				code = "upload_failed"
			}
		}
		if code == "" && st["name"] == "fetch_backup" && !fetchCopy(in["download"].(obj)["url"].(string)) {
			code = "download_failed"
		}
		if code != "" {
			failStep = failAt[code]
			known = known || failStep == st["name"]
		}
		if code != "" && (st["name"] == failStep || !known) {
			set(func() {
				st["state"] = "failed"
				o.view["state"], o.view["finished_at"] = "failed", now()
				o.view["error"] = obj{"code": code, "message": "Simulated failure: " + code,
					"log_tail": []string{"[Server thread/INFO]: Starting minecraft server", "[Server thread/ERROR]: Simulated failure"}}
				inst := m.instances[target]
				if inst != nil && code == "config_rolled_back" {
					inst.Staged = nil
					inst.Files.Started(false)
				}
				switch {
				case inst == nil:
				case action == "deploy" || action == "import":
					// The volume is recorded only on success, so nothing is left behind.
					delete(m.instances, target)
				case wasStopped && code == "config_rolled_back":
					inst.State, inst.Desired = "running", "running"
				case wasStopped:
					inst.State = "stopped"
				case code == "stop_timeout" || code == "config_rolled_back" || st["name"] == "check_files" || st["name"] == "unpack_backup" || st["name"] == "unpack" || action == "backup" || action == "manage_players":
					inst.State = "running"
				case st["name"] == "health_check":
					inst.State = "unhealthy"
				default:
					inst.State = "crashed"
				}
			})
			return
		}
		if !set(func() {
			st["state"] = "succeeded"
			o.view["progress"] = (i + 1) * 100 / len(list)
		}) {
			return
		}
	}
	set(func() {
		inst := m.instances[target]
		result := obj{}
		switch action {
		case "deploy", "import":
			m.volumes[inst.Volume] = true
			m.logged[target] = true
			inst.Plugins, _ = in["plugins"].([]any)
			inst.State = "running"
			if b, ok := in["backup"].(obj); ok {
				inst.Plugins, _ = m.useBackup(b["id"].(string))["plugins"].([]any)
				inst.Revision = int(b["revision"].(float64))
			}
			if in["start"] == false {
				inst.State, inst.Desired = "stopped", "stopped"
			}
			result["image_digest"] = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
			if action == "import" {
				delete(m.uploads, in["upload_id"].(string))
			}
		case "start", "restart":
			inst.State, inst.Desired = "running", "running"
		case "stop", "kill":
			inst.State, inst.Desired = "stopped", "stopped"
		case "remove":
			delete(m.instances, target)
		case "manage_players":
			inst.Players.Apply(in["changes"].([]any))
		case "sync_plugins":
			inst.Staged = in
			if in["restart"] == true && !wasStopped {
				inst.State = "running"
			}
		case "configure_instance":
			inst.Spec = in["spec"].(obj)
			if !wasStopped || in["start"] == true {
				inst.Desired = "running"
				inst.State = "running"
			}
		case "configure_proxy":
			result["applied_revision"] = in["revision"]
			inst.Outside = []obj{}
			for _, x := range in["backends"].([]any) {
				if b := x.(obj); b["outside"] == true {
					inst.Outside = append(inst.Outside, obj{"alias": b["alias"], "online": true, "version": "Paper 1.21.4"})
				}
			}
			if !wasStopped {
				inst.State = "running"
			}
		case "backup":
			m.backups[in["backup_id"].(string)] = obj{"plugins": slices.Clone(inst.Plugins)}
			m.saved[in["backup_id"].(string)] = inst.Files.Saved()
			result["size_bytes"] = len(mocklog.ArchiveFile())
		case "upload_backup":
			sum := sha256.Sum256(mocklog.ArchiveFile())
			result["size_bytes"], result["parts"], result["sha256"] = len(mocklog.ArchiveFile()), tags, hex.EncodeToString(sum[:])
			result["info"] = m.backups[in["backup_id"].(string)]
		case "restore_backup":
			from := m.useBackup(in["backup_id"].(string))
			if d, ok := in["download"].(obj); ok {
				from = d["info"].(obj)
			}
			inst.Plugins, _ = from["plugins"].([]any)
			inst.Revision, inst.Staged = int(in["revision"].(float64)), nil
			for path := range inst.Files {
				inst.Files.Discard(path)
			}
			result["plugins_revision"] = inst.Revision
			if !wasStopped {
				inst.State = "running"
			}
		case "restore_files":
			m.useBackup(in["backup_id"].(string))
			if saved := m.saved[in["backup_id"].(string)]; saved != nil { // otherwise it came from another mock
				takes := map[string]string{}
				for _, f := range objects(in["files"]) {
					takes[f["path"].(string)] = f["to"].(string)
				}
				inst.Files.PutBack(saved, takes)
			}
			if !wasStopped {
				inst.State = "running"
			}
		case "replace_world":
			delete(m.uploads, in["upload_id"].(string))
			if !wasStopped {
				inst.State = "running"
			}
		case "delete_volume":
			delete(m.volumes, in["volume_name"].(string))
		}
		did := func(name string) bool {
			return slices.ContainsFunc(list, func(s any) bool { return s.(obj)["name"] == name && s.(obj)["state"] == "succeeded" })
		}
		if inst != nil && did("start") {
			for _, a := range objects(in["addons"]) {
				_ = inst.Addons.Add(a["file_name"].(string), bytes.NewReader(m.addonFiles[a["sha256"].(string)]), false)
			}
			if in["beta_apis"] == true {
				inst.Addons.TurnOnBeta(false)
			}
			inst.Addons.Started()
			installSoftware(inst, action == "deploy" || action == "import")
		}
		if did("write_files") {
			inst.Files.Started(true)
		}
		if inst != nil && inst.Staged != nil && did("write_plugins") {
			inst.Plugins, inst.Revision, inst.Staged = inst.Staged["plugins"].([]any), int(inst.Staged["revision"].(float64)), nil
			result["plugins_revision"] = inst.Revision
		}
		o.view["state"], o.view["progress"], o.view["finished_at"], o.view["result"] = "succeeded", 100, now(), result
	})
}

// installSoftware leaves the file from which the control plane reads the build.
// A new server gets an old one, so that its next start finds an update.
func installSoftware(inst *instance, old bool) {
	pick := func(before, after string) string {
		if old {
			return before
		}
		return after
	}
	if inst.Spec["software"] == "bedrock" {
		return // it has no builds
	}
	version, _ := inst.Spec["minecraft_version"].(string)
	name, text := ".papermc-manifest.json", ""
	switch inst.Spec["software"] {
	case "velocity":
		text = pick(`{"minecraftVersion":"4.4.0","project":"velocity","build":9}`, `{"minecraftVersion":"4.4.1","project":"velocity","build":1}`)
	case "fabric":
		name, text = ".fabric-manifest.json", `{"origin":{"game":"`+version+`","loader":"`+pick("0.19.5", "0.20.1")+`"}}`
	case "forge":
		name, text = ".forge-manifest.json", `{"minecraftVersion":"`+version+`","forgeVersion":"`+pick("54.1.0", "54.1.3")+`"}`
	case "neoforge":
		name, text = ".neoforge-manifest.json", `{"minecraftVersion":"`+version+`","forgeVersion":"`+pick("21.4.150", "21.4.156")+`"}`
	default:
		text = `{"minecraftVersion":"` + version + `","project":"paper","build":` + pick("270", "278") + `}`
	}
	inst.Files[name] = map[string]string{"current": text}
}

func (m *mock) getOp(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.Atoi(r.URL.Query().Get("after_revision"))
	wait, _ := strconv.Atoi(r.URL.Query().Get("wait_seconds"))
	end := time.Now().Add(time.Duration(wait) * time.Second)
	for {
		m.mu.Lock()
		o := m.ops[r.PathValue("id")]
		if o == nil {
			m.mu.Unlock()
			fail(w, 404, "not_found", "Unknown operation")
			return
		}
		if o.view["revision"].(int) > after || time.Now().After(end) {
			b, _ := json.Marshal(o.view)
			m.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.Write(b)
			return
		}
		m.mu.Unlock()
		select {
		case <-r.Context().Done():
			return
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (m *mock) ackOp(w http.ResponseWriter, r *http.Request) {
	o := m.ops[r.PathValue("id")]
	if o == nil {
		fail(w, 404, "not_found", "Unknown operation")
		return
	}
	if o.view["state"] == "running" {
		fail(w, 409, "operation_running", "The operation has not finished")
		return
	}
	delete(m.ops, r.PathValue("id"))
	w.WriteHeader(204)
}

func (m *mock) logSets(w http.ResponseWriter, r *http.Request) {
	items := []obj{}
	for id := range m.logged {
		items = append(items, merge(obj{"id": id}, mocklog.Summary()))
	}
	speccheck.WriteJSON(w, 200, obj{"items": items})
}

func merge(a, b obj) obj {
	maps.Copy(a, b)
	return a
}

func (m *mock) logs(w http.ResponseWriter, r *http.Request) {
	if !m.logged[r.PathValue("id")] {
		fail(w, 404, "not_found", "No such log set")
		return
	}
	speccheck.WriteJSON(w, 200, mocklog.Page(r.URL.Query()))
}

func (m *mock) downloadLogs(w http.ResponseWriter, r *http.Request) {
	if !m.logged[r.PathValue("id")] {
		fail(w, 404, "not_found", "No such log set")
		return
	}
	mocklog.Download(w, r.URL.Query())
}

func (m *mock) metrics(w http.ResponseWriter, r *http.Request) {
	after, _ := time.Parse(time.RFC3339, r.URL.Query().Get("after"))
	limit := 5000
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil {
		limit = n
	}
	items, end := []obj{}, time.Now()
	if oldest := end.Add(-24 * time.Hour); after.Before(oldest) {
		after = oldest
	}
	for t := after.Truncate(30 * time.Second).Add(30 * time.Second); t.Before(end); t = t.Add(30 * time.Second) {
		if len(items) >= limit {
			speccheck.WriteJSON(w, 200, obj{"items": items, "more": true})
			return
		}
		at := t.UTC().Format(time.RFC3339)
		cpu, memory := mocklog.Usage(t)
		items = append(items, obj{"time": at, "instance_id": nil, "cpu_cores": cpu * 2, "memory_mb": memory * 3, "disk_used_mb": 112000, "tps": nil})
		for id, i := range m.instances {
			if i.State == "running" {
				var tps any
				if i.Spec["kind"] == "server" && i.Spec["software"] != "bedrock" {
					tps = mocklog.TPS(t)
				}
				items = append(items, obj{"time": at, "instance_id": id, "cpu_cores": cpu, "memory_mb": memory, "disk_used_mb": 850, "tps": tps})
			}
		}
	}
	speccheck.WriteJSON(w, 200, obj{"items": items, "more": false})
}

func (m *mock) followLogs(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	known := m.logged[r.PathValue("id")]
	m.mu.Unlock()
	if !known {
		fail(w, 404, "not_found", "No such log set")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	for {
		l := mocklog.Line(time.Now())
		b, _ := json.Marshal(l)
		fmt.Fprintf(w, "id: %s\nevent: log\ndata: %s\n\n", l["time"], b)
		http.NewResponseController(w).Flush()
		select {
		case <-r.Context().Done():
			return
		case <-time.After(m.step):
		}
	}
}

func (m *mock) forInstance(f func(*instance, http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if i := m.instances[r.PathValue("id")]; i != nil {
			f(i, w, r)
			return
		}
		fail(w, 404, "not_found", "Unknown instance")
	}
}

func (i *instance) hasMap() bool {
	return slices.ContainsFunc(i.Plugins, func(p any) bool { return p.(obj)["file_name"] == worldmap.FileName })
}

func readMap(i *instance, w http.ResponseWriter, _ *http.Request) {
	out := obj{"conflict": nil, "maps": []obj{}, "players": []obj{}}
	if i.hasMap() {
		out["maps"] = mocklog.MapWorlds()
		if i.State == "running" {
			out["players"] = mocklog.MapPlayers()
		}
	} else if slices.ContainsFunc(i.Plugins, func(p any) bool { return p.(obj)["file_name"] == "BlueMap.jar" }) {
		out["conflict"] = "plugin"
	}
	speccheck.WriteJSON(w, 200, out)
}

func readMapTile(i *instance, w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	n := func(name string) int { v, _ := strconv.Atoi(q.Get(name)); return v }
	if b := mocklog.MapTile(q.Get("map"), n("level"), n("x"), n("z")); b != nil && i.hasMap() {
		w.Header().Set("Content-Type", "image/png")
		w.Write(b)
		return
	}
	w.WriteHeader(204)
}

// addons answers with all add-ons, after a change if there is one.
func (m *mock) addons(change func(a *mocklog.Addons, r *http.Request, running bool) bool) http.HandlerFunc {
	return m.forInstance(func(i *instance, w http.ResponseWriter, r *http.Request) {
		switch {
		case i.Spec["software"] != "bedrock":
			fail(w, 400, "invalid_request", "Only a Bedrock server has add-ons")
		case change == nil || change(&i.Addons, r, i.State == "running"):
			speccheck.WriteJSON(w, 200, i.Addons.View())
		case r.Method == "POST":
			fail(w, 409, "archive_invalid", "This file is not an add-on for Bedrock")
		default:
			fail(w, 404, "not_found", "This server does not have that add-on")
		}
	})
}

func readFile(i *instance, w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	if !mocklog.Readable(p) {
		fail(w, 403, "file_not_allowed", "This file cannot be read")
	} else if i.Files[p] != nil && !i.Files.Text(p) {
		fail(w, 403, "file_not_allowed", "This is not a text file")
	} else if f, ok := i.Files.Read(p, r.URL.Query().Get("version")); ok {
		speccheck.WriteJSON(w, 200, f)
	} else {
		fail(w, 404, "not_found", "No such file or version")
	}
}

func stageFile(i *instance, w http.ResponseWriter, r *http.Request) {
	p, in := r.URL.Query().Get("path"), body(r)
	save, version := i.Files.Stage, "waiting"
	if in["when"] == "now" {
		save, version = i.Files.Save, "current"
	}
	switch {
	case !mocklog.Allowed(p):
		fail(w, 403, "file_not_allowed", "This file cannot be edited")
	case i.Files[p] == nil:
		fail(w, 404, "not_found", "No such file")
	case !save(p, in["based_on"].(string), in["content"].(string)):
		fail(w, 409, "stale_file", "The file has changed")
	default:
		f, _ := i.Files.Read(p, version)
		speccheck.WriteJSON(w, 200, f)
	}
}

func discardFile(i *instance, w http.ResponseWriter, r *http.Request) {
	i.Files.Discard(r.URL.Query().Get("path"))
	w.WriteHeader(204)
}

func refuse(w http.ResponseWriter, p mocklog.Problem) bool {
	status := map[mocklog.Problem]int{"not_found": 404, "file_exists": 409, "file_not_allowed": 403, "archive_invalid": 409}[p]
	if status != 0 {
		fail(w, status, string(p), "Refused: "+string(p))
	}
	return status != 0
}

func listFolder(i *instance, w http.ResponseWriter, r *http.Request) {
	if out, p := i.Files.Folder(r.URL.Query().Get("path")); !refuse(w, p) {
		speccheck.WriteJSON(w, 200, out)
	}
}

func changeFiles(i *instance, w http.ResponseWriter, r *http.Request) {
	if !refuse(w, i.Files.Change(body(r)["changes"].([]any))) {
		w.WriteHeader(204)
	}
}

func unzipFile(i *instance, w http.ResponseWriter, r *http.Request) {
	in := body(r)
	if !refuse(w, i.Files.Unzip(in["path"].(string), in["to"].(string))) {
		w.WriteHeader(204)
	}
}

func downloadFile(i *instance, w http.ResponseWriter, r *http.Request) {
	refuse(w, i.Files.Get(w, r.URL.Query().Get("path")))
}

func uploadFile(i *instance, w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	b, err := io.ReadAll(r.Body)
	if err != nil || strconv.Itoa(len(b)) != q.Get("size_bytes") {
		fail(w, 400, "invalid_request", "The file does not have the announced length")
	} else if !refuse(w, i.Files.Put(q.Get("path"), string(b), q.Get("replace") == "true")) {
		w.WriteHeader(204)
	}
}

// have reports whether every file in the list was sent before.
func (m *mock) have(list any) bool {
	return !slices.ContainsFunc(list.([]any), func(p any) bool { return !m.files[p.(obj)["sha256"].(string)] })
}

func (m *mock) pluginFiles(w http.ResponseWriter, r *http.Request) {
	inst := m.instances[r.PathValue("id")]
	if inst == nil {
		fail(w, 404, "not_found", "Unknown instance")
		return
	}
	items := []obj{}
	for _, p := range inst.Plugins {
		items = append(items, obj{"file_name": p.(obj)["file_name"], "managed": true})
	}
	speccheck.WriteJSON(w, 200, obj{"items": items})
}

func (m *mock) storePluginFile(w http.ResponseWriter, r *http.Request) {
	h := sha256.New()
	if _, err := io.Copy(h, r.Body); err != nil || hex.EncodeToString(h.Sum(nil)) != r.PathValue("sha256") {
		fail(w, 400, "hash_mismatch", "The content does not match the hash")
		return
	}
	m.files[r.PathValue("sha256")] = true
	w.WriteHeader(204)
}

// backup returns what is known about a complete backup, or nil.
func (m *mock) backup(id string) obj {
	if r := m.received[id]; r != nil && r.here < r.size {
		return nil
	}
	return m.backups[id]
}

func (m *mock) useBackup(id string) obj {
	info := m.backup(id)
	if m.received[id] != nil {
		delete(m.received, id)
		delete(m.backups, id)
	}
	return info
}

func (m *mock) receiveBackup(w http.ResponseWriter, r *http.Request) {
	id, in := r.PathValue("id"), body(r)
	size := int64(in["size_bytes"].(float64))
	if m.failNext["receive_backup"] == "not_enough_disk" {
		delete(m.failNext, "receive_backup")
		fail(w, 507, "not_enough_disk", "Simulated failure: not_enough_disk")
		return
	}
	if m.backups[id] != nil && m.received[id] == nil {
		speccheck.WriteJSON(w, 200, obj{"received_bytes": size})
		return
	}
	if m.received[id] == nil {
		m.received[id], m.backups[id] = &received{size: size}, in["info"].(obj)
	}
	speccheck.WriteJSON(w, 200, obj{"received_bytes": m.received[id].here})
}

func (m *mock) writeBackup(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	to := m.received[r.PathValue("id")]
	switch {
	case to == nil:
		fail(w, 404, "not_found", "Nothing of this backup is expected here")
	case r.Header.Get("Upload-Offset") != strconv.FormatInt(to.here, 10):
		fail(w, 409, "offset_mismatch", "The backup is at "+strconv.FormatInt(to.here, 10))
	case m.failNext["receive_backup"] != "":
		delete(m.failNext, "receive_backup")
		to.here += int64(len(b) / 2)
		panic(http.ErrAbortHandler) // the connection breaks halfway
	case !bytes.Equal(b, mocklog.ArchiveFile()[to.here:]):
		fail(w, 400, "invalid_request", "These are not the bytes that are missing")
	default:
		to.here += int64(len(b))
		w.Header().Set("Upload-Offset", strconv.FormatInt(to.here, 10))
		w.WriteHeader(204)
	}
}

func (m *mock) createUpload(w http.ResponseWriter, r *http.Request) {
	id, in := r.PathValue("id"), body(r)
	if u := m.uploads[id]; u != nil {
		speccheck.WriteJSON(w, 201, u.view)
		return
	}
	u := &upload{content: in["content"].(string), name: fmt.Sprint(in["filename"], in["folder_item"]), view: obj{"id": id, "size_bytes": in["size_bytes"], "received_bytes": 0, "state": "uploading", "inspection": nil, "error": nil}}
	if item, ok := in["folder_item"].(string); ok {
		if !mocklog.InFolder(item) {
			fail(w, 404, "not_found", "Not in the import folder")
			return
		}
		m.uploads[id] = u
		m.inspect(u)
		speccheck.WriteJSON(w, 201, u.view)
		return
	}
	size, ok := in["size_bytes"].(float64)
	if !ok || in["filename"] == nil {
		fail(w, 400, "invalid_request", "Give filename and size_bytes, or folder_item")
		return
	}
	if u.size = int64(size); u.size > 400000<<20 {
		fail(w, 507, "not_enough_disk", "Not enough free disk")
		return
	}
	m.uploads[id] = u
	speccheck.WriteJSON(w, 201, u.view)
}

func (m *mock) inspect(u *upload) {
	u.view["state"] = "inspecting"
	code := m.failNext["inspect"]
	delete(m.failNext, "inspect")
	time.AfterFunc(m.step, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if code != "" {
			u.view["state"], u.view["error"] = "rejected", obj{"code": code, "message": "Simulated failure: " + code}
			return
		}
		u.view["state"], u.view["inspection"] = "ready", mocklog.Inspection(u.content, u.name, u.size)
	})
}

func (m *mock) getUpload(w http.ResponseWriter, r *http.Request) {
	if u := m.uploads[r.PathValue("id")]; u != nil {
		speccheck.WriteJSON(w, 200, u.view)
		return
	}
	fail(w, 404, "not_found", "Unknown upload")
}

func (m *mock) chunk(w http.ResponseWriter, r *http.Request) {
	u := m.uploads[r.PathValue("id")]
	if u == nil {
		fail(w, 404, "not_found", "Unknown upload")
		return
	}
	off, _ := strconv.ParseInt(r.Header.Get("Upload-Offset"), 10, 64)
	if off != u.received {
		fail(w, 409, "offset_mismatch", fmt.Sprintf("The upload is at %d", u.received))
		return
	}
	n, _ := io.Copy(io.Discard, io.LimitReader(r.Body, u.size-u.received+1))
	if u.received+n > u.size {
		fail(w, 413, "too_large", "More bytes than announced")
		return
	}
	u.received += n
	u.view["received_bytes"] = u.received
	if u.received == u.size {
		m.inspect(u)
	}
	w.Header().Set("Upload-Offset", strconv.FormatInt(u.received, 10))
	w.WriteHeader(204)
}

func (m *mock) deleteUpload(w http.ResponseWriter, r *http.Request) {
	delete(m.uploads, r.PathValue("id"))
	w.WriteHeader(204)
}

// controls lets a test cause failures. They are not part of the contract.
func (m *mock) controls() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /__mock/fail-next", func(w http.ResponseWriter, r *http.Request) {
		in := body(r)
		action, _ := in["action"].(string)
		code, _ := in["code"].(string)
		if action == "" || code == "" {
			http.Error(w, `send {"action": "...", "code": "..."}`, 400)
			return
		}
		m.mu.Lock()
		m.failNext[action] = code
		m.mu.Unlock()
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /__mock/offline", func(w http.ResponseWriter, r *http.Request) {
		secs, _ := body(r)["seconds"].(float64)
		m.mu.Lock()
		m.offline = time.Now().Add(time.Duration(secs * float64(time.Second)))
		m.mu.Unlock()
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /__mock/restart", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		for _, o := range m.ops {
			if o.view["state"] != "running" {
				continue
			}
			o.view["state"], o.view["finished_at"] = "failed", now()
			o.view["revision"] = o.view["revision"].(int) + 1
			o.view["error"] = obj{"code": "agent_restarted", "message": "The agent restarted during this operation", "log_tail": []string{}}
		}
		w.WriteHeader(204)
	})
	return mux
}

// sendCopy sends the only part that the small archive has. It returns nil if the
// storage does not take it.
func sendCopy(urls []any) []string {
	b := mocklog.ArchiveFile()
	if len(urls) != 1 {
		return nil
	}
	res, err := s3.Send(context.Background(), "PUT", urls[0].(string), bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil
	}
	res.Body.Close()
	return []string{res.Header.Get("ETag")}
}

func fetchCopy(url string) bool {
	in, err := s3.Fetch(context.Background(), url, 0)
	if err != nil {
		return false
	}
	defer in.Close()
	b, err := io.ReadAll(in)
	return err == nil && bytes.Equal(b, mocklog.ArchiveFile())
}

// objects are the entries of a list in a request, which may be missing.
func objects(list any) (out []obj) {
	all, _ := list.([]any)
	for _, x := range all {
		out = append(out, x.(obj))
	}
	return out
}
