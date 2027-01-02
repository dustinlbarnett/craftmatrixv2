// Package engine talks to the Docker-compatible API that both Docker and
// rootless Podman serve. It uses only calls that behave the same on both.
package engine

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// baseVersion is the API version that the agent is written for. Docker 20.10
// and Podman 4 serve it. Current Docker releases refuse it and name an oldest
// version of their own, which is used instead.
const baseVersion = "1.41"

type Engine struct {
	hc *http.Client

	mu      sync.Mutex
	version string // agreed with the engine, or empty
}

// api returns the version to use. The answer is kept until a request fails,
// because the engine can be updated while the agent runs.
func (e *Engine) api(ctx context.Context) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.version != "" {
		return e.version, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://engine/version", nil)
	if err != nil {
		return "", err
	}
	res, err := e.hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("container engine: %w", err)
	}
	defer res.Body.Close()
	var v struct{ MinAPIVersion string }
	if err := json.NewDecoder(res.Body).Decode(&v); err != nil {
		return "", fmt.Errorf("container engine: version: %w", err)
	}
	e.version = baseVersion
	if newer(v.MinAPIVersion, baseVersion) {
		e.version = v.MinAPIVersion
	}
	return e.version, nil
}

// newer compares versions such as 1.44.
func newer(a, b string) bool {
	var a1, a2, b1, b2 int
	fmt.Sscanf(a, "%d.%d", &a1, &a2)
	fmt.Sscanf(b, "%d.%d", &b1, &b2)
	return a1 > b1 || a1 == b1 && a2 > b2
}

func (e *Engine) forget() {
	e.mu.Lock()
	e.version = ""
	e.mu.Unlock()
}

func New(socket string) *Engine {
	var d net.Dialer
	return &Engine{hc: &http.Client{Transport: &http.Transport{
		DialContext:     func(ctx context.Context, _, _ string) (net.Conn, error) { return d.DialContext(ctx, "unix", socket) },
		MaxIdleConns:    16,
		IdleConnTimeout: 30 * time.Second,
	}}}
}

// Error is an answer with an error status.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("container engine: %s", e.Message) }

