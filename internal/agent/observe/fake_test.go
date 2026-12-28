package observe

import (
	"archive/tar"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeEngine answers like Docker, or like Podman with whole seconds only.
type fakeEngine struct {
	seconds bool
	socket  string

	mu         sync.Mutex
	containers map[string]*fakeContainer
	changed    chan struct{}
	lists      int
}

type fakeContainer struct {
	id, instance, state string
	started             string
	created             time.Time
	log                 []fakeLine
	crashes             map[string]fakeFile
	cpu, memory         int64
}

type fakeLine struct {
	at     time.Time
	stream byte
	text   string // with its end
}

type fakeFile struct {
	at   time.Time
	text string
}

func newFake(t *testing.T, seconds bool) *fakeEngine {
	t.Helper()
	f := &fakeEngine{seconds: seconds, socket: filepath.Join(t.TempDir(), "s"), containers: map[string]*fakeContainer{}, changed: make(chan struct{})}
	l, err := net.Listen("unix", f.socket)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /version", func(w http.ResponseWriter, _ *http.Request) {
		name := "Engine"
		if seconds {
			name = "Podman Engine"
		}
		fmt.Fprintf(w, `{"MinAPIVersion":"1.44","Components":[{"Name":%q}]}`, name)
	})
	mux.HandleFunc("GET /v1.44/containers/json", f.list)
	mux.HandleFunc("GET /v1.44/events", func(w http.ResponseWriter, r *http.Request) {
		for {
			f.mu.Lock()
			changed := f.changed
			f.mu.Unlock()
			http.NewResponseController(w).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-changed:
				io.WriteString(w, `{"Type":"container"}`+"\n")
			}
		}
	})
	mux.HandleFunc("GET /v1.44/containers/{id}/json", f.with(func(c *fakeContainer, w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"Id": c.id, "Created": c.created, "State": map[string]any{"StartedAt": c.started, "FinishedAt": c.state}})
	}))
	mux.HandleFunc("GET /v1.44/containers/{id}/stats", f.with(func(c *fakeContainer, w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"cpu_stats":{"cpu_usage":{"total_usage":%d}},"memory_stats":{"usage":%d,"stats":{"inactive_file":1048576}}}`, c.cpu, c.memory)
	}))
	mux.HandleFunc("/v1.44/containers/{id}/archive", f.with(f.archive))
	mux.HandleFunc("GET /v1.44/containers/{id}/logs", f.logs)
	srv := &httptest.Server{Listener: l, Config: &http.Server{Handler: mux}}
	srv.Start()
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	return f
}

// change edits the engine's state and wakes the readers of logs.
func (f *fakeEngine) change(do func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	do()
	close(f.changed)
	f.changed = make(chan struct{})
}

func (f *fakeEngine) with(h func(*fakeContainer, http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		c := f.containers[r.PathValue("id")]
		if c == nil {
			http.Error(w, "no such container", 404)
			return
		}
		h(c, w, r)
	}
}

func (f *fakeEngine) list(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists++
	out := []map[string]any{}
	for _, c := range f.containers {
		out = append(out, map[string]any{"Id": c.id, "State": c.state, "Labels": map[string]string{instanceLabel: c.instance}})
	}
	json.NewEncoder(w).Encode(out)
}

func (f *fakeEngine) archive(c *fakeContainer, w http.ResponseWriter, r *http.Request) {
	if c.crashes == nil || r.URL.Query().Get("path") != crashDir {
		http.Error(w, "no such folder", 404)
		return
	}
	stat := fmt.Sprintf(`{"name":"crash-reports","mtime":"%d files"}`, len(c.crashes))
	w.Header().Set("X-Docker-Container-Path-Stat", base64.StdEncoding.EncodeToString([]byte(stat)))
	if r.Method == "HEAD" {
		return
	}
	out := tar.NewWriter(w)
	defer out.Close()
	out.WriteHeader(&tar.Header{Name: "crash-reports/", Typeflag: tar.TypeDir})
	out.WriteHeader(&tar.Header{Name: "crash-reports/link.txt", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"})
	for name, x := range c.crashes {
		out.WriteHeader(&tar.Header{Name: "crash-reports/" + name, Typeflag: tar.TypeReg, Size: int64(len(x.text)), ModTime: x.at})
		io.WriteString(out, x.text)
	}
}

func (f *fakeEngine) logs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var since time.Time
	if s, nanos, ok := strings.Cut(q.Get("since"), "."); ok {
		var a, b int64
		fmt.Sscan(s, &a)
		fmt.Sscan(strings.TrimLeft(nanos, "0")+" 0", &b)
		since = time.Unix(a, b)
	}
	sent := 0
	var last *fakeContainer
	for {
		f.mu.Lock()
		c, changed := f.containers[r.PathValue("id")], f.changed
		if c == nil {
			f.mu.Unlock()
			if last == nil {
				http.Error(w, "no such container", 404)
			}
			return
		}
		last = c
		log, up := c.log, c.state == "running"
		f.mu.Unlock()
		for ; sent < len(log); sent++ {
			x := log[sent]
			if x.at.Before(since) {
				continue
			}
			stamp := x.at.UTC().Format(time.RFC3339Nano)
			if f.seconds {
				stamp = x.at.UTC().Format(time.RFC3339)
			}
			b := []byte(stamp + " " + x.text)
			var h [8]byte
			h[0] = x.stream
			binary.BigEndian.PutUint32(h[4:], uint32(len(b)))
			w.Write(append(h[:], b...))
		}
		http.NewResponseController(w).Flush()
		if !up || q.Get("follow") == "" {
			return
		}
		select {
		case <-changed:
		case <-r.Context().Done():
			return
		}
	}
}
