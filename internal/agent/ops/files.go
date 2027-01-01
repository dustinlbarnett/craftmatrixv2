package ops

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/ops/volume"
)

const (
	// keepFree stays free on the disk, because log capture pauses below 2 GB.
	keepFree = 2 << 30
	// lockWait is how long an operation waits for a change to files, and
	// changeTime how long such a change may take.
	lockWait   = 30 * time.Second
	changeTime = 10 * time.Minute
)

// What may be done with a file. See FileAccess in the contract.
const (
	accessFull = "full"
	accessEdit = "edit"
	accessRead = "read"
	accessNone = "none"
)

// rule is the access to one file that the platform manages.
type rule struct {
	access string
	by     string
}

// rules holds the managed files of one instance, by path. A path that ends with
// a slash is a folder with everything in it.
type rules map[string]rule

func (o *Ops) rules(i Record) (rules, error) {
	out := rules{
		secretFile:            {accessNone, "platform"},
		".rcon-cli.env":       {accessNone, "platform"},
		".rcon-cli.yaml":      {accessNone, "platform"},
		"server.properties":   {accessRead, "settings"},
		velocityFile:          {accessRead, "proxy"},
		"eula.txt":            {accessRead, "platform"},
		"whitelist.json":      {accessRead, "players"},
		"ops.json":            {accessRead, "players"},
		"banned-players.json": {accessRead, "players"},
		"banned-ips.json":     {accessRead, "players"},
	}
	if i.Spec.ForwardingSecret != nil && !i.Spec.proxy() {
		// Without this file, the server would no longer check who joins.
		for _, p := range managedFiles(i.Spec) {
			out[p] = rule{accessEdit, "proxy"}
		}
	}
	if i.Spec.bedrock() {
		for _, p := range []string{allowlistFile, permissionsFile} {
			out[p] = rule{accessRead, "players"}
		}
	}
	state, err := o.store.plugins(i.Spec.VolumeName)
	if err != nil {
		return nil, err
	}
	if mapPlugin(state.Files) {
		out[i.Spec.mapSettings()+"/"] = rule{accessRead, "platform"}
	}
	for _, f := range state.Files {
		out[path.Join(i.Spec.pluginDir(), f.onDisk())] = rule{accessRead, "plugins"}
	}
	return out, nil
}

func (r rules) of(p string) rule {
	if x, ok := r[p]; ok {
		return x
	}
	for name, x := range r {
		if strings.HasSuffix(name, "/") && strings.HasPrefix(p+"/", name) {
			return x
		}
	}
	if volume.Aside(p) { // these can hold copies of any other file
		return rule{accessNone, "platform"}
	}
	if strings.HasPrefix(p, ".") { // the image's own notes, in the top folder
		return rule{accessRead, "platform"}
	}
	return rule{access: accessFull}
}

// free refuses a path that may not be created, replaced, moved or deleted.
func (r rules) free(p string) error {
	if !volume.Clean(p) {
		return notAllowed("This is not a path inside the server's data")
	}
	if r.of(p).access != accessFull {
		return notAllowed("%s is managed by the platform", p)
	}
	return nil
}

// movable also refuses a folder that holds a managed file.
func (r rules) movable(p string, files map[string]bool) error {
	if err := r.free(p); err != nil {
		return err
	}
	for name := range r {
		if strings.HasPrefix(name, p+"/") && files[name] {
			return notAllowed("%s is managed by the platform, so its folder has to stay", name)
		}
	}
	return nil
}

func notAllowed(format string, a ...any) error {
	return core.Refusef(403, "file_not_allowed", format, a...)
}

// refusal turns what the volume tool refuses into an answer.
func refusal(err error) error {
	r := (*volume.Refusal)(nil)
	if !errors.As(err, &r) {
		return err
	}
	switch r.Code {
	case "missing":
		return core.Refusef(404, "not_found", "%s", r.Message)
	case "exists":
		return core.Refusef(409, "file_exists", "%s", r.Message)
	case "invalid":
		return core.Refusef(409, "archive_invalid", "%s", r.Message)
	case "full":
		return core.Refusef(507, "not_enough_disk", "%s", r.Message)
	}
	return notAllowed("%s", r.Message)
}