func IsNotFound(err error) bool {
	e := (*Error)(nil)
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

func (e *Engine) raw(ctx context.Context, method, path string, contentType string, body io.Reader, headers ...string) (*http.Response, error) {
	version, err := e.api(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://engine/v"+version+path, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := e.hc.Do(req)
	if err != nil {
		e.forget()
		return nil, fmt.Errorf("container engine: %w", err)
	}
	if res.StatusCode == http.StatusBadRequest {
		e.forget() // perhaps because of the version
	}
	if res.StatusCode >= 400 {
		defer res.Body.Close()
		var m struct{ Message string }
		b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		if json.Unmarshal(b, &m) != nil || m.Message == "" {
			m.Message = strings.TrimSpace(string(b))
		}
		return nil, &Error{res.StatusCode, m.Message}
	}
	return res, nil
}

func (e *Engine) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	res, err := e.raw(ctx, method, path, "application/json", body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if out == nil {
		_, err = io.Copy(io.Discard, res.Body)
		return err
	}
	return json.NewDecoder(res.Body).Decode(out)
}

type Info struct {
	Name            string // docker or podman
	Version         string
	Rootless        bool
	DataDir         string
	MemoryLimit     bool
	CPULimit        bool
	SecurityOptions []string
}

func (e *Engine) Info(ctx context.Context) (Info, error) {
	var v struct {
		Version    string
		Components []struct{ Name string }
	}
	if err := e.do(ctx, "GET", "/version", nil, &v); err != nil {
		return Info{}, err
	}
	var i struct {
		DockerRootDir, ServerVersion string
		MemoryLimit, CpuCfsQuota     bool
		SecurityOptions              []string
		Rootless                     bool
	}
	if err := e.do(ctx, "GET", "/info", nil, &i); err != nil {
		return Info{}, err
	}
	out := Info{Name: "docker", Version: v.Version, Rootless: i.Rootless, DataDir: i.DockerRootDir,
		MemoryLimit: i.MemoryLimit, CPULimit: i.CpuCfsQuota, SecurityOptions: i.SecurityOptions}
	for _, c := range v.Components {
		if strings.Contains(strings.ToLower(c.Name), "podman") {
			out.Name = "podman"
		}
	}
	for _, s := range i.SecurityOptions {
		out.Rootless = out.Rootless || strings.Contains(s, "rootless")
	}
	return out, nil
}

// ImageDigest returns the digest of a local image, or a not found error.
func (e *Engine) ImageDigest(ctx context.Context, image string) (string, error) {
	var i struct {
		ID          string `json:"Id"`
		RepoDigests []string
	}
	if err := e.do(ctx, "GET", "/images/"+image+"/json", nil, &i); err != nil {
		return "", err
	}
	for _, d := range i.RepoDigests {
		if _, sum, ok := strings.Cut(d, "@"); ok {
			return sum, nil
		}
	}
	if !strings.HasPrefix(i.ID, "sha256:") { // Podman leaves it out
		return "sha256:" + i.ID, nil
	}
	return i.ID, nil
}

// Pull downloads an image. The call returns 200 and reports a failure inside
// its stream, so the stream must be read. progress gets a short text.
func (e *Engine) Pull(ctx context.Context, image string, progress func(string)) error {
	if !strings.Contains(image, "@") {
		// Without a tag, Docker would pull every tag of the image.
		if last := image[strings.LastIndex(image, "/")+1:]; !strings.Contains(last, ":") {
			image += ":latest"
		}
	}
	res, err := e.raw(ctx, "POST", "/images/create?fromImage="+url.QueryEscape(image), "", nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	type layer struct{ current, total int64 }
	layers, last := map[string]layer{}, time.Time{}
	dec := json.NewDecoder(res.Body)
	for {
		var m struct {
			ID             string `json:"id"`
			Error          string `json:"error"`
			ProgressDetail struct{ Current, Total int64 }
		}
		if err := dec.Decode(&m); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if m.Error != "" {
			return errors.New(m.Error)
		}
		if m.ProgressDetail.Total > 0 {
			layers[m.ID] = layer{m.ProgressDetail.Current, m.ProgressDetail.Total}
		}
		if progress != nil && len(layers) > 0 && time.Since(last) > 2*time.Second {
			last = time.Now()
			var sum layer
			for _, l := range layers {
				sum.current, sum.total = sum.current+l.current, sum.total+l.total
			}
			progress(fmt.Sprintf("%d of %d MB", sum.current>>20, sum.total>>20))
		}
	}
}

func (e *Engine) EnsureNetwork(ctx context.Context, name string, labels, options map[string]string) error {
	err := e.do(ctx, "GET", "/networks/"+url.PathEscape(name), nil, nil)
	if !IsNotFound(err) {
		return err
	}
	in := map[string]any{"Name": name, "Driver": "bridge", "Labels": labels, "CheckDuplicate": true}
	if len(options) > 0 {
		in["Options"] = options
	}
	err = e.do(ctx, "POST", "/networks/create", in, nil)
	if err != nil && e.do(ctx, "GET", "/networks/"+url.PathEscape(name), nil, nil) == nil {
		return nil // another operation was faster
	}
	return err
}

// NetworkLabels returns the labels of a network.
func (e *Engine) NetworkLabels(ctx context.Context, name string) (map[string]string, error) {
	var n struct{ Labels map[string]string }
	err := e.do(ctx, "GET", "/networks/"+url.PathEscape(name), nil, &n)
	return n.Labels, err
}

// RemoveNetwork fails while a container uses the network.
func (e *Engine) RemoveNetwork(ctx context.Context, name string) error {
	return e.do(ctx, "DELETE", "/networks/"+url.PathEscape(name), nil, nil)
}

func (e *Engine) VolumeExists(ctx context.Context, name string) (bool, error) {
	err := e.do(ctx, "GET", "/volumes/"+url.PathEscape(name), nil, nil)
	if IsNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// Volumes returns the names of all volumes with the label.
func (e *Engine) Volumes(ctx context.Context, label string) (names []string, err error) {
	filters, _ := json.Marshal(map[string][]string{"label": {label}})
	var out struct{ Volumes []struct{ Name string } }
	err = e.do(ctx, "GET", "/volumes?filters="+url.QueryEscape(string(filters)), nil, &out)
	for _, v := range out.Volumes {
		names = append(names, v.Name)
	}
	return names, err
}

func (e *Engine) CreateVolume(ctx context.Context, name string, labels map[string]string) error {
	return e.do(ctx, "POST", "/volumes/create", map[string]any{"Name": name, "Labels": labels}, nil)
}

func (e *Engine) RemoveVolume(ctx context.Context, name string) error {
	return e.do(ctx, "DELETE", "/volumes/"+url.PathEscape(name), nil, nil)
}

type Container struct {
	ID           string `json:"Id"`
	Name         string
	RestartCount int
	Config       struct {
		Image  string
		Labels map[string]string
	}
	State struct {
		Status    string // created, running, restarting, exited and so on
		Running   bool
		ExitCode  int
		OOMKilled bool
		StartedAt string
	}
	Mounts          []struct{ Type, Name string }
	NetworkSettings struct {
		Networks map[string]struct{ IPAddress string }
		Ports    map[string][]struct{ HostPort string }
	}
}

// Up reports whether the container runs or is still on its way down.
func (c Container) Up() bool { return c.State.Running || c.State.Status == "stopping" }

func (e *Engine) Inspect(ctx context.Context, name string) (c Container, err error) {
	err = e.do(ctx, "GET", "/containers/"+name+"/json", nil, &c)
	return
}

// Summary is one line of a container list.
type Summary struct {
	ID      string `json:"Id"`
	Names   []string
	State   string
	Labels  map[string]string
	Created int64
	Mounts  []struct{ Type, Name string }
}

// List returns all containers, also stopped ones. filters can be nil.
func (e *Engine) List(ctx context.Context, filters map[string][]string) (out []Summary, err error) {
	path := "/containers/json?all=1"
	if filters != nil {
		b, _ := json.Marshal(filters)
		path += "&filters=" + url.QueryEscape(string(b))
	}
	err = e.do(ctx, "GET", path, nil, &out)
	return
}

func (e *Engine) Create(ctx context.Context, name string, spec map[string]any) error {
	path := "/containers/create"
	if name != "" {
		path += "?name=" + name
	}
	return e.do(ctx, "POST", path, spec, nil)
}

func (e *Engine) Start(ctx context.Context, name string) error {
	return e.do(ctx, "POST", "/containers/"+name+"/start", nil, nil)
}

func (e *Engine) Rename(ctx context.Context, name, to string) error {
	return e.do(ctx, "POST", "/containers/"+name+"/rename?name="+to, nil, nil)
}

// Signal sends a signal and nothing more. The engine's stop call is not
// offered here on purpose: it kills the server when its timeout ends.
func (e *Engine) Signal(ctx context.Context, name, signal string) error {
	return e.do(ctx, "POST", "/containers/"+name+"/kill?signal="+signal, nil, nil)
}

// Remove deletes a container, killing it first if it runs. Podman's forced
// removal otherwise waits for the container's whole stop timeout.
func (e *Engine) Remove(ctx context.Context, name string) error {
	// An error here means that it is not running. The delete reports real problems.
	_ = e.Signal(ctx, name, "SIGKILL")
	err := e.do(ctx, "DELETE", "/containers/"+name+"?force=true", nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// Wait blocks until the container has ended, and returns its exit code.
func (e *Engine) Wait(ctx context.Context, name string) (int, error) {
	var out struct{ StatusCode int }
	err := e.do(ctx, "POST", "/containers/"+name+"/wait", nil, &out)
	return out.StatusCode, err
}

// Logs returns the last lines of a container.
func (e *Engine) Logs(ctx context.Context, name string, tail int) ([]string, error) {
	res, err := e.raw(ctx, "GET", fmt.Sprintf("/containers/%s/logs?stdout=1&stderr=1&tail=%d", name, tail), "", nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	out, err := demux(io.LimitReader(res.Body, 1<<20))
	if out = strings.TrimSpace(out); out == "" {
		return nil, err
	}
	lines := strings.Split(strings.ReplaceAll(out, "\r", ""), "\n")
	return lines[max(0, len(lines)-tail):], nil
}

// Line is a line of a container's output, with the time that the engine noted.
type Line struct {
	At   time.Time
	Text string
}

// Lines returns the last lines of a container with their times.
func (e *Engine) Lines(ctx context.Context, name string, tail int) (out []Line, err error) {
	res, err := e.raw(ctx, "GET", fmt.Sprintf("/containers/%s/logs?stdout=1&stderr=1&timestamps=1&tail=%d", name, tail), "", nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	text, err := demux(io.LimitReader(res.Body, 16<<20))
	for line := range strings.Lines(text) {
		stamp, rest, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
		if at, e := time.Parse(time.RFC3339Nano, stamp); e == nil {
			out = append(out, Line{at, rest})
		}
	}
	return out, err
}

// ExitError is a command that ran and failed.
type ExitError struct {
	Code   int
	Output string
}

func (e *ExitError) Error() string { return fmt.Sprintf("exit code %d: %s", e.Code, e.Output) }

// Exec runs a fixed argument list inside a container, without a shell. user
// can be empty for the image's default.
func (e *Engine) Exec(ctx context.Context, name, user string, cmd ...string) (string, error) {
	var ex struct {
		ID string `json:"Id"`
	}
	in := map[string]any{"AttachStdout": true, "AttachStderr": true, "User": user, "Cmd": cmd}
	if err := e.do(ctx, "POST", "/containers/"+name+"/exec", in, &ex); err != nil {
		return "", err
	}
	res, err := e.raw(ctx, "POST", "/exec/"+ex.ID+"/start", "application/json", strings.NewReader(`{"Detach":false,"Tty":false}`))
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	out, err := demux(io.LimitReader(res.Body, 4<<20))
	out = strings.TrimSpace(out)
	if err != nil {
		return out, err
	}
	var st struct{ ExitCode int }
	if err := e.do(ctx, "GET", "/exec/"+ex.ID+"/json", nil, &st); err != nil {
		return out, err
	}
	if st.ExitCode != 0 {
		return out, &ExitError{st.ExitCode, out}
	}
	return out, nil
}

// Session is a program in a container that stays open and takes lines.
type Session struct {
	conn io.ReadWriteCloser
	out  *bufio.Reader
	stop func() bool
}

// Open starts a program in a container. It ends with Close, with ctx or with
// the container.
func (e *Engine) Open(ctx context.Context, name, user string, cmd ...string) (*Session, error) {
	var ex struct {
		ID string `json:"Id"`
	}
	in := map[string]any{"AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "User": user, "Cmd": cmd}
	if err := e.do(ctx, "POST", "/containers/"+name+"/exec", in, &ex); err != nil {
		return nil, err
	}
	res, err := e.raw(ctx, "POST", "/exec/"+ex.ID+"/start", "application/json", strings.NewReader(`{"Detach":false,"Tty":false}`),
		"Connection", "Upgrade", "Upgrade", "tcp")
	if err != nil {
		return nil, err
	}
	conn, ok := res.Body.(io.ReadWriteCloser)
	if !ok {
		res.Body.Close()
		return nil, fmt.Errorf("container engine: no open connection to a program, but status %d", res.StatusCode)
	}
	s := &Session{conn: conn, out: bufio.NewReader(&frames{r: conn})}
	s.stop = context.AfterFunc(ctx, func() { conn.Close() }) // ctx no longer reaches an upgraded connection
	return s, nil
}

// Ask sends a line and returns the next line of the program's output that is
// not blank. Forge and NeoForge end an answer with a line break, which leaves
// a line with only a color code behind.
func (s *Session) Ask(line string) (string, error) {
	if _, err := io.WriteString(s.conn, line+"\n"); err != nil {
		return "", err
	}
	for {
		out, err := s.out.ReadString('\n')
		out = strings.TrimSpace(strings.ReplaceAll(out, "\x1b[0m", ""))
		if out != "" || err != nil {
			return out, err
		}
	}
}

func (s *Session) Close() error {
	s.stop()
	return s.conn.Close()
}

// frames reads what is inside the engine's framed stdout and stderr stream.
type frames struct {
	r    io.Reader
	left int64
}

func (f *frames) Read(p []byte) (int, error) {
	for f.left == 0 {
		var h [8]byte
		if _, err := io.ReadFull(f.r, h[:]); err != nil {
			return 0, err
		}
		f.left = int64(binary.BigEndian.Uint32(h[4:]))
	}
	n, err := f.r.Read(p[:min(int64(len(p)), f.left)])
	f.left -= int64(n)
	return n, err
}

// demux merges the engine's framed stdout and stderr stream.
func demux(r io.Reader) (string, error) {
	var out strings.Builder
	var h [8]byte
	for {
		if _, err := io.ReadFull(r, h[:]); err == io.EOF {
			return out.String(), nil
		} else if err != nil {
			return out.String(), err
		}
		if _, err := io.CopyN(&out, r, int64(binary.BigEndian.Uint32(h[4:]))); err != nil {
			return out.String(), err
		}
	}
}

// PutTar unpacks a tar stream into a folder of a container that need not run.
func (e *Engine) PutTar(ctx context.Context, name, dir string, tar io.Reader) error {
	res, err := e.raw(ctx, "PUT", "/containers/"+name+"/archive?path="+url.QueryEscape(dir), "application/x-tar", tar)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, err = io.Copy(io.Discard, res.Body)
	return err
}

// GetTar returns a file or folder of a container that need not run.
func (e *Engine) GetTar(ctx context.Context, name, path string) (io.ReadCloser, error) {
	res, err := e.raw(ctx, "GET", "/containers/"+name+"/archive?path="+url.QueryEscape(path), "", nil)
	if err != nil {
		return nil, err
	}
	return res.Body, nil
}

// ReadFile returns one file of a container that need not run.
func (e *Engine) ReadFile(ctx context.Context, name, path string, limit int64) ([]byte, error) {
	b, _, err := e.ReadFileAt(ctx, name, path, limit)
	return b, err
}

// ErrNoFile says that there is a folder, a link or something else instead.
var ErrNoFile = errors.New("this is not a regular file")

// ReadFileAt is ReadFile, and also returns when the file was last written.
func (e *Engine) ReadFileAt(ctx context.Context, name, path string, limit int64) ([]byte, time.Time, error) {
	body, err := e.GetTar(ctx, name, path)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer body.Close()
	tr := tar.NewReader(body)
	h, err := tr.Next()
	if err != nil {
		return nil, time.Time{}, err
	}
	if h.Typeflag != tar.TypeReg {
		return nil, time.Time{}, ErrNoFile
	}
	if h.Size > limit {
		return nil, time.Time{}, fmt.Errorf("%s has %d bytes, more than %d", path, h.Size, limit)
	}
	b, err := io.ReadAll(tr)
	return b, h.ModTime, err
}

// Events blocks while the engine runs, and returns when it goes away.
func (e *Engine) Events(ctx context.Context) error {
	f := url.QueryEscape(`{"type":["daemon"]}`)
	res, err := e.raw(ctx, "GET", "/events?filters="+f, "", nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, err = io.Copy(io.Discard, res.Body)
	return err
}
