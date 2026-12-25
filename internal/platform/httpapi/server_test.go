package httpapi_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"craftmatrix/internal/platform/apitest"
	"craftmatrix/internal/platform/httpapi"
)

func serve(t *testing.T, role string, handlers map[string]httpapi.Handler, streams map[string]httpapi.Stream) http.Handler {
	t.Helper()
	s, err := httpapi.New(httpapi.Config{Auth: apitest.Auth{User: httpapi.User{Role: role}}, TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}})
	if err != nil {
		t.Fatal(err)
	}
	s.Handle(handlers)
	for op, h := range streams {
		s.HandleStream(op, h)
	}
	h, err := s.Build()
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func send(h http.Handler, method, path, contentType, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", contentType)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestFailures(t *testing.T) {
	h := serve(t, "admin", map[string]httpapi.Handler{
		"listHosts": func(*httpapi.Request) (any, error) { return nil, errors.New("password=hunter2") },
		"listJobs":  func(*httpapi.Request) (any, error) { panic("hunter2") },
		"login":     func(*httpapi.Request) (any, error) { return nil, nil },
	}, nil)
	const id = "/hosts/00000000-0000-4000-8000-000000000001"
	for _, c := range []struct {
		name, method, path, contentType, body string
		status                                int
		want                                  string
	}{
		{"unknown error", "GET", "/hosts", "", "", 500, "internal"},
		{"panic", "GET", "/jobs", "", "", 500, "internal"},
		{"unknown path", "GET", "/nothing", "", "", 404, "not_found"},
		{"wrong method", "PUT", "/hosts", "", "", 404, "not_found"},
		{"module missing", "GET", "/images", "", "", 404, "listImages"},
		{"bad id", "GET", "/hosts/1", "", "", 400, "id is not"},
		{"bad query", "GET", "/jobs?limit=0", "", "", 400, "limit"},
		{"unknown field", "PATCH", id, "application/json", `{"hunter2":1}`, 400, "invalid_request"},
		{"form instead of JSON", "POST", "/auth/login", "text/plain", `{"username":"a","password":"b"}`, 400, "invalid_request"},
		{"large public body", "POST", "/auth/login", "application/json", `{"username":"a","password":"` + strings.Repeat("x", 20<<10) + `"}`, 413, "too_large"},
	} {
		w := send(h, c.method, c.path, c.contentType, c.body)
		if w.Code != c.status || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%s: got %d %s", c.name, w.Code, w.Body)
		}
		if c.name != "unknown field" && strings.Contains(w.Body.String(), "hunter2") {
			t.Errorf("%s: the answer shows an internal detail: %s", c.name, w.Body)
		}
	}
	// A wrong value may be a password, so it is not repeated.
	w := send(serve(t, "admin", nil, nil), "POST", "/users", "application/json", `{"username":"bob","role":"viewer","temporary_password":"hunter2"}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "temporary_password") || strings.Contains(w.Body.String(), "hunter2") {
		t.Errorf("got %d %s", w.Code, w.Body)
	}
}

type countingReader struct {
	io.Reader
	n int
}

func (r *countingReader) Read(b []byte) (int, error) {
	n, err := r.Reader.Read(b)
	r.n += n
	return n, err
}

// Uploads reach their handler as a stream, without a limit.
func TestBinaryBodyIsNotRead(t *testing.T) {
	const size = 9 << 20
	body := &countingReader{Reader: strings.NewReader(strings.Repeat("x", size))}
	var got int
	h := serve(t, "admin", nil, map[string]httpapi.Stream{"uploadChunk": func(q *httpapi.Request) error {
		if body.n != 0 {
			t.Errorf("%d bytes were read before the handler", body.n)
		}
		b := make([]byte, 1<<20)
		for {
			n, err := q.Body.Read(b)
			got += n
			if err != nil {
				break
			}
		}
		q.W.Header().Set("Upload-Offset", "1")
		q.W.WriteHeader(204)
		return nil
	}})
	r := httptest.NewRequest("PATCH", "/api/v1/uploads/00000000-0000-4000-8000-000000000001", body)
	r.Header.Set("Content-Type", "application/offset+octet-stream")
	r.Header.Set("Upload-Offset", "0")
	r.Header.Set("Tus-Resumable", "1.0.0")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 204 || got != size {
		t.Errorf("got %d after %d bytes: %s", w.Code, got, w.Body)
	}
}

func TestClientIP(t *testing.T) {
	var got netip.Addr
	h := serve(t, "admin", map[string]httpapi.Handler{"listHosts": func(q *httpapi.Request) (any, error) {
		got = q.IP
		return httpapi.List[int]{Items: []int{}}, nil
	}}, nil)
	for _, c := range []struct{ remote, forwarded, want string }{
		{"203.0.113.5:1", "", "203.0.113.5"},
		{"203.0.113.5:1", "1.2.3.4", "203.0.113.5"}, // not our proxy
		{"10.0.0.2:1", "203.0.113.5", "203.0.113.5"},
		{"10.0.0.2:1", "1.2.3.4, 203.0.113.5", "203.0.113.5"}, // the browser made up the first
		{"10.0.0.2:1", "203.0.113.5, 10.0.0.3", "203.0.113.5"},
		{"10.0.0.2:1", "nonsense", "10.0.0.2"},
		{"[::ffff:203.0.113.5]:1", "", "203.0.113.5"},
	} {
		r := httptest.NewRequest("GET", "/api/v1/hosts", nil)
		r.RemoteAddr = c.remote
		if c.forwarded != "" {
			r.Header.Set("X-Forwarded-For", c.forwarded)
		}
		h.ServeHTTP(httptest.NewRecorder(), r)
		if got.String() != c.want {
			t.Errorf("%s via %q: got %s", c.remote, c.forwarded, got)
		}
	}
}

func TestBuildRefusesUnknownOperation(t *testing.T) {
	s, err := httpapi.New(httpapi.Config{})
	if err != nil {
		t.Fatal(err)
	}
	s.Handle(map[string]httpapi.Handler{"makeCoffee": nil})
	if _, err := s.Build(); err == nil {
		t.Error("an operation outside the contract was accepted")
	}
}