// lock keeps everything else from changing a volume. It waits for a moment if
// something else does. The caller must call the function it returns.
func (o *Ops) lock(ctx context.Context, name string, wait time.Duration) (unlock func(), ok bool) {
	for end := time.Now().Add(wait); ; {
		if _, taken := o.volumes.LoadOrStore(name, true); !taken {
			return func() { o.volumes.Delete(name) }, true
		}
		if time.Now().After(end) {
			return nil, false
		}
		select {
		case <-ctx.Done():
			return nil, false
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (o *Ops) lockFiles(ctx context.Context, i Record) (func(), error) {
	unlock, ok := o.lock(ctx, i.Spec.VolumeName, 0)
	if !ok {
		return nil, core.Refusef(409, "instance_busy", "An operation is changing this instance. Try again when it has finished")
	}
	// Undoing a restore replaces all files, and with them any change made now.
	// A new world is the same for the files of the world.
	_, checking := o.recovering.Load(i.ID)
	if now, _ := o.store.get(i.ID); checking || now.Trial != nil && now.Trial.replaces() {
		unlock()
		return nil, core.Refusef(409, "instance_busy", "The files from before an interrupted change are not back yet. Try again in a moment, or restart the server")
	}
	return unlock, nil
}

func (o *Ops) listFiles(r *http.Request, i Record) (any, error) {
	dir := r.URL.Query().Get("path")
	res, err := o.files.Do(r.Context(), i.volume(), volume.Request{Op: "list", Dir: dir}, nil)
	if err != nil {
		return nil, refusal(err)
	}
	allowed, err := o.rules(i)
	if err != nil {
		return nil, err
	}
	kept, err := o.store.texts(i.ID)
	if err != nil {
		return nil, err
	}
	type entry struct {
		Name      string    `json:"name"`
		Type      string    `json:"type"`
		Size      *int64    `json:"size_bytes"`
		Modified  time.Time `json:"modified_at"`
		Access    string    `json:"access"`
		ManagedBy *string   `json:"managed_by"`
		Versions  []string  `json:"versions"`
	}
	items := []entry{}
	for _, f := range res.Files {
		x := allowed.of(f.Path)
		e := entry{Name: path.Base(f.Path), Type: f.Kind, Modified: f.Modified, Access: x.access, Versions: kept[f.Path].versions()}
		if x.by != "" {
			e.ManagedBy = &x.by
		}
		if f.Kind == "file" {
			e.Size = &f.Size
		}
		items = append(items, e)
	}
	return map[string]any{"path": dir, "items": items, "truncated": res.Truncated}, nil
}

func (o *Ops) changeFiles(r *http.Request, i Record) (any, error) {
	var in struct{ Changes []volume.Change }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return nil, core.Refusef(400, "invalid_request", "%v", err)
	}
	unlock, err := o.lockFiles(r.Context(), i)
	if err != nil {
		return nil, err
	}
	defer unlock()
	allowed, err := o.rules(i)
	if err != nil {
		return nil, err
	}
	// Half a change would be worse than one that nobody waits for any more.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), changeTime)
	defer cancel()
	there, err := o.present(ctx, i, allowed)
	if err != nil {
		return nil, err
	}
	for _, c := range in.Changes {
		err := allowed.free(c.Path)
		if c.Action != "create_folder" {
			err = allowed.movable(c.Path, there)
		}
		if err == nil && c.Action == "move" {
			err = allowed.free(c.To)
		}
		switch {
		case err != nil:
			return nil, err
		case (c.Action == "move") != (c.To != ""):
			return nil, core.Refusef(400, "invalid_request", "Only a move needs a new path")
		case c.Action == "move" && (c.To == c.Path || strings.HasPrefix(c.To, c.Path+"/")):
			return nil, core.Refusef(400, "invalid_request", "%s cannot be moved into itself", c.Path)
		}
	}
	res, err := o.files.Do(ctx, i.volume(), volume.Request{Op: "change", Changes: in.Changes}, nil)
	for _, c := range in.Changes[:res.Done] {
		if err := o.follow(i.ID, c); err != nil {
			return nil, err
		}
	}
	return nil, refusal(err)
}

// present returns which of the managed files exist.
func (o *Ops) present(ctx context.Context, i Record, r rules) (map[string]bool, error) {
	req := volume.Request{Op: "stat"}
	for p := range r {
		if strings.Contains(p, "/") {
			req.Paths = append(req.Paths, p)
		}
	}
	out := map[string]bool{}
	if len(req.Paths) == 0 {
		return out, nil
	}
	res, err := o.files.Do(ctx, i.volume(), req, nil)
	for _, f := range res.Files {
		out[f.Path] = f.Problem != "missing"
	}
	return out, err
}

// follow keeps the versions of a text together with its file.
func (o *Ops) follow(id string, c volume.Change) error {
	if c.Action == "create_folder" {
		return nil
	}
	kept, err := o.store.texts(id)
	if err != nil {
		return err
	}
	changed := false
	for p, t := range kept {
		rest, inside := strings.CutPrefix(p, c.Path+"/")
		if p != c.Path && !inside {
			continue
		}
		changed = true
		delete(kept, p)
		if c.Action == "move" {
			kept[path.Join(c.To, rest)] = t
			if p == c.Path {
				delete(kept, path.Join(c.To, rest))
				kept[c.To] = t
			}
		}
	}
	if !changed {
		return nil
	}
	return o.store.setTexts(id, kept)
}

func (o *Ops) uploadFile(r *http.Request, i Record) (any, error) {
	q := r.URL.Query()
	p, replace := q.Get("path"), q.Get("replace") == "true"
	size, err := strconv.ParseInt(q.Get("size_bytes"), 10, 64)
	if err != nil {
		return nil, core.Refusef(400, "invalid_request", "size_bytes is not a number")
	}
	allowed, err := o.rules(i)
	if err != nil {
		return nil, err
	}
	if err := allowed.free(p); err != nil {
		return nil, err
	}
	if info, err := o.engineInfo(r.Context()); err == nil && size > volume.MaxText {
		if _, free, err := core.DiskSpace(info.DataDir, o.StateDir); err == nil && size > free<<20-keepFree {
			return nil, core.Refusef(507, "not_enough_disk", "The host does not have enough free disk space for this file")
		}
	}
	body := io.Reader(r.Body)
	if size <= volume.MaxText {
		// A file that was downloaded before can have the marker in it.
		b, err := io.ReadAll(io.LimitReader(body, size+1))
		if err != nil {
			return nil, err
		}
		if int64(len(b)) != size {
			return nil, errLength
		}
		if secret := i.Spec.secret(); secret != "" && utf8.Valid(b) {
			b = []byte(putSecret(string(b), secret))
		}
		body, size = bytes.NewReader(b), int64(len(b))
	}
	from, err := o.files.Send(r.Context(), i.volume(), body, size)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, errLength
	} else if err != nil {
		return nil, err
	}
	if n, _ := r.Body.Read(make([]byte, 1)); n > 0 {
		o.files.Discard(i.volume(), from)
		return nil, errLength
	}
	unlock, err := o.lockFiles(r.Context(), i)
	if err != nil {
		o.files.Discard(i.volume(), from)
		return nil, err
	}
	defer unlock()
	// The upload may have taken long, and the platform may manage the file by now.
	if allowed, err = o.rules(i); err == nil {
		err = allowed.free(p)
	}
	if err != nil {
		o.files.Discard(i.volume(), from)
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), changeTime)
	defer cancel()
	if _, err := o.files.Do(ctx, i.volume(), volume.Request{Op: "place", From: from, Paths: []string{p}, Replace: replace}, nil); err != nil {
		return nil, refusal(err)
	}
	return nil, o.follow(i.ID, volume.Change{Action: "delete", Path: p})
}

