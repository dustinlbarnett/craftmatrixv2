// Package speccheck makes a mock server follow its OpenAPI contract. It
// rejects bad requests, and turns a response that breaks the contract into a
// 500 so that a wrong mock cannot go unnoticed.
package speccheck

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"
)

type Checker struct {
	Doc    *openapi3.T
	router routers.Router
	// Authorize runs after the request is known to match an operation.
	// It returns an HTTP status and error code, or 0 to allow the request.
	Authorize func(r *http.Request, op *openapi3.Operation) (int, string)
}

func New(spec []byte) (*Checker, error) {
	doc, err := openapi3.NewLoader().LoadFromData(spec)
	if err != nil {
		return nil, err
	}
	if err := doc.Validate(context.Background()); err != nil {
		return nil, err
	}
	rt, err := gorillamux.NewRouter(doc)
	return &Checker{Doc: doc, router: rt}, err
}

func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func WriteError(w http.ResponseWriter, status int, code, msg string) {
	WriteJSON(w, status, map[string]any{"code": code, "message": msg})
}

type recorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (r *recorder) Header() http.Header { return r.header }
func (r *recorder) WriteHeader(s int) {
	if r.status == 0 {
		r.status = s
	}
}
func (r *recorder) Write(b []byte) (int, error) { r.WriteHeader(200); return r.body.Write(b) }

func (c *Checker) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route, params, err := c.router.FindRoute(r)
		if err != nil {
			WriteError(w, 404, "not_found", "The contract has no such operation")
			return
		}
		if c.Authorize != nil {
			if status, code := c.Authorize(r, route.Operation); status != 0 {
				WriteError(w, status, code, "Not allowed: "+code)
				return
			}
		}
		binary := strings.HasSuffix(r.Header.Get("Content-Type"), "octet-stream")
		in := &openapi3filter.RequestValidationInput{Request: r, PathParams: params, Route: route,
			Options: &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
				ExcludeRequestBody: binary, IncludeResponseStatus: true}}
		if err := openapi3filter.ValidateRequest(r.Context(), in); err != nil {
			WriteError(w, 400, "invalid_request", strings.SplitN(err.Error(), "\n", 2)[0])
			return
		}
		if strings.HasSuffix(r.URL.Path, "/stream") || strings.HasSuffix(r.URL.Path, "/events") {
			next.ServeHTTP(w, r)
			return
		}
		rec := &recorder{header: http.Header{}}
		next.ServeHTTP(rec, r)
		if rec.status == 0 {
			rec.status = 200
		}
		if t := rec.header.Get("Content-Type"); r.Method != http.MethodHead && t != "application/gzip" && t != "application/zip" && t != "application/octet-stream" {
			out := &openapi3filter.ResponseValidationInput{RequestValidationInput: in, Status: rec.status,
				Header: rec.header, Options: in.Options, Body: io.NopCloser(bytes.NewReader(rec.body.Bytes()))}
			if err := openapi3filter.ValidateResponse(r.Context(), out); err != nil {
				log.Printf("MOCK BREAKS CONTRACT %s %s: %v", r.Method, r.URL.Path, err)
				WriteError(w, 500, "internal", "The mock's response breaks the contract: "+err.Error())
				return
			}
		}
		for k, v := range rec.header {
			w.Header()[k] = v
		}
		w.WriteHeader(rec.status)
		w.Write(rec.body.Bytes())
	})
}
