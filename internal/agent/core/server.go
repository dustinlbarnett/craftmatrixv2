package core

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"craftmatrix/contracts"
	"craftmatrix/pkg/enroll"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"
)

// EngineInfo describes the container engine.
type EngineInfo struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Rootless bool   `json:"rootless"`

	DataDir      string `json:"-"` // where volumes are, for free disk space
	MemoryLimits bool   `json:"-"` // whether the engine enforces them
}

type Players struct {
	Online int `json:"online"`
	Max    int `json:"max"`
}

type OutsideServer struct {
	Alias   string  `json:"alias"`
	Online  bool    `json:"online"`
	Version *string `json:"version"`
}

type InstanceStatus struct {
	InstanceID      string          `json:"instance_id"`
	State           string          `json:"state"`
	DesiredState    string          `json:"desired_state"`
	Players         *Players        `json:"players"`
	VolumeSizeMB    *int64          `json:"volume_size_mb"`
	PluginsRevision int             `json:"plugins_revision"`
	OutsideServers  []OutsideServer `json:"outside_servers"`
}

// Backend performs the actions. Module M5 implements it.
type Backend interface {
	Engine(ctx context.Context) (EngineInfo, error)
	Instances(ctx context.Context) ([]InstanceStatus, error)
	// UsedPorts are host ports of all instances, also stopped ones.
	UsedPorts() []int
	// Plan checks an OperationRequest that already matches the contract.
	Plan(ctx context.Context, request []byte) (*Plan, error)
	Routes(mux *http.ServeMux)
}

// Options are the parts that a Server is built from.
type Options struct {
	Config     Config
	Backend    Backend
	Operations *Operations
	Network    *Network
	// Routes adds the paths of other modules, such as logs and uploads.
	Routes []func(*http.ServeMux)
}

// Server is the agent's API.
type Server struct {
	Options
	id     *enroll.Agent
	router routers.Router
	mux    *http.ServeMux
	base   context.Context // ends when the agent stops
	checks checkState
	engine struct {
		sync.Mutex
		last EngineInfo
	}
}

// HostID is the id that the control plane gave this host.
func (s *Server) HostID() string { return s.id.HostID() }

// NewServer loads the agent's identity. ctx ends all running operations.
func NewServer(ctx context.Context, o Options) (*Server, error) {
	doc, err := openapi3.NewLoader().LoadFromData(contracts.Agent)
	if err != nil {
		return nil, err
	}
	rt, err := gorillamux.NewRouter(doc)
	if err != nil {
		return nil, err
	}
	id, err := openIdentity(o.Config.StateDir)
	if err != nil {
		return nil, err
	}
	s := &Server{Options: o, id: id, router: rt, mux: http.NewServeMux(), base: ctx}
	s.engine.last = EngineInfo{Name: o.Config.EngineName, Version: "unknown", Rootless: o.Config.EngineName == "podman"}
	s.mux.HandleFunc("POST /v1/enrollment/begin", s.begin)
	s.mux.HandleFunc("POST /v1/enrollment/complete", s.install)
	s.mux.HandleFunc("POST /v1/certificate", s.renew)
	s.mux.HandleFunc("PUT /v1/certificate", s.install)
	s.mux.HandleFunc("GET /v1/status", s.status)
	s.mux.HandleFunc("PUT /v1/agent", s.update)
	s.mux.HandleFunc("GET /v1/operations", s.listOperations)
	s.mux.HandleFunc("PUT /v1/operations/{id}", s.startOperation)
	s.mux.HandleFunc("GET /v1/operations/{id}", s.getOperation)
	s.mux.HandleFunc("DELETE /v1/operations/{id}", s.acknowledge)
	s.mux.HandleFunc("PUT /v1/network", s.configureNetwork)
	o.Backend.Routes(s.mux)
	for _, f := range o.Routes {
		f(s.mux)
	}
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, &RequestError{501, "internal", "This agent version does not have this function yet"})
	})
	return s, nil
}