// unzipFile unpacks an archive into a new folder. It works beside the files in
// use, so that operations only have to wait while the folder gets its name.
func (o *Ops) unzipFile(r *http.Request, i Record) (any, error) {
	var in struct{ Path, To string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return nil, core.Refusef(400, "invalid_request", "%v", err)
	}
	check := func() error {
		allowed, err := o.rules(i)
		if err != nil {
			return err
		}
		if !volume.Clean(in.Path) {
			return notAllowed("This is not a path inside the server's data")
		}
		if allowed.of(in.Path).access == accessNone {
			return notAllowed("This file holds a secret and stays on the host")
		}
		if err := allowed.free(in.To); err != nil {
			return err
		}
		for name := range allowed {
			if strings.HasPrefix(name, in.To+"/") {
				return notAllowed("%s is for files that are managed by the platform. Choose another name", in.To)
			}
		}
		return nil
	}
	if err := check(); err != nil {
		return nil, err
	}
	// Look first, so that nobody waits for a large archive only to be refused.
	unlock, err := o.lockFiles(r.Context(), i)
	if err != nil {
		return nil, err
	}
	unlock()
	// It goes on if the person leaves the page.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), changeTime)
	defer cancel()
	from, err := o.files.Unzip(ctx, i.volume(), in.Path, in.To, keepFree)
	if ctx.Err() != nil {
		return nil, core.Refusef(409, "archive_invalid", "Unzipping took longer than %d minutes, so it was stopped", int(changeTime.Minutes()))
	} else if err != nil {
		return nil, refusal(err)
	}
	if unlock, err = o.lockFiles(ctx, i); err != nil {
		o.files.Discard(i.volume(), from)
		return nil, err
	}
	defer unlock()
	if err := check(); err != nil { // the platform may manage the name by now
		o.files.Discard(i.volume(), from)
		return nil, err
	}
	_, err = o.files.Do(ctx, i.volume(), volume.Request{Op: "place", From: from, Paths: []string{in.To}}, nil)
	return nil, refusal(err)
}

var errLength = core.Refusef(400, "invalid_request", "The file does not have the announced length")

// rconLine holds a password that the image chooses at each start.
var rconLine = regexp.MustCompile(`(?m)^(\s*rcon\.password\s*[=:]).*$`)

// hide removes what must not leave the host from a text.
func hide(i Record, p, text string) string {
	if p == "server.properties" {
		text = rconLine.ReplaceAllString(text, "${1}"+secretMarker)
	}
	return hideSecret(text, i.Spec.secret())
}

