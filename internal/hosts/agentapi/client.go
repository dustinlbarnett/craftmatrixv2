// Package agentapi calls contracts/agent.openapi.yaml on one host.
package agentapi

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"time"
)

// Error is a refusal by the agent, with a code of its Error schema.
type Error struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return "agent: " + e.Code + ": " + e.Message }

// HasCode reports whether err is a refusal with this code.
func HasCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

// ErrNotSent wraps a failure to connect. The agent never saw the request. Any
// other error that is not an *Error leaves open whether it did.
var ErrNotSent = errors.New("the agent is not reachable")

// Client talks to one agent over mutual TLS. It is safe for concurrent use.
type Client struct {
	base string
	http *http.Client
}

// Direct opens a normal connection.
var Direct = (&net.Dialer{Timeout: DialTimeout, KeepAlive: 15 * time.Second}).DialContext

const DialTimeout = 5 * time.Second

// New connects to addr (host:port) when the first request is sent.
func New(addr string, cfg *tls.Config) *Client { return NewThrough(Direct, addr, cfg) }

// NewThrough is New with another way to connect.
func NewThrough(dial func(ctx context.Context, network, addr string) (net.Conn, error), addr string, cfg *tls.Config) *Client {
	return &Client{base: "https://" + addr + "/v1", http: &http.Client{Transport: &http.Transport{
		TLSClientConfig: cfg, TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: 90 * time.Second, MaxIdleConnsPerHost: 8,
		ExpectContinueTimeout: 10 * time.Second,
		DialContext:           dial,
	}}}
}

// Close drops idle connections, so that the next request connects again.
func (c *Client) Close() { c.http.CloseIdleConnections() }

// Send returns the raw answer for streams and files. The caller sets the
// deadline with ctx and closes the body. A refusal becomes an *Error.
func (c *Client) Send(ctx context.Context, method, path string, body io.Reader, header http.Header) (*http.Response, error) {
	connected := false
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected = true }})
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	res, err := c.http.Do(req)
	if err != nil {
		if !connected {
			return nil, fmt.Errorf("%w: %w", ErrNotSent, err)
		}
		return nil, err
	}
	if res.StatusCode < 300 {
		return res, nil
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	e := &Error{Status: res.StatusCode}
	if json.Unmarshal(b, e) != nil || e.Code == "" {
		return nil, fmt.Errorf("the agent answered %s without an error code", res.Status)
	}
	return nil, e
}

// Call sends in as JSON and decodes the answer into out. Both may be nil.
func (c *Client) Call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	header := http.Header{}
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
		header.Set("Content-Type", "application/json")
	}
	res, err := c.Send(ctx, method, path, body, header)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if out == nil {
		_, err := io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
		return err
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(out); err != nil {
		return fmt.Errorf("reading the agent's answer: %w", err)
	}
	return nil
}
