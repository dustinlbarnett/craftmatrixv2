package lifecycle

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"craftmatrix/internal/hosts/agentapi"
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

// unzipFile goes on if the browser leaves, because the host does as well, and
// the audit log should say how it ended.
func (s *Service) unzipFile(q *httpapi.Request) (any, error) {
	var in struct {
		Path string `json:"path"`
		To   string `json:"to"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	for _, p := range []string{in.Path, in.To} {
		if err := checkPath(p); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(q.Context()), changeTime)
	defer cancel()
	i, c, err := s.agentOf(ctx, q)
	if err != nil {
		return nil, err
	}
	err = agentError(c.Call(ctx, "POST", "/instances/"+i.ID+"/files/unzip", in, nil))
	outcome := audit.Succeeded
	if err != nil {
		outcome = audit.Failed
	}
	record := audit.By(q, outcome).On("instance", i.ID, i.Name).With("path", in.Path).With("to", in.To).Write(context.WithoutCancel(ctx), s.Pool)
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

// MaxAddon is the largest add-on. It is our own limit: every player downloads
// the resource packs before joining, so size costs time and traffic.
const MaxAddon = 1 << 30

// oldMaxAddon is what agents took before MaxAddon was raised.
const oldMaxAddon = 256 << 20

// refusedAddon is agentError for an add-on, which an older agent may find too
// large.
func refusedAddon(err error, size int64) error {
	if size > oldMaxAddon && (agentapi.HasCode(err, "too_large") || agentapi.HasCode(err, "invalid_request")) {
		return httpapi.Conflict("agent_outdated", "The agent on this host only takes add-ons of up to 250 MB. Update it on the host's page")
	}
	return agentError(err)
}

func (s *Service) listAddons(q *httpapi.Request) (any, error) {
	i, c, err := s.bedrockAgent(q)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(q.Context(), readTimeout)
	defer cancel()
	var out json.RawMessage
	err = c.Call(ctx, "GET", "/instances/"+i.ID+"/addons", nil, &out)
	return out, agentError(err)
}

// bedrockAgent is agentOf for a server that has add-ons.
func (s *Service) bedrockAgent(q *httpapi.Request) (instance, *agentapi.Client, error) {
	i, err := getInstance(q.Context(), s.Pool, q.ID())
	if err == nil && i.Software != "bedrock" {
		err = httpapi.Conflict("wrong_state", "Only Bedrock servers have add-ons")
	}
	if err != nil {
		return i, nil, err
	}
	c, err := s.client(q.Context(), i.HostID)
	return i, c, err
}

// uploadAddon streams the body to the host, which reads the packs in it.
func (s *Service) uploadAddon(q *httpapi.Request) (any, error) {
	switch {
	case q.ContentLength <= 0:
		return nil, httpapi.Invalid("The file is empty, or its length is missing")
	case q.ContentLength > MaxAddon:
		return nil, httpapi.Fail(http.StatusRequestEntityTooLarge, "too_large", "An add-on may have at most 1 GB")
	}
	i, c, err := s.bedrockAgent(q)
	if err != nil {
		return nil, err
	}
	name := *q.Query("file_name")
	out, err := sendAddon(q.Context(), c, i.ID, name, q.ContentLength, httpapi.NewPatient(q, quiet))
	if err != nil {
		return nil, err
	}
	return out, audit.By(q, audit.Succeeded).On("instance", i.ID, i.Name).With("file_name", name).With("size_bytes", q.ContentLength).
		Write(context.WithoutCancel(q.Context()), s.Pool)
}

// installAddon downloads an add-on and sends it to the host.
func (s *Service) installAddon(q *httpapi.Request) (any, error) {
	var in AddonDownload
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	i, c, err := s.bedrockAgent(q)
	if err != nil {
		return nil, err
	}
	if s.Addons == nil {
		return nil, httpapi.Conflict("source_unavailable", "Add-ons cannot be downloaded here")
	}
	path, name, err := s.Addons.FetchAddon(q.Context(), in)
	if err != nil {
		return nil, err
	}
	defer os.Remove(path)
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	out, err := sendAddon(q.Context(), c, i.ID, name, info.Size(), f)
	if err != nil {
		return nil, err
	}
	e := audit.By(q, audit.Succeeded).On("instance", i.ID, i.Name).With("file_name", name).With("size_bytes", info.Size())
	if u, err := url.Parse(strings.TrimSpace(in.URL)); in.URL != "" && err == nil {
		e = e.With("source", u.Hostname()) // the rest of a link can hold a secret
	} else {
		e = e.With("source", "curseforge").With("project_id", in.ProjectID).With("version_id", in.VersionID)
	}
	return out, e.Write(context.WithoutCancel(q.Context()), s.Pool)
}

// sendAddon returns the add-ons that the server has then.
func sendAddon(ctx context.Context, c *agentapi.Client, id, name string, size int64, body io.Reader) (json.RawMessage, error) {
	to := url.Values{"file_name": {name}, "size_bytes": {strconv.FormatInt(size, 10)}}
	res, err := c.Send(ctx, "POST", "/instances/"+id+"/addons?"+to.Encode(), body,
		http.Header{"Content-Type": {"application/octet-stream"}, "Expect": {"100-continue"}})
	if err != nil {
		return nil, refusedAddon(err, size)
	}
	defer res.Body.Close()
	var out json.RawMessage
	err = json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&out)
	return out, agentError(err)
}

// changeAddons makes a change on the host and records it.
func (s *Service) changeAddons(q *httpapi.Request, method, path string, body any, detail func(audit.Event) audit.Event) (any, error) {
	i, c, err := s.bedrockAgent(q)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(q.Context(), time.Minute)
	defer cancel()
	var out json.RawMessage
	if err := c.Call(ctx, method, "/instances/"+i.ID+path, body, &out); err != nil {
		return nil, agentError(err)
	}
	return out, detail(audit.By(q, audit.Succeeded).On("instance", i.ID, i.Name)).Write(context.WithoutCancel(q.Context()), s.Pool)
}

func (s *Service) updateAddon(q *httpapi.Request) (any, error) {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	id := q.PathValue("addon_id")
	return s.changeAddons(q, "PUT", "/addons/"+url.PathEscape(id), in, func(e audit.Event) audit.Event { return e.With("addon_id", id).With("enabled", in.Enabled) })
}

func (s *Service) removeAddon(q *httpapi.Request) (any, error) {
	id := q.PathValue("addon_id")
	return s.changeAddons(q, "DELETE", "/addons/"+url.PathEscape(id), nil, func(e audit.Event) audit.Event { return e.With("addon_id", id) })
}

func (s *Service) turnOnBetaAPIs(q *httpapi.Request) (any, error) {
	return s.changeAddons(q, "POST", "/beta-apis", nil, func(e audit.Event) audit.Event { return e })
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
