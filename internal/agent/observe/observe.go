// Package observe is the agent side of module M10. It keeps the logs of all
// servers on the host, and measures CPU, RAM and disk use. See README.md.
package observe

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"craftmatrix/internal/observe/logstore"
)

// instanceLabel is set by M5 on every container of an instance.
const instanceLabel = "craftmatrix.instance"

type Options struct {
	// Socket is the API of Docker or Podman.
	Socket string
	// StateDir is the agent's folder. Logs are in its folder `logs` and recent
	// samples in `metrics`.
	StateDir string
	// VolumeSizeMB returns the last measured size of an instance's volume.
	VolumeSizeMB func(instanceID string) (int64, bool)
	// TPS returns how many ticks per second the game of an instance ran at, if
	// that was measured since the last sample.
	TPS func(instanceID string) (float64, bool)
	// EngineDir returns the engine's own folder, or "" while it is not known.
	// The disk of that folder is measured, because the volumes are there.
	EngineDir func(context.Context) string

	poll time.Duration // how often to look for containers
	logs logstore.Options
}

type Observer struct {
	Options
	engine  *engine
	store   *logstore.Store
	capture *capture
	samples *sampler
}

func New(o Options) (*Observer, error) {
	if o.poll == 0 {
		o.poll = 2 * time.Second
	}
	o.logs.Dir = filepath.Join(o.StateDir, "logs")
	store, err := logstore.Open(o.logs)
	if err != nil {
		return nil, err
	}
	e := newEngine(o.Socket)
	samples, err := newSampler(o, e)
	if err != nil {
		return nil, err
	}
	return &Observer{Options: o, engine: e, store: store, samples: samples, capture: newCapture(e, store, o.poll)}, nil
}

// Run records logs and measurements until ctx ends. The agent's own log is
// taken from own and stored under the host id.
func (o *Observer) Run(ctx context.Context, hostID string, own *logstore.Tee) {
	var parts, last sync.WaitGroup
	parts.Go(func() { o.store.Run(ctx) })
	parts.Go(func() { o.capture.run(ctx) })
	parts.Go(func() { o.samples.run(ctx) })
	// The agent's own log ends after everything that could write to it.
	end, stop := context.WithCancel(context.WithoutCancel(ctx))
	last.Go(func() { own.Run(end, o.store.Set(hostID)) })
	parts.Wait()
	stop()
	last.Wait()
	o.store.Flush()
}

// BeforeRemove stores the last output of a container that has stopped and is
// about to be removed.
func (o *Observer) BeforeRemove(ctx context.Context, instanceID, container string) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := o.capture.finish(ctx, instanceID, container); err != nil {
		slog.Error("the last output of a container could not be stored", "instance", instanceID, "error", err)
	}
}

// Routes adds the calls of this module to the agent's API, which has already
// checked the request against the contract.
func (o *Observer) Routes(mux *http.ServeMux) {
	set := func(f func(*logstore.Set, http.ResponseWriter, *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			l, ok := o.store.Find(r.PathValue("id"))
			if !ok {
				fail(w, 404, "not_found", "There is no log with that id on this host")
				return
			}
			f(l, w, r)
		}
	}
	mux.HandleFunc("GET /v1/log-sets", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, 200, map[string]any{"items": o.store.List()})
	})
	mux.HandleFunc("GET /v1/log-sets/{id}/lines", set(func(l *logstore.Set, w http.ResponseWriter, r *http.Request) {
		p, err := l.Read(r.Context(), logstore.ParseQuery(r.URL.Query()))
		switch {
		case r.Context().Err() != nil:
		case errors.Is(err, logstore.ErrCursor):
			fail(w, 400, "invalid_request", "The cursor is not valid")
		case err != nil:
			slog.Error("a log could not be read", "set", r.PathValue("id"), "error", err)
			fail(w, 500, "internal", "The log could not be read")
		default:
			answer(w, 200, p)
		}
	}))
	mux.HandleFunc("GET /v1/log-sets/{id}/download", set(func(l *logstore.Set, w http.ResponseWriter, r *http.Request) {
		if err := l.Download(w, r); err != nil {
			slog.Warn("a log download was not finished", "set", r.PathValue("id"), "error", err)
		}
	}))
	mux.HandleFunc("GET /v1/log-sets/{id}/stream", set(func(l *logstore.Set, w http.ResponseWriter, r *http.Request) { l.Follow(w, r, nil) }))
	mux.HandleFunc("GET /v1/metrics", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		after, _ := time.Parse(time.RFC3339, q.Get("after"))
		limit, err := strconv.Atoi(q.Get("limit"))
		if err != nil {
			limit = 5000
		}
		items, more := o.samples.after(after, limit)
		answer(w, 200, map[string]any{"items": items, "more": more})
	})
	mux.HandleFunc("PUT /v1/settings", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			LogDays int `json:"log_days"`
		}
		err := json.NewDecoder(r.Body).Decode(&in)
		if err != nil || in.LogDays < logstore.MinDays {
			fail(w, 400, "invalid_request", "Logs are kept for at least 30 days")
			return
		}
		if err := o.store.SetDays(in.LogDays); err != nil {
			slog.Error("the time to keep logs could not be saved", "error", err)
			fail(w, 500, "internal", "The setting could not be saved")
			return
		}
		w.WriteHeader(204)
	})
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, code, message string) {
	answer(w, status, map[string]string{"code": code, "message": message})
}
