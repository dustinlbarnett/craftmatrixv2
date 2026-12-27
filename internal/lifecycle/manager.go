package lifecycle

import (
	"context"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/httpapi"
)

const (
	maxFile = 4 << 30
	// changeTime is a little longer than the agent takes at most, because
	// deleting a large world on a slow disk is not quick.
	changeTime = 11 * time.Minute
	// quiet is how long a browser may send nothing during an upload.
	quiet = time.Minute
)

// place returns the path of a request, which is empty for the top folder.
func place(q *httpapi.Request) (string, error) {
	p := q.Query("path")
	if p == nil {
		return "", nil
	}
	return *p, checkPath(*p)
}

func query(name string) string {
	if name == "" {
		return ""
	}
	return "?" + url.Values{"path": {name}}.Encode()
}

func (s *Service) listFiles(q *httpapi.Request) (any, error) {
	name, err := place(q)
	if err != nil {
		return nil, err
	}
	_, out, err := s.ask(q, "GET", "/files"+query(name), nil)
	return out, err
}

func (s *Service) changeFiles(q *httpapi.Request) (any, error) {
	type change struct {
		Action string `json:"action"`
		Path   string `json:"path"`
		To     string `json:"to,omitempty"`
	}
	var in struct {
		Changes []change `json:"changes"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	for _, c := range in.Changes {
		if err := checkPath(c.Path); err != nil {
			return nil, err
		}
		if (c.Action == "move") != (c.To != "") {
			return nil, httpapi.Invalid("Only a move needs a new path")
		}
		if c.To != "" {
			if err := checkPath(c.To); err != nil {
				return nil, err
			}
		}
	}
	i, _, err := s.askFor(q, changeTime, "POST", "/files", in, false)
	outcome := audit.Succeeded
	if err != nil {
		if i.ID == "" {
			return nil, err
		}
		outcome = audit.Failed // some of the changes may have been made
	}
	record := audit.By(q, outcome).On("instance", i.ID, i.Name).With("changes", in.Changes).Write(context.WithoutCancel(q.Context()), s.Pool)
	if err != nil {
		return nil, err
	}
	return nil, record
}

func (s *Service) downloadFile(q *httpapi.Request) error {
	name, err := place(q)
	if err != nil {
		return err
	}
	i, c, err := s.agentOf(q.Context(), q)
	if err != nil {
		return err
	}
	res, err := c.Send(q.Context(), "GET", "/instances/"+i.ID+"/files/content"+query(name), nil, nil)
	if err != nil {
		return agentError(err)
	}
	defer res.Body.Close()
	file := path.Base(name)
	if name == "" {
		file = i.Name
	}
	h := q.W.Header()
	// The browser must save the file and never show it, whatever is in it.
	h.Set("Content-Type", "application/octet-stream")
	if res.Header.Get("Content-Type") == "application/zip" {
		file += ".zip"
		h.Set("Content-Type", "application/zip")
	}
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file}))
	if res.ContentLength >= 0 {
		h.Set("Content-Length", strconv.FormatInt(res.ContentLength, 10))
	}
	if _, err := io.Copy(q.W, res.Body); err != nil {
		// Without its end, the browser sees that the file is not complete.
		panic(http.ErrAbortHandler)
	}
	return nil
}

// uploadFile streams the body to the host. Nothing is kept here.
func (s *Service) uploadFile(q *httpapi.Request) error {
	name, err := place(q)
	if err != nil {
		return err
	}
	switch {
	case q.ContentLength < 0:
		return httpapi.Invalid("The length of the file is missing")
	case q.ContentLength > maxFile:
		return httpapi.Fail(http.StatusRequestEntityTooLarge, "too_large", "A file may have at most 4 GB")
	}
	i, c, err := s.agentOf(q.Context(), q)
	if err != nil {
		return err
	}
	to := url.Values{"path": {name}, "size_bytes": {strconv.FormatInt(q.ContentLength, 10)}}
	if r := q.Query("replace"); r != nil && strings.EqualFold(*r, "true") {
		to.Set("replace", "true")
	}
	res, err := c.Send(q.Context(), "PUT", "/instances/"+i.ID+"/files/content?"+to.Encode(), httpapi.NewPatient(q, quiet),
		// The agent can then refuse a file before gigabytes of it are on their way.
		http.Header{"Content-Type": {"application/octet-stream"}, "Expect": {"100-continue"}})
	if err != nil {
		return agentError(err)
	}
	res.Body.Close()
	err = audit.By(q, audit.Succeeded).On("instance", i.ID, i.Name).With("path", name).With("size_bytes", q.ContentLength).
		Write(context.WithoutCancel(q.Context()), s.Pool)
	if err != nil {
		return err
	}
	q.W.WriteHeader(http.StatusNoContent)
	return nil
}