// packed are files that do not get smaller in a .zip file.
var packed = map[string]bool{".jar": true, ".zip": true, ".gz": true, ".mca": true, ".png": true, ".jpg": true, ".ogg": true, ".7z": true, ".rar": true, ".xz": true}

func (o *Ops) downloadFile(w http.ResponseWriter, r *http.Request) {
	i, ok := o.store.get(r.PathValue("id"))
	if !ok || i.Deploying {
		core.WriteError(w, core.Refusef(404, "not_found", "This agent does not manage that instance"))
		return
	}
	in, allowed, isFolder, err := o.open(r, i)
	if err != nil {
		core.WriteError(w, err)
		return
	}
	defer in.Close()
	p, started := r.URL.Query().Get("path"), false
	if isFolder {
		w.Header().Set("Content-Type", "application/zip")
		started, err = true, writeZip(w, tar.NewReader(in), i, allowed, p)
	} else {
		started, err = writeFile(w, tar.NewReader(in), i, p)
	}
	switch {
	case err == nil:
	case started:
		// Without its end, the other side sees that the file is not complete.
		panic(http.ErrAbortHandler)
	default:
		core.WriteError(w, err)
	}
}

func (o *Ops) open(r *http.Request, i Record) (in io.ReadCloser, allowed rules, isFolder bool, err error) {
	if allowed, err = o.rules(i); err != nil {
		return nil, nil, false, err
	}
	p := r.URL.Query().Get("path")
	if p != "" {
		if !volume.Clean(p) {
			return nil, nil, false, notAllowed("This is not a path inside the server's data")
		}
		if allowed.of(p).access == accessNone {
			return nil, nil, false, notAllowed("This file holds a secret and stays on the host")
		}
		res, err := o.files.Do(r.Context(), i.volume(), volume.Request{Op: "stat", Paths: []string{p}}, nil)
		if err != nil {
			return nil, nil, false, err
		}
		switch f := res.Files[0]; {
		case f.Problem == "link" || f.Kind == "link":
			return nil, nil, false, notAllowed("The path contains a link")
		case f.Problem != "" || f.Kind == "other":
			return nil, nil, false, core.Refusef(404, "not_found", "There is no file %s", p)
		default:
			isFolder = f.Kind == "folder"
		}
	}
	in, err = o.files.Open(r.Context(), i.volume(), p)
	return in, allowed, isFolder || p == "", err
}

// writeFile sends the only file in a tar stream.
func writeFile(w http.ResponseWriter, in *tar.Reader, i Record, p string) (started bool, err error) {
	h, err := in.Next()
	if err != nil {
		return false, err
	}
	if h.Typeflag != tar.TypeReg {
		return false, core.Refusef(404, "not_found", "There is no file %s", p)
	}
	body, size, err := content(in, h.Size, i, p)
	if err != nil {
		return false, err
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	_, err = io.Copy(w, body)
	return true, err
}

// content returns a file without its secrets.
func content(in io.Reader, size int64, i Record, p string) (io.Reader, int64, error) {
	if size > volume.MaxText {
		return in, size, nil
	}
	b, err := io.ReadAll(in)
	if err != nil {
		return nil, 0, err
	}
	if utf8.Valid(b) {
		b = []byte(hide(i, p, string(b)))
	}
	return bytes.NewReader(b), int64(len(b)), nil
}

// writeZip turns a tar stream of the folder p into a .zip file.
func writeZip(w io.Writer, in *tar.Reader, i Record, allowed rules, p string) error {
	out := zip.NewWriter(w)
	for {
		h, err := in.Next()
		if err == io.EOF {
			return out.Close()
		} else if err != nil {
			return err
		}
		// The first part is the name of the folder, or of the volume.
		_, rest, _ := strings.Cut(strings.TrimPrefix(path.Clean(h.Name), "/"), "/")
		full := path.Join(p, rest)
		if rest == "" || allowed.of(full).access == accessNone {
			continue
		}
		head := &zip.FileHeader{Name: path.Join(path.Base(p), rest), Modified: h.ModTime, Method: zip.Deflate}
		switch {
		case h.Typeflag == tar.TypeDir:
			head.Name, head.Method = head.Name+"/", zip.Store
			if _, err := out.CreateHeader(head); err != nil {
				return err
			}
			continue
		case h.Typeflag != tar.TypeReg:
			continue
		case packed[strings.ToLower(path.Ext(rest))]:
			head.Method = zip.Store
		}
		body, _, err := content(in, h.Size, i, full)
		if err != nil {
			return err
		}
		to, err := out.CreateHeader(head)
		if err != nil {
			return err
		}
		if _, err := io.Copy(to, body); err != nil {
			return fmt.Errorf("%s: %w", full, err)
		}
	}
}
