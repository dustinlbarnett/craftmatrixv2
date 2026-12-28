package observe

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// engine is a read-only client for the API that Docker and Podman share.
type engine struct {
	hc *http.Client

	mu      sync.Mutex
	version string // "/v1.41", once known
	podman  bool
}

func newEngine(socket string) *engine {
	var d net.Dialer
	return &engine{hc: &http.Client{Transport: &http.Transport{
		DialContext:     func(ctx context.Context, _, _ string) (net.Conn, error) { return d.DialContext(ctx, "unix", socket) },
		IdleConnTimeout: 30 * time.Second,
	}}}
}

var errNotFound = errors.New("the container engine does not know it")

func (e *engine) send(ctx context.Context, method, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://engine"+path, nil)
	if err != nil {
		return nil, err
	}
	res, err := e.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("container engine: %w", err)
	}
	if res.StatusCode < 400 {
		return res, nil
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
	// Docker answers 409 while it removes a container, and Podman sometimes 500.
	if res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusConflict || strings.Contains(string(b), "no such container") {
		return nil, errNotFound
	}
	return nil, fmt.Errorf("container engine: %s: %s", res.Status, strings.TrimSpace(string(b)))
}

// prefix asks for the API version. Podman 4.9 has 1.41, and some builds of
// Docker 29 accept only 1.44 and later.
func (e *engine) prefix(ctx context.Context) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.version != "" {
		return e.version, nil
	}
	res, err := e.send(ctx, "GET", "/version")
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var v struct {
		MinAPIVersion string
		Components    []struct{ Name string }
	}
	if err := json.NewDecoder(res.Body).Decode(&v); err != nil {
		return "", err
	}
	minor := 41
	if n, err := strconv.Atoi(strings.TrimPrefix(v.MinAPIVersion, "1.")); err == nil {
		minor = max(minor, n)
	}
	for _, c := range v.Components {
		e.podman = e.podman || strings.Contains(strings.ToLower(c.Name), "podman")
	}
	e.version = fmt.Sprintf("/v1.%d", minor)
	return e.version, nil
}

func (e *engine) do(ctx context.Context, method, path string) (*http.Response, error) {
	p, err := e.prefix(ctx)
	if err != nil {
		return nil, err
	}
	return e.send(ctx, method, p+path)
}

func (e *engine) get(ctx context.Context, path string, out any) error {
	res, err := e.do(ctx, "GET", path)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return json.NewDecoder(res.Body).Decode(out)
}

// container is one line of the engine's list.
type container struct {
	ID     string `json:"Id"`
	State  string
	Labels map[string]string
}

// up reports whether the container can still write to its log.
func (c container) up() bool {
	return c.State == "running" || c.State == "paused" || c.State == "stopping"
}

func (c container) instance() string { return c.Labels[instanceLabel] }

// list returns the containers of all instances. For a moment, two can belong
// to the same one.
func (e *engine) list(ctx context.Context) (out []container, err error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	err = e.get(ctx, "/containers/json?all=1&filters="+url.QueryEscape(`{"label":["`+instanceLabel+`"]}`), &out)
	return out, err
}

var errNoEvents = errors.New("only Docker's events are used")

// events calls changed once it listens, and after each change of an
// instance's container. It returns when the engine goes away.
func (e *engine) events(ctx context.Context, changed func()) error {
	if _, err := e.prefix(ctx); err != nil {
		return err
	}
	e.mu.Lock()
	podman := e.podman
	e.mu.Unlock()
	if podman {
		return errNoEvents
	}
	res, err := e.do(ctx, "GET", "/events?filters="+url.QueryEscape(`{"type":["container"],"label":["`+instanceLabel+`"],`+
		`"event":["create","start","die","pause","unpause","rename","destroy"]}`))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	changed()
	for in := json.NewDecoder(res.Body); ; changed() {
		var x json.RawMessage
		if err := in.Decode(&x); err != nil {
			return err
		}
	}
}

type details struct {
	ID      string `json:"Id"`
	Created time.Time
	LogPath string
	State   struct{ StartedAt, FinishedAt string }
}

func (e *engine) inspect(ctx context.Context, name string) (d details, err error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	err = e.get(ctx, "/containers/"+name+"/json", &d)
	return d, err
}

// logs opens the output of a container from a time on, with that time included.
func (e *engine) logs(ctx context.Context, id string, since int64, follow bool) (io.ReadCloser, error) {
	path := "/containers/" + id + "/logs?stdout=1&stderr=1&timestamps=1"
	if follow {
		path += "&follow=1"
	}
	if since > 0 {
		path += fmt.Sprintf("&since=%d.%09d", since/1e9, since%1e9)
	}
	res, err := e.do(ctx, "GET", path)
	if err != nil {
		return nil, err
	}
	return res.Body, nil
}

// modified returns when a file or folder in a container last changed.
func (e *engine) modified(ctx context.Context, id, path string) (string, error) {
	res, err := e.do(ctx, "HEAD", "/containers/"+id+"/archive?path="+url.QueryEscape(path))
	if err != nil {
		return "", err
	}
	res.Body.Close()
	b, err := base64.StdEncoding.DecodeString(res.Header.Get("X-Docker-Container-Path-Stat"))
	var st struct{ Mtime string }
	if err == nil {
		err = json.Unmarshal(b, &st)
	}
	return st.Mtime, err
}

// archive returns a folder of a container as a tar stream.
func (e *engine) archive(ctx context.Context, id, path string) (io.ReadCloser, error) {
	res, err := e.do(ctx, "GET", "/containers/"+id+"/archive?path="+url.QueryEscape(path))
	if err != nil {
		return nil, err
	}
	return res.Body, nil
}

// usage returns the CPU time that a container has used, in nanoseconds, and
// its memory in bytes.
func (e *engine) usage(ctx context.Context, id string) (cpu, memory int64, err error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var st struct {
		CPU struct {
			Usage struct {
				Total int64 `json:"total_usage"`
			} `json:"cpu_usage"`
		} `json:"cpu_stats"`
		Memory struct {
			Usage int64
			Stats map[string]int64
		} `json:"memory_stats"`
	}
	if err := e.get(ctx, "/containers/"+id+"/stats?stream=false&one-shot=true", &st); err != nil {
		return 0, 0, err
	}
	// Files that the kernel can drop at any time are not counted, as in
	// `docker stats`. Podman has already left them out.
	cache, ok := st.Memory.Stats["total_inactive_file"] // cgroups v1
	if !ok {
		cache = st.Memory.Stats["inactive_file"]
	}
	if cache < st.Memory.Usage {
		st.Memory.Usage -= cache
	}
	return st.CPU.Usage.Total, st.Memory.Usage, nil
}
