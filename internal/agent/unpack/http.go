package unpack

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"time"
)

var idRE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// quiet is how long a sender may pause before the connection counts as dead.
// Without it, a lost connection would block the next try for minutes.
const quiet = time.Minute

// view is the contract's Upload.
type view struct {
	ID         string      `json:"id"`
	Size       *int64      `json:"size_bytes"`
	Received   int64       `json:"received_bytes"`
	State      string      `json:"state"`
	Inspection *Inspection `json:"inspection"`
	Error      *failure    `json:"error"`
}

func (u *upload) view() view {
	v := view{ID: u.ID, Received: u.received, State: u.state(), Inspection: u.Inspection, Error: u.Failure}
	if u.FolderItem == "" {
		v.Size = &u.Size
	}
	return v
}

// Register adds the import operations of the agent API. The caller checks who
// may call them.
func (s *Store) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/import-folder", func(w http.ResponseWriter, r *http.Request) {
		answer(w, 200, s.folder)
	})
	mux.HandleFunc("PUT /v1/uploads/{id}", func(w http.ResponseWriter, r *http.Request) {
		answer(w, 201, func() (any, error) {
			var in createRequest
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
			d.DisallowUnknownFields()
			if err := d.Decode(&in); err != nil {
				return nil, refuse(400, "invalid_request", "%v", err)
			}
			return s.create(r.PathValue("id"), in)
		})
	})
	mux.HandleFunc("GET /v1/uploads/{id}", func(w http.ResponseWriter, r *http.Request) {
		answer(w, 200, func() (any, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if u := s.uploads[r.PathValue("id")]; u != nil {
				return u.view(), nil
			}
			return nil, unknown()
		})
	})
	mux.HandleFunc("GET /v1/uploads/{id}/forwarding-secret", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		answer(w, 200, func() (any, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			u := s.uploads[r.PathValue("id")]
			if u == nil || u.Inspection == nil || u.Inspection.Proxy == nil || u.Inspection.Proxy.ForwardingMode != "modern" || u.Secret == "" {
				return nil, refuse(404, "not_found", "There is no proxy with modern forwarding in this upload")
			}
			return map[string]string{"secret": u.Secret}, nil
		})
	})
	mux.HandleFunc("DELETE /v1/uploads/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Delete(r.PathValue("id")); err != nil {
			writeError(w, err)
			return
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("PATCH /v1/uploads/{id}", func(w http.ResponseWriter, r *http.Request) {
		offset, err := strconv.ParseInt(r.Header.Get("Upload-Offset"), 10, 64)
		if err != nil || offset < 0 {
			writeError(w, refuse(400, "invalid_request", "Upload-Offset is missing or wrong"))
			return
		}
		at, err := s.append(r.PathValue("id"), offset, r.ContentLength, &patient{r.Body, http.NewResponseController(w)})
		if err != nil {
			writeError(w, err)
			return
		}
		w.Header().Set("Upload-Offset", strconv.FormatInt(at, 10))
		w.WriteHeader(204)
	})
}

// patient gives the sender a new deadline for each read.
type patient struct {
	body interface{ Read([]byte) (int, error) }
	c    *http.ResponseController
}

func (p *patient) Read(b []byte) (int, error) {
	p.c.SetReadDeadline(time.Now().Add(quiet)) // not supported in some tests
	n, err := p.body.Read(b)
	if err != nil {
		p.c.SetReadDeadline(time.Time{})
	}
	return n, err
}

func answer(w http.ResponseWriter, status int, f func() (any, error)) {
	v, err := f()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, status, v)
}

func writeError(w http.ResponseWriter, err error) {
	e := (*Error)(nil)
	if !errors.As(err, &e) {
		slog.Error("an import request failed", "error", err)
		e = refuse(500, "internal", "The agent could not do this: %v", err)
	}
	status := e.Status
	if status == 0 {
		status = 400
	}
	code := e.Code
	if code == "archive_invalid" { // a code of operations and inspections only
		code = "invalid_request"
	}
	writeJSON(w, status, failure{code, e.Message})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

type folderItem struct {
	Name       string    `json:"name"`
	Kind       string    `json:"kind"` // directory or archive
	ModifiedAt time.Time `json:"modified_at"`
}

// folder lists what an Admin put in the import folder. Anything that cannot be
// imported is left out.
func (s *Store) folder() (any, error) {
	out := struct {
		Path  string       `json:"path"`
		Items []folderItem `json:"items"`
	}{s.ImportDir, []folderItem{}}
	items, err := os.ReadDir(s.ImportDir)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, it := range items {
		st, err := it.Info()
		if err != nil || !filenameRE.MatchString(it.Name()) || len(out.Items) == 1000 {
			continue
		}
		switch {
		case st.IsDir():
			out.Items = append(out.Items, folderItem{it.Name(), "directory", st.ModTime().UTC()})
		case st.Mode().IsRegular() && isArchive(it.Name()):
			out.Items = append(out.Items, folderItem{it.Name(), "archive", st.ModTime().UTC()})
		}
	}
	return out, nil
}
