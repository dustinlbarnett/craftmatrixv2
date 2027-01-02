package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"craftmatrix/contracts"
	"craftmatrix/internal/mocklog"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/speccheck"

	"github.com/getkin/kin-openapi/openapi3"
)

const (
	mockPassword = "mock-password"
	mockCode     = "000000"
)

type obj = map[string]any

type session struct {
	user obj
	csrf string
	mfa  bool // whether this session has passed multi-factor authentication
}

type mock struct {
	mu       sync.Mutex
	step     time.Duration
	held     atomic.Bool      // jobs stop before their next step
	t        map[string][]obj // table name to rows, oldest first
	sessions map[string]*session
	trusted  map[string]any      // value of a trusted device's cookie to the user id
	failNext map[string]string   // job type to error code
	subs     map[chan string]obj // to the user who listens
	auditSeq int
	keep     obj // retention settings
	limits   obj // alert settings
	// All by instance id.
	revisions map[string][]obj
	subnet    string // WireGuard range
	panel     string // where hosts behind a firewall connect to, empty for the default
	files     map[string]mocklog.Files
	players   map[string]*mocklog.Players
	addons    map[string]*mocklog.Addons
	archived  map[string]bool           // template ids
	worldFrom map[string]obj            // imports by the id of the job that replaces a world
	versionOf map[string]string         // of the world in an import from CurseForge
	temporary map[string]bool           // ids of users who must choose a new password
	plugins   map[string][]obj          // volume id to the plugins in use
	packFiles map[string]*packFile      // uploaded server packs
	modpacks  map[string]obj            // volume id to the modpack it was made from
	staged    map[string]obj            // volume id to a change that is not in use
	uploads   map[string]bool           // file name and SHA-256 of uploaded plugins
	newAddons map[string][]byte         // add-ons for new servers, by SHA-256
	backedUp  map[string][]obj          // backup id to its plugins
	saved     map[string]mocklog.Files  // and to its files
	backupOf  map[string]string         // job id to the backup it makes
	madeBy    map[string]any            // backup id to its schedule
	copyOf    map[string]obj            // job id to the copy it makes
	onDone    map[string]func()         // job id to its effect on success
	packs     map[string]map[string]obj // known data packs by file name
	offered   map[string]obj            // resource packs by address, not by instance

	oldBuild    map[string]bool   // instance ids with a newer build of their software
	image       map[string]string // instance id to an image that differs from the first one
	updatesAt   string
	updatesBusy bool
	signedIn    bool                    // the account that shows a proxy to consoles
	undoVersion map[string]func() []obj // batch id to the jobs that undo it
	shared      map[string]*shared      // instance id to what the lists for all servers mean for it
	sharing     map[string]*shared      // job id to the same
}

func newMock(step time.Duration) *mock {
	m := &mock{step: step}
	m.seed()
	return m
}

func newID() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
func now() string           { return ts(time.Now()) }

// problem stops a handler with an error response.
type problem struct {
	status    int
	code, msg string
}

func stop(status int, code, msg string) { panic(problem{status, code, msg}) }

func (m *mock) find(table, id string) obj {
	for _, o := range m.t[table] {
		if o["id"] == id {
			return o
		}
	}
	stop(404, "not_found", "No such item in "+table)
	return nil
}

func (m *mock) add(table string, o obj) obj {
	m.t[table] = append(m.t[table], o)
	return o
}

func (m *mock) drop(table string, match func(obj) bool) {
	kept := []obj{}
	for _, o := range m.t[table] {
		if !match(o) {
			kept = append(kept, o)
		}
	}
	m.t[table] = kept
}

func (m *mock) unique(table, field string, value any, exceptID any) {
	for _, o := range m.t[table] {
		if o["id"] != exceptID && o["state"] != "removed" && strings.EqualFold(fmt.Sprint(o[field]), fmt.Sprint(value)) {
			stop(409, "name_taken", "That name is already used")
		}
	}
}

func (m *mock) publish(event string, o obj) {
	b, _ := json.Marshal(o)
	need := rank["viewer"]
	if event == "import" {
		need = rank["admin"]
	}
	for ch, u := range m.subs {
		if event != "updates" && !m.sees(u, need, event, o) {
			continue
		}
		select {
		case ch <- fmt.Sprintf("event: %s\ndata: %s\n\n", event, b):
		default: // a slow reader misses events, as the contract allows
		}
	}
}

