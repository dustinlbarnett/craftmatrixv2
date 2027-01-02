// Package httpapi serves contracts/api.openapi.yaml.
//
// The contract decides the path, the lowest role, whether a role on a single
// server is enough, the accepted request and the
// success status of every operation, so a module only supplies a function for
// each operationId. A request reaches that function after the session, the CSRF
// token, the role and the request body were checked, in that order.
package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"craftmatrix/contracts"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
)

const (
	prefix         = "/api/v1"
	maxPublicBody  = 16 << 10
	maxBody        = 8 << 20 // a settings file may have 1 MB, before JSON escapes
	csrfHeader     = "X-CSRF-Token"
	rolePublic     = "public"
	roleAnySession = "session"
)

var rank = map[string]int{"viewer": 1, "operator": 2, "admin": 3}

// Allows reports whether a role includes the rights of another.
func Allows(role, needed string) bool { return rank[role] > 0 && rank[role] >= rank[needed] }

// User is the person behind a request.
type User struct {
	ID   string
	Name string
	// Role counts for every server, and for the platform itself.
	Role string
	// Servers holds the roles on single servers by instance id, in addition.
	Servers map[string]string
	// Ready is false until the sign-in is complete. Until then only the
	// operations for any session are allowed.
	Ready bool
}

// Auth is implemented by M1.
type Auth interface {
	// Authenticate returns nil without an error if there is no valid session.
	Authenticate(r *http.Request) (*User, error)
	// CheckCSRF compares the token with the session of the request.
	CheckCSRF(r *http.Request, token string) bool
	// Denied records that a signed-in user lacks the role for an operation.
	Denied(q *Request)
}

// Request is what a handler receives.
type Request struct {
	*http.Request
	W    http.ResponseWriter // for headers, and for the whole answer in a Stream
	Op   string              // operationId
	User *User               // nil for public operations
	IP   netip.Addr          // of the browser

	need       string // the role that the operation needs
	restricted bool   // a list for somebody without that role everywhere
	filtered   bool   // Servers was called
}

// Bind decodes the request body, which already matches the contract.
func (q *Request) Bind(v any) error {
	if err := json.NewDecoder(q.Body).Decode(v); err != nil {
		return Invalid("The request body is not valid")
	}
	return nil
}

// ID returns the {id} of the path in its usual lower case form.
func (q *Request) ID() string { return strings.ToLower(q.PathValue("id")) }

// Query returns a query parameter, or nil if it is missing.
func (q *Request) Query(name string) *string {
	if v := q.URL.Query(); v.Has(name) {
		s := v.Get(name)
		return &s
	}
	return nil
}

// Time returns a date-time query parameter, or nil if it is missing.
func (q *Request) Time(name string) (*time.Time, error) {
	s := q.Query(name)
	if s == nil {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, *s)
	if err != nil {
		return nil, Invalid(name + " is not a date and time")
	}
	return &t, nil
}

// Limit returns the page size.
func (q *Request) Limit() int {
	if n, err := strconv.Atoi(q.URL.Query().Get("limit")); err == nil {
		return n
	}
	return 50
}

// Handler answers with an object that is sent as JSON with the success status
// of the contract. It is ignored for operations that answer 204.
type Handler func(q *Request) (any, error)

// Stream writes its own answer to q.W. An error it returns is sent only if
// nothing was written before.
type Stream func(q *Request) error

type Config struct {
	Auth Auth
	// TrustedProxies may name the browser's address in X-Forwarded-For.
	TrustedProxies []netip.Prefix
}

type Server struct {
	cfg     Config
	doc     *openapi3.T
	streams map[string]Stream
	pieces  Pieces
	scopes  map[string]Scope
}

func New(cfg Config) (*Server, error) {
	doc, err := openapi3.NewLoader().LoadFromData(contracts.API)
	if err != nil {
		return nil, err
	}
	return &Server{cfg: cfg, doc: doc, streams: map[string]Stream{}, scopes: map[string]Scope{}}, nil
}

// Handle sets the functions for a module's operations.
func (s *Server) Handle(handlers map[string]Handler) {
	for op, h := range handlers {
		s.add(op, s.asJSON(op, h))
	}
}

// HandleStream sets the function for an operation that does not answer with
// JSON, such as a download or an event stream.
func (s *Server) HandleStream(op string, h Stream) { s.add(op, h) }

func (s *Server) add(op string, h Stream) {
	if s.streams[op] != nil {
		panic("two handlers for " + op)
	}
	s.streams[op] = h
}

