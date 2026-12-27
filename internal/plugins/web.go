package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"craftmatrix/internal/platform/httpapi"

	"golang.org/x/time/rate"
)

const (
	apiTimeout = 15 * time.Second
	maxAnswer  = 16 << 20
	maxFile    = 100 << 20
	cacheFor   = 5 * time.Minute
	cacheSize  = 8 << 20 // bytes of answers for each source
	// maxPause is how long a request waits for a source that asked us to slow
	// down. Beyond that, the user gets an answer instead.
	maxPause = 3 * time.Second
)

// web calls one source. It stays below the source's rate limit and stops for
// as long as the source asks.
type web struct {
	pictureHost string
	name        string // shown to people
	agent       string // User-Agent
	limit       *rate.Limiter
	// files are the hosts that downloads may come from, also after a
	// redirect. The entries cover their subdomains.
	files []string
	plain bool // allows http, for tests
	cache bool // CurseForge's terms forbid saving answers
	http  *http.Client

	mu     sync.Mutex
	paused time.Time // no requests before this time
	saved  map[string]saved
}

type saved struct {
	body  []byte
	until time.Time
}

const keyHeader = "X-Api-Key"

func newWeb(name, agent string, perSecond float64, burst int, cache bool, files ...string) *web {
	w := &web{name: name, agent: agent, limit: rate.NewLimiter(rate.Limit(perSecond), burst), files: files, cache: cache, saved: map[string]saved{}}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 30 * time.Second
	w.http = &http.Client{Transport: t, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 {
			return errors.New("too many redirects")
		}
		// Go passes our own headers on to every host, so a redirect must not
		// lead the key away from the source.
		if !w.trusted(r.URL) {
			return fmt.Errorf("redirected to %s, which is not a host of %s", r.URL.Host, w.name)
		}
		return nil
	}}
	return w
}

// pictures sets the host that the site's pictures come from. The browser loads
// them from there, so deploy/Caddyfile has to allow the same host.
func (w *web) pictures(host string) *web {
	w.pictureHost = host
	return w
}

// picture returns the address of a picture that the console may load, or "".
func (w *web) picture(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Host != w.pictureHost {
		return ""
	}
	return address
}

// trusted reports whether a file may come from this address.
func (w *web) trusted(u *url.URL) bool {
	if u.Scheme != "https" && !(w.plain && u.Scheme == "http") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, f := range w.files {
		if host == f || strings.HasSuffix(host, "."+f) {
			return true
		}
	}
	return false
}

func (w *web) trustedText(s string) bool {
	u, err := url.Parse(s)
	return err == nil && w.trusted(u)
}

func (w *web) unavailable(why string) error {
	return httpapi.Conflict("source_unavailable", w.name+" "+why)
}

func (w *web) busy(wait time.Duration) error {
	e := httpapi.Fail(http.StatusTooManyRequests, "rate_limited", w.name+" limits how often it can be asked. Try again in a moment")
	e.RetryAfter = max(wait, time.Second)
	return e
}

func (w *web) rejected() error {
	return httpapi.Conflict("source_key_rejected", w.name+" does not accept the saved API key")
}

func (w *web) notFound() error { return httpapi.NotFound("project or version on " + w.name) }

// wait returns once the next request is allowed.
func (w *web) wait(ctx context.Context) error {
	w.mu.Lock()
	pause := time.Until(w.paused)
	w.mu.Unlock()
	if pause > maxPause {
		return w.busy(pause)
	}
	if pause > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
	}
	// This fails at once if the turn would come after the deadline.
	if err := w.limit.Wait(ctx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return w.busy(time.Second)
	}
	return nil
}

func (w *web) pause(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if until := time.Now().Add(min(max(d, time.Second), time.Hour)); until.After(w.paused) {
		w.paused = until
	}
}

// slowDown reads what the source says about its limit.
func (w *web) slowDown(res *http.Response) {
	seconds := func(name string) (time.Duration, bool) {
		n, err := strconv.ParseFloat(res.Header.Get(name), 64)
		return time.Duration(n * float64(time.Second)), err == nil && n >= 0 && n < 1e6
	}
	reset, known := seconds("X-Ratelimit-Reset")
	if res.StatusCode != http.StatusTooManyRequests {
		if known && res.Header.Get("X-Ratelimit-Remaining") == "0" {
			w.pause(reset)
		}
		return
	}
	d := time.Minute
	if after, ok := seconds("Retry-After"); ok {
		d = after
	} else if at, err := http.ParseTime(res.Header.Get("Retry-After")); err == nil {
		d = time.Until(at)
	} else if known {
		d = reset
	}
	w.pause(d)
}

// send returns a successful answer, whose body the caller closes. Every
// failure is an error that people may see.
func (w *web) send(ctx context.Context, method, address, key string, body []byte) (*http.Response, error) {
	if err := w.wait(ctx); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", w.agent)
	if key != "" {
		req.Header.Set(keyHeader, key)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := w.http.Do(req)
	if err != nil {
		if ctx.Err() == context.Canceled {
			return nil, ctx.Err()
		}
		slog.Warn("calling a plugin source", "source", w.name, "error", err)
		return nil, w.unavailable("does not answer")
	}
	w.slowDown(res)
	if res.StatusCode == http.StatusOK {
		return res, nil
	}
	res.Body.Close()
	switch {
	case res.StatusCode == http.StatusTooManyRequests:
		w.mu.Lock()
		defer w.mu.Unlock()
		return nil, w.busy(time.Until(w.paused))
	case res.StatusCode == http.StatusNotFound:
		return nil, w.notFound()
	case key != "" && (res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden):
		return nil, w.rejected()
	}
	slog.Warn("a plugin source refused a request", "source", w.name, "status", res.Status, "path", req.URL.Path)
	return nil, w.unavailable("answered with an error (" + res.Status + ")")
}

// call reads a JSON answer. in is nil for a GET.
func (w *web) call(ctx context.Context, address, key string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	method, body := http.MethodGet, []byte(nil)
	if in != nil {
		method = http.MethodPost
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	cached := w.cache && in == nil
	if cached {
		w.mu.Lock()
		old, ok := w.saved[address]
		w.mu.Unlock()
		if ok && time.Now().Before(old.until) {
			return json.Unmarshal(old.body, out)
		}
	}
	res, err := w.send(ctx, method, address, key, body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return w.unavailable("stopped answering")
	}
	if err := json.Unmarshal(b, out); err != nil {
		slog.Warn("a plugin source sent an unexpected answer", "source", w.name, "error", err)
		return w.unavailable("sent an answer that this version does not understand")
	}
	if cached {
		w.save(address, b)
	}
	return nil
}

// save keeps an answer for a while. It drops the outdated ones, and then the
// oldest ones if there are too many.
func (w *web) save(address string, body []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.saved, address)
	if len(body) > cacheSize/2 {
		return
	}
	now, size := time.Now(), len(body)
	for a, x := range w.saved {
		if now.Before(x.until) {
			size += len(x.body)
		} else {
			delete(w.saved, a)
		}
	}
	for size > cacheSize {
		oldest := ""
		for a, x := range w.saved {
			if oldest == "" || x.until.Before(w.saved[oldest].until) {
				oldest = a
			}
		}
		size -= len(w.saved[oldest].body)
		delete(w.saved, oldest)
	}
	w.saved[address] = saved{bytes.Clone(body), now.Add(cacheFor)} // without the spare room of ReadAll
}

// link returns an address from a source only if a browser may safely open it.
func link(address, fallback string) string {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
		return fallback
	}
	return address
}