func (m *mock) audit(actorType string, user obj, action, targetType string, target obj, outcome string) obj {
	m.auditSeq++
	e := obj{"id": m.auditSeq, "occurred_at": now(), "actor_type": actorType, "actor_id": nil, "actor_name": actorType,
		"source_ip": nil, "action": action, "target_type": nil, "target_id": nil, "target_name": nil,
		"outcome": outcome, "result": nil, "job_id": nil, "details": obj{}}
	if user != nil {
		e["actor_id"], e["actor_name"], e["source_ip"] = user["id"], user["username"], "127.0.0.1"
	}
	if target != nil {
		e["target_type"], e["target_id"] = targetType, target["id"]
		for _, f := range []string{"name", "label", "username", "filename", "reference"} {
			if n, ok := target[f]; ok {
				e["target_name"] = n
			}
		}
	}
	m.add("audit", e)
	return e
}

// req is what a handler receives. Its result is sent as JSON.
type req struct {
	*http.Request
	w    http.ResponseWriter
	in   obj
	user obj
	op   string
}

func (r *req) id() string { return r.PathValue("id") }

func (m *mock) sessionOf(r *http.Request) *session {
	c, err := r.Cookie("cm_session")
	if err != nil {
		return nil
	}
	return m.sessions[c.Value]
}

var rank = map[string]int{"viewer": 1, "operator": 2, "admin": 3}

func (m *mock) authorize(r *http.Request, op *openapi3.Operation) (int, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	need := fmt.Sprint(op.Extensions["x-min-role"])
	if need == "public" {
		return 0, ""
	}
	s := m.sessionOf(r)
	if s == nil {
		return 401, "unauthenticated"
	}
	if r.Method != "GET" && r.Method != "HEAD" && r.Header.Get("X-CSRF-Token") != s.csrf {
		return 403, "csrf_failed"
	}
	if need == "session" {
		return 0, ""
	}
	if m.next(s) != "none" {
		return 403, "mfa_required"
	}
	if !m.allowed(r, op, s.user) {
		m.audit("user", s.user, op.OperationID, "", nil, "denied")
		return 403, "forbidden"
	}
	return 0, ""
}

// newServer serves a mock, and replaces it with a new one on reset. Jobs that
// still run then finish on the old one, where nobody sees them.
func newServer(step time.Duration) (http.Handler, error) {
	h, err := newMock(step).handler()
	if err != nil {
		return nil, err
	}
	var current atomic.Pointer[http.Handler]
	current.Store(&h)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { (*current.Load()).ServeHTTP(w, r) })
	mux.HandleFunc("POST /__mock/reset", func(w http.ResponseWriter, _ *http.Request) {
		h, err := newMock(step).handler()
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		current.Store(&h)
		w.WriteHeader(204)
	})
	return mux, nil
}

func (m *mock) handler() (http.Handler, error) {
	c, err := speccheck.New(contracts.API)
	if err != nil {
		return nil, err
	}
	c.Authorize = m.authorize
	mux := http.NewServeMux()
	pieces := &httpapi.Pieces{}
	handlers := m.handlers()
	streams := map[string]http.HandlerFunc{"streamEvents": m.events, "streamLogs": m.followLogs, "downloadLogs": m.downloadLogs, "downloadFile": m.downloadFile, "downloadBackup": m.downloadBackup, "downloadInstallFile": m.installFile, "getPluginPicture": m.pluginPicture, "getMapTile": m.mapTile, "downloadResourcePack": m.resourcePackFile}
	for path, item := range c.Doc.Paths.Map() {
		for method, op := range item.Operations() {
			h := handlers[op.OperationID]
			if h == nil {
				return nil, fmt.Errorf("the mock does not implement %s", op.OperationID)
			}
			delete(handlers, op.OperationID)
			success := 200
			for code, r := range op.Responses.Map() {
				if n, err := strconv.Atoi(code); err == nil && !strings.HasSuffix(r.Ref, "/PieceStored") {
					success = n
				}
			}
			serve := inPieces(pieces, m.serve(op.OperationID, success, m.limited(op, h)))
			if s := streams[op.OperationID]; s != nil {
				serve = s
			}
			mux.HandleFunc(method+" /api/v1"+path, serve)
		}
	}
	for id := range handlers {
		return nil, fmt.Errorf("%s is not in the contract", id)
	}
	root := http.NewServeMux()
	root.Handle("/api/v1/", c.Wrap(mux))
	root.Handle("/__mock/", m.controls())
	return root, nil
}

// inPieces also takes a file in pieces. They are collected first, because
// handlers of the mock lock everything.
func inPieces(p *httpapi.Pieces, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !httpapi.InPieces(r) {
			next(w, r)
			return
		}
		p.Serve(w, r, "", func(w http.ResponseWriter, r *http.Request) {
			b, err := io.ReadAll(r.Body)
			if err != nil {
				speccheck.WriteError(w, 400, "invalid_request", "The upload broke off")
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(b))
			next(w, r)
		})
	}
}