func (s *Server) asJSON(op string, h Handler) Stream {
	status := http.StatusOK
	for _, item := range s.doc.Paths.Map() {
		for _, o := range item.Operations() {
			if o.OperationID != op {
				continue
			}
			for code, r := range o.Responses.Map() {
				if n, err := strconv.Atoi(code); err == nil && r.Ref != pieceStored {
					status = n
				}
			}
		}
	}
	return func(q *Request) error {
		out, err := h(q)
		if err != nil {
			return err
		}
		if q.unfiltered() {
			return errUnfiltered
		}
		if status == http.StatusNoContent {
			q.W.WriteHeader(status)
			return nil
		}
		// Encoded first, so that a failure can still become an error answer.
		var b bytes.Buffer
		if err := json.NewEncoder(&b).Encode(out); err != nil {
			return err
		}
		q.W.Header().Set("Content-Type", "application/json")
		q.W.WriteHeader(status)
		q.W.Write(b.Bytes())
		return nil
	}
}

// Build returns the finished handler. It fails if a module handles an
// operation that is not in the contract, or if the contract names no role.
// Operations without a handler answer 404, because their module is missing.
func (s *Server) Build() (http.Handler, error) {
	mux := http.NewServeMux()
	known := map[string]bool{}
	for path, item := range s.doc.Paths.Map() {
		for method, op := range item.Operations() {
			known[op.OperationID] = true
			need, _ := op.Extensions["x-min-role"].(string)
			if need != rolePublic && need != roleAnySession && rank[need] == 0 {
				return nil, fmt.Errorf("%s has no valid x-min-role", op.OperationID)
			}
			access, given := op.Extensions["x-server-access"].(string)
			if !given {
				access = accessNone
			} else if !slices.Contains(append([]string{accessNone, accessInstance, accessAny, accessList, accessOwn}, scoped...), access) {
				return nil, fmt.Errorf("%s has no valid x-server-access", op.OperationID)
			}
			route := &routers.Route{Spec: s.doc, Server: s.doc.Servers[0], Path: path, PathItem: item, Method: method, Operation: op}
			mux.Handle(method+" "+prefix+path, s.serve(route, need, access))
		}
	}
	for op := range s.streams {
		if !known[op] {
			return nil, fmt.Errorf("%s is not in the contract", op)
		}
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { writeError(w, NotFound("page")) })
	return mux, nil
}

func (s *Server) serve(route *routers.Route, need, access string) http.Handler {
	op := route.Operation.OperationID
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out := &tracker{ResponseWriter: w}
		q := &Request{Request: r, W: out, Op: op, IP: s.clientIP(r), need: need}
		defer s.rescue(out, q)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if err := s.check(q, route, access); err != nil {
			s.fail(out, q, err)
			return
		}
		h := s.streams[op]
		if h == nil {
			s.fail(out, q, Fail(404, "not_found", "This version does not have "+op+" yet"))
			return
		}
		if InPieces(r) && takesFile(route.Operation) {
			s.pieces.Serve(out, r, q.User.ID, func(w http.ResponseWriter, r *http.Request) {
				whole := &tracker{ResponseWriter: w}
				complete := *q
				complete.Request, complete.W = r, whole
				s.run(h, whole, &complete)
			})
			return
		}
		s.run(h, out, q)
	})
}

// takesFile reports whether the body of an operation is a file as it is.
func takesFile(op *openapi3.Operation) bool {
	return op.RequestBody != nil && op.RequestBody.Value.Content["application/octet-stream"] != nil
}

func (s *Server) run(h Stream, w *tracker, q *Request) {
	defer s.rescue(w, q)
	if err := h(q); err != nil {
		s.fail(w, q, err)
	}
}

// rescue answers after a panic. It must be deferred itself.
func (s *Server) rescue(w *tracker, q *Request) {
	if p := recover(); p != nil {
		if p == http.ErrAbortHandler {
			panic(p)
		}
		slog.Error("panic", "operation", q.Op, "panic", p, "stack", string(debug.Stack()))
		s.fail(w, q, Fail(500, "internal", "Something went wrong"))
	}
}