// Serve answers the control plane until ctx ends.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	srv := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
		ErrorLog: slog.NewLogLogger(slog.Default().Handler(), slog.LevelDebug)}
	go s.runChecks(ctx)
	go s.holdDuringUpdate(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if srv.Shutdown(c) != nil {
			srv.Close() // long polls and log streams
		}
	}()
	cfg := s.id.ServerTLS()
	cfg.NextProtos = []string{"h2", "http/1.1"}
	srv.TLSConfig = cfg
	if s.id.Enrolled() {
		slog.Info("agent is ready", "host", s.id.HostID(), "address", l.Addr().String(), "version", Version)
	} else {
		slog.Info("agent waits for the control plane to enroll it", "host", s.id.HostID(), "address", l.Addr().String(), "version", Version)
	}
	err := srv.Serve(tls.NewListener(l, cfg))
	if errors.Is(err, http.ErrServerClosed) {
		<-stopped
		return nil
	}
	return err
}

func WriteJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		slog.Error("answer cannot be encoded", "error", err)
		status, b = 500, []byte(`{"code":"internal","message":"The answer cannot be encoded"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(b)
}

// WriteError answers with a RequestError, or with `internal` for anything else.
func WriteError(w http.ResponseWriter, err error) {
	e := (*RequestError)(nil)
	if !errors.As(err, &e) {
		slog.Error("request failed", "error", err)
		e = &RequestError{500, "internal", err.Error()}
	}
	WriteJSON(w, e.Status, map[string]string{"code": e.Code, "message": e.Message})
}

var uuidRE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ValidID reports whether s is a lower case UUID, so it is safe in file and
// container names.
func ValidID(s string) bool { return uuidRE.MatchString(s) }

const maxJSON = 8 << 20

// ServeHTTP checks each request against the contract, which also refuses
// unknown fields, before a handler sees it.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	enrolling := strings.HasPrefix(r.URL.Path, "/v1/enrollment/")
	switch enrolled := s.id.Enrolled(); {
	case !enrolled && !enrolling:
		WriteError(w, Refusef(403, "not_enrolled", "This agent waits for enrollment"))
		return
	case enrolled && enrolling:
		WriteError(w, Refusef(409, "already_enrolled", "This agent is already enrolled"))
		return
	}
	route, params, err := s.router.FindRoute(r)
	if err != nil {
		WriteError(w, Refusef(404, "not_found", "The agent has no such function"))
		return
	}
	if id, ok := params["id"]; ok && !ValidID(id) {
		WriteError(w, Refusef(400, "invalid_request", "The id must be a lower case UUID"))
		return
	}
	stream := strings.HasSuffix(r.Header.Get("Content-Type"), "octet-stream")
	if !stream {
		r.Body = http.MaxBytesReader(w, r.Body, maxJSON)
	}
	err = openapi3filter.ValidateRequest(r.Context(), &openapi3filter.RequestValidationInput{Request: r, PathParams: params, Route: route,
		Options: &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc, ExcludeRequestBody: stream}})
	if tooBig := (*http.MaxBytesError)(nil); errors.As(err, &tooBig) {
		WriteError(w, Refusef(413, "too_large", "The request is larger than %d MB", maxJSON>>20))
		return
	} else if err != nil {
		WriteError(w, Refusef(400, "invalid_request", "%s", explain(err)))
		return
	}
	s.mux.ServeHTTP(w, r)
}

// explain names the wrong field without repeating the sent value, which can
// be a secret.
func explain(err error) string {
	if se := (*openapi3.SchemaError)(nil); errors.As(err, &se) {
		return fmt.Sprintf("%s: %s", strings.Join(se.JSONPointer(), "."), se.Reason)
	}
	return strings.SplitN(err.Error(), "\n", 2)[0]
}

func decode[T any](r *http.Request) (v T, err error) {
	if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
		return v, Refusef(400, "invalid_request", "%v", err)
	}
	return v, nil
}

func (s *Server) begin(w http.ResponseWriter, r *http.Request) {
	in, err := decode[struct {
		HostID string `json:"host_id"`
		Nonce  []byte `json:"nonce"`
	}](r)
	if err != nil {
		WriteError(w, err)
		return
	}
	if in.HostID != s.id.HostID() || len(in.Nonce) != 32 {
		WriteError(w, Refusef(400, "invalid_request", "Wrong host id or nonce"))
		return
	}
	csr, proof, err := s.id.Begin(in.Nonce)
	if err != nil {
		WriteError(w, Refusef(409, "already_enrolled", "%v", err))
		return
	}
	var key *string
	if s.Config.Network == NetworkWireGuard {
		key = &s.Config.PublicKey
	}
	WriteJSON(w, 200, map[string]any{"csr_pem": enroll.CSRPEM(csr), "proof": proof, "wireguard_public_key": key})
}

func (s *Server) renew(w http.ResponseWriter, r *http.Request) {
	csr, err := s.id.Request()
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, 200, map[string]any{"csr_pem": enroll.CSRPEM(csr)})
}

func (s *Server) install(w http.ResponseWriter, r *http.Request) {
	in, err := decode[struct {
		Cert string `json:"certificate_pem"`
		CA   string `json:"ca_pem"`
	}](r)
	if err != nil {
		WriteError(w, err)
		return
	}
	first := !s.id.Enrolled()
	if err := s.id.Install([]byte(in.Cert), []byte(in.CA)); err != nil {
		WriteError(w, Refusef(400, "bad_certificate", "%v", err))
		return
	}
	if first {
		slog.Info("the control plane enrolled this host", "host", s.id.HostID())
	} else {
		slog.Info("the certificate was renewed")
	}
	w.WriteHeader(204)
}

func (s *Server) engineInfo(ctx context.Context) (EngineInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	e, err := s.Backend.Engine(ctx)
	s.engine.Lock()
	defer s.engine.Unlock()
	if err == nil {
		s.engine.last = e
	}
	return s.engine.last, err // the last known values while the engine is down
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	engine, engineErr := s.engineInfo(r.Context())
	list, err := s.Backend.Instances(r.Context())
	if err != nil {
		WriteError(w, err)
		return
	}
	if list == nil {
		list = []InstanceStatus{}
	}
	h, err := readHost(engine.DataDir, s.Config.StateDir)
	if err != nil {
		WriteError(w, err)
		return
	}
	var expires *time.Time
	if t, ok := s.id.ExpiresAt(); ok {
		t = t.UTC()
		expires = &t
	}
	WriteJSON(w, 200, map[string]any{
		"host_id": s.id.HostID(), "agent_version": Version, "update": s.updateStatus(r.Context()), "checks": s.checks.results(engineErr),
		"network_revision": s.Network.Revision(), "passive_peers": true, "engine": engine,
		"cpu_count": h.cpus, "memory_total_mb": h.memTotal, "memory_free_mb": h.memFree,
		"disk_total_mb": h.diskTotal, "disk_free_mb": h.diskFree,
		"used_ports":             usedPorts(s.Backend.UsedPorts()),
		"certificate_expires_at": expires, "instances": list,
	})
}

func (s *Server) listOperations(w http.ResponseWriter, r *http.Request) {
	WriteJSON(w, 200, map[string]any{"items": s.Operations.List()})
}

func (s *Server) startOperation(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		WriteError(w, err)
		return
	}
	// The operation outlives the request, so it gets the agent's context.
	view, created, err := s.Operations.Start(s.base, r.PathValue("id"), raw, func() (*Plan, error) { return s.Backend.Plan(r.Context(), raw) })
	switch {
	case err != nil:
		WriteError(w, err)
	case created:
		WriteJSON(w, 202, view)
	default:
		WriteJSON(w, 200, view)
	}
}

func (s *Server) getOperation(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.Atoi(r.URL.Query().Get("after_revision")) // checked by the contract
	wait, _ := strconv.Atoi(r.URL.Query().Get("wait_seconds"))
	view, err := s.Operations.Get(r.Context(), r.PathValue("id"), after, time.Duration(wait)*time.Second)
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, 200, view)
}

func (s *Server) acknowledge(w http.ResponseWriter, r *http.Request) {
	if err := s.Operations.Acknowledge(r.PathValue("id")); err != nil {
		WriteError(w, err)
		return
	}
	w.WriteHeader(204)
}

func (s *Server) configureNetwork(w http.ResponseWriter, r *http.Request) {
	in, err := decode[NetworkConfig](r)
	if err == nil {
		err = s.Network.Apply(r.Context(), in)
	}
	if err != nil {
		WriteError(w, err)
		return
	}
	w.WriteHeader(204)
}

// StatePath is a folder inside the agent's state folder, created if needed.
func (c Config) StatePath(name string) (string, error) {
	p := filepath.Join(c.StateDir, name)
	return p, os.MkdirAll(p, 0o700)
}