type handlerFunc func(*req) any

func (m *mock) serve(op string, success int, h handlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := &req{Request: r, w: w, op: op, in: obj{}}
		if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			json.NewDecoder(r.Body).Decode(&q.in)
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if s := m.sessionOf(r); s != nil {
			q.user = s.user
		}
		defer func() {
			if p := recover(); p != nil {
				e, ok := p.(problem)
				if !ok {
					panic(p)
				}
				speccheck.WriteError(w, e.status, e.code, e.msg)
			}
		}()
		out := h(q)
		if success == 204 || r.Method == "HEAD" {
			w.WriteHeader(success)
			return
		}
		speccheck.WriteJSON(w, success, out)
	}
}

func (m *mock) startSession(q *req, user obj) obj {
	b := make([]byte, 32)
	rand.Read(b)
	tok := base64.RawURLEncoding.EncodeToString(b)
	s := &session{user: user, csrf: newID()}
	if c, err := q.Cookie("cm_trusted_device"); err == nil && m.trusted[c.Value] == user["id"] {
		s.mfa = true
		m.audit("user", user, "login", "user", user, "succeeded")
	}
	m.sessions[tok] = s
	http.SetCookie(q.w, &http.Cookie{Name: "cm_session", Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
	return m.view(s)
}

// next is what the session must do before it can use the rest of the API.
func (m *mock) next(s *session) string {
	switch {
	case s.user["mfa_enabled"] == true && !s.mfa:
		return "enter_mfa"
	case m.temporary[s.user["id"].(string)]:
		return "change_password"
	case s.user["mfa_enabled"] != true:
		return "enroll_mfa"
	}
	return "none"
}

func (m *mock) view(s *session) obj {
	return obj{"user": s.user, "csrf_token": s.csrf, "next_step": m.next(s), "expires_at": ts(time.Now().Add(12 * time.Hour))}
}

func (m *mock) events(w http.ResponseWriter, r *http.Request) {
	ch := make(chan string, 256)
	m.mu.Lock()
	if s := m.sessionOf(r); s != nil {
		m.subs[ch] = s.user
	}
	m.mu.Unlock()
	defer func() { m.mu.Lock(); delete(m.subs, ch); m.mu.Unlock() }()
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprint(w, ": connected\n\n")
	for {
		http.NewResponseController(w).Flush()
		select {
		case <-r.Context().Done():
			return
		case e := <-ch:
			fmt.Fprint(w, e)
		}
	}
}

func (m *mock) downloadLogs(w http.ResponseWriter, r *http.Request) {
	mocklog.Download(w, r.URL.Query())
}

func (m *mock) followLogs(w http.ResponseWriter, r *http.Request) {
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

// controls let a person or test cause situations. They are not in the contract.
func (m *mock) controls() http.Handler {
	mux := http.NewServeMux()
	handle := func(pattern string, f func(in obj, r *http.Request)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			in := obj{}
			json.NewDecoder(r.Body).Decode(&in)
			m.mu.Lock()
			defer m.mu.Unlock()
			defer func() {
				if p := recover(); p != nil {
					http.Error(w, fmt.Sprint(p), 400)
				}
			}()
			f(in, r)
			w.WriteHeader(204)
		})
	}
	handle("POST /__mock/fail-next", func(in obj, _ *http.Request) {
		m.failNext[in["type"].(string)] = in["code"].(string)
	})
	handle("POST /__mock/hold-jobs", func(in obj, _ *http.Request) { m.held.Store(in["held"].(bool)) })
	handle("POST /__mock/hosts/{id}/status", func(in obj, r *http.Request) {
		h := m.find("hosts", r.PathValue("id"))
		h["status"] = in["status"].(string)
		m.publish("host", h)
		m.share()
		m.hostAlert(h)
	})
	handle("POST /__mock/servers/{id}/lag", func(in obj, r *http.Request) {
		m.lagAlert(m.find("instances", r.PathValue("id")), in["lagging"].(bool))
	})
	handle("POST /__mock/hosts/{id}/outdated", func(_ obj, r *http.Request) {
		h := m.find("hosts", r.PathValue("id"))
		h["agent_outdated"], h["agent_version"] = true, "0.1.0-mock"
		m.publish("host", h)
	})
	handle("POST /__mock/console-account", func(obj, *http.Request) { m.signedIn = true })
	handle("POST /__mock/schedules/{id}/run", func(_ obj, r *http.Request) { m.runSchedule(m.find("schedules", r.PathValue("id"))) })
	return mux
}