// check decides whether the request may reach its handler.
func (s *Server) check(q *Request, route *routers.Route, access string) error {
	r, need := q.Request, q.need
	limit := int64(maxPublicBody)
	if need != rolePublic {
		user, err := s.cfg.Auth.Authenticate(r)
		if err != nil {
			return err
		}
		if user == nil {
			return Fail(401, "unauthenticated", "Sign in first")
		}
		q.User = user
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !s.cfg.Auth.CheckCSRF(r, r.Header.Get(csrfHeader)) {
			return Fail(403, "csrf_failed", "The page is out of date. Reload it and try again")
		}
		if need != roleAnySession {
			if !user.Ready {
				return Fail(403, "mfa_required", "Finish signing in first")
			}
			if ok, err := s.allowed(q, access); err != nil {
				return err
			} else if !ok {
				s.cfg.Auth.Denied(q)
				return Forbidden()
			}
			limit = maxBody
		}
	}
	binary := false
	if b := route.Operation.RequestBody; b != nil {
		binary = b.Value.Content.Get("application/json") == nil
	}
	if !binary {
		r.Body = http.MaxBytesReader(q.W, r.Body, limit)
	}
	params := map[string]string{}
	for _, p := range slices.Concat(route.PathItem.Parameters, route.Operation.Parameters) {
		if p.Value.In == openapi3.ParameterInPath {
			params[p.Value.Name] = r.PathValue(p.Value.Name)
		}
		// The library does not check this format. Pieces checks the one in a header.
		if p.Value.In != openapi3.ParameterInHeader && p.Value.Schema != nil && p.Value.Schema.Value.Format == "uuid" {
			v := r.PathValue(p.Value.Name)
			if p.Value.In == openapi3.ParameterInQuery {
				v = r.URL.Query().Get(p.Value.Name)
				if v == "" {
					continue
				}
			}
			if !IsUUID(v) {
				return Invalid(p.Value.Name + " is not a valid id")
			}
		}
	}
	checked := r
	if binary {
		// The library reads the whole body into memory for its authentication
		// step, even with ExcludeRequestBody. An upload can have many gigabytes.
		checked = r.WithContext(r.Context())
		checked.Body = http.NoBody
	}
	err := openapi3filter.ValidateRequest(r.Context(), &openapi3filter.RequestValidationInput{
		Request: checked, PathParams: params, Route: route,
		Options: &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc, ExcludeRequestBody: binary},
	})
	var tooLarge *http.MaxBytesError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &tooLarge):
		return Fail(413, "too_large", "The request is too large")
	default:
		return Invalid(explain(err))
	}
}

// explain names the wrong field without repeating its value, which could be a
// password.
func explain(err error) string {
	var schema *openapi3.SchemaError
	if errors.As(err, &schema) {
		field := strings.Join(schema.JSONPointer(), ".")
		var param *openapi3filter.RequestError
		if errors.As(err, &param) && param.Parameter != nil {
			field = param.Parameter.Name
		}
		if field == "" {
			return "Not accepted: " + schema.Reason
		}
		return field + ": " + schema.Reason
	}
	return "The request does not match the API"
}

func (s *Server) fail(w *tracker, q *Request, err error) {
	var e *Error
	if !errors.As(err, &e) {
		if q.Context().Err() != nil {
			e = Fail(499, "internal", "The request was canceled") // nobody is left to read it
		} else {
			slog.Error("request failed", "operation", q.Op, "error", err)
			e = Fail(500, "internal", "Something went wrong. The API log has the details")
		}
	}
	if !w.wrote {
		writeError(w, e)
	}
}

// clientIP trusts X-Forwarded-For only as far as our own proxies wrote it.
func (s *Server) clientIP(r *http.Request) netip.Addr {
	ap, _ := netip.ParseAddrPort(r.RemoteAddr)
	ip := ap.Addr().Unmap()
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0 && s.trusted(ip); i-- {
		next, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		ip = next.Unmap().WithZone("")
	}
	return ip
}

func (s *Server) trusted(ip netip.Addr) bool {
	for _, p := range s.cfg.TrustedProxies {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// tracker remembers whether an answer was started.
type tracker struct {
	http.ResponseWriter
	wrote bool
}

func (t *tracker) WriteHeader(status int) {
	t.wrote = true
	t.ResponseWriter.WriteHeader(status)
}

func (t *tracker) Write(b []byte) (int, error) {
	t.wrote = true
	return t.ResponseWriter.Write(b)
}

func (t *tracker) ReadFrom(r io.Reader) (int64, error) {
	t.wrote = true
	return io.Copy(t.ResponseWriter, r)
}

// Unwrap lets http.ResponseController reach Flush and deadlines.
func (t *tracker) Unwrap() http.ResponseWriter { return t.ResponseWriter }

// IsUUID accepts the 36-character form in either case.
func IsUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range []byte(s) {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
		} else if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}
