// Package apitest calls the API in tests, like a browser would. Every answer
// is checked against the contract.
package apitest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"

	"craftmatrix/contracts"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"
)

type API struct {
	URL    string
	router routers.Router
}

// Serve starts a server that stops with the test.
func Serve(t testing.TB, h http.Handler) *API {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	doc, err := openapi3.NewLoader().LoadFromData(contracts.API)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := gorillamux.NewRouter(doc)
	if err != nil {
		t.Fatal(err)
	}
	return &API{URL: srv.URL + "/api/v1", router: rt}
}

// Client is one browser.
type Client struct {
	API  *API
	HTTP *http.Client
	CSRF string // taken from every answer that has one
}

func (a *API) Client() *Client {
	jar, _ := cookiejar.New(nil)
	return &Client{API: a, HTTP: &http.Client{Jar: jar}}
}

// Result is an answer.
type Result struct {
	Status int
	Header http.Header
	Body   map[string]any
}

// Code is the error code, or "" for a success.
func (r Result) Code() string {
	if r.Status < 300 {
		return ""
	}
	s, _ := r.Body["code"].(string)
	return s
}

// Do sends a request. body may be nil. It fails the test if the answer does
// not follow the contract.
func (c *Client) Do(t testing.TB, method, path string, body any) Result {
	t.Helper()
	var in io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		in = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.API.URL+path, in)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-CSRF-Token", c.CSRF)
	res, err := c.HTTP.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	c.check(t, method, path, res, raw)
	out := Result{Status: res.StatusCode, Header: res.Header}
	if len(raw) > 0 && strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		if err := json.Unmarshal(raw, &out.Body); err != nil {
			t.Fatal(err)
		}
	}
	if token, ok := out.Body["csrf_token"].(string); ok {
		c.CSRF = token
	}
	return out
}

// Must is Do for a request that has to succeed.
func (c *Client) Must(t testing.TB, method, path string, body any) map[string]any {
	t.Helper()
	r := c.Do(t, method, path, body)
	if r.Status >= 300 {
		t.Fatalf("%s %s: %d %v", method, path, r.Status, r.Body)
	}
	return r.Body
}

// Fails is Do for a request that has to fail with a code.
func (c *Client) Fails(t testing.TB, code, method, path string, body any) Result {
	t.Helper()
	r := c.Do(t, method, path, body)
	if r.Code() != code {
		t.Fatalf("%s %s: got %d %v, want %s", method, path, r.Status, r.Body, code)
	}
	return r
}

func (c *Client) check(t testing.TB, method, path string, res *http.Response, raw []byte) {
	t.Helper()
	req := httptest.NewRequest(method, "/api/v1"+path, nil)
	route, params, err := c.API.router.FindRoute(req)
	if err != nil {
		return // not in the contract, so the answer is a plain 404
	}
	if ct := res.Header.Get("Content-Type"); strings.HasPrefix(ct, "application/octet-stream") || strings.HasPrefix(ct, "image/") {
		return
	}
	opts := &openapi3filter.Options{IncludeResponseStatus: true}
	err = openapi3filter.ValidateResponse(context.Background(), &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{Request: req, PathParams: params, Route: route, Options: opts},
		Status:                 res.StatusCode, Header: res.Header, Options: opts, Body: io.NopCloser(bytes.NewReader(raw))})
	if err != nil {
		t.Errorf("the answer of %s %s breaks the contract: %v", method, path, err)
	}
}
