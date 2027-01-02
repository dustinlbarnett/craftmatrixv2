package ops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/ops/volume"
)

const (
	maxPlugin = 256 << 20 // leaves room above the 100 MB that the console allows
	maxPack   = 2 << 30   // the settings and other files of a modpack
)

// Routes adds the calls that read or stage files.
func (o *Ops) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/instances/{id}/players", o.forInstance(o.readPlayers))
	mux.HandleFunc("GET /v1/instances/{id}/online-players", o.forInstance(o.listOnline))
	mux.HandleFunc("POST /v1/instances/{id}/kick", o.forInstance(o.kickPlayer))
	mux.HandleFunc("POST /v1/instances/{id}/command", o.forInstance(o.runCommand))
	mux.HandleFunc("GET /v1/instances/{id}/plugin-files", o.forInstance(o.listPlugins))
	mux.HandleFunc("GET /v1/instances/{id}/map", o.forInstance(o.readMap))
	mux.HandleFunc("GET /v1/instances/{id}/map/tile", o.readMapTile)
	mux.HandleFunc("GET /v1/instances/{id}/config-files", o.forInstance(o.listTexts))
	mux.HandleFunc("GET /v1/instances/{id}/config-files/content", o.forInstance(o.readText))
	mux.HandleFunc("PUT /v1/instances/{id}/config-files/content", o.forInstance(o.stageText))
	mux.HandleFunc("DELETE /v1/instances/{id}/config-files/content", o.forInstance(o.discardText))
	mux.HandleFunc("GET /v1/instances/{id}/files", o.forInstance(o.listFiles))
	mux.HandleFunc("POST /v1/instances/{id}/files", o.forInstance(o.changeFiles))
	mux.HandleFunc("POST /v1/instances/{id}/files/unzip", o.forInstance(o.unzipFile))
	mux.HandleFunc("GET /v1/instances/{id}/files/content", o.downloadFile)
	mux.HandleFunc("PUT /v1/instances/{id}/files/content", o.forInstance(o.uploadFile))
	mux.HandleFunc("GET /v1/instances/{id}/addons", o.forBedrock(o.listAddons))
	mux.HandleFunc("POST /v1/instances/{id}/addons", o.forBedrock(o.addAddon))
	mux.HandleFunc("PUT /v1/instances/{id}/addons/{addon}", o.forBedrock(o.switchAddon))
	mux.HandleFunc("DELETE /v1/instances/{id}/addons/{addon}", o.forBedrock(o.removeAddon))
	mux.HandleFunc("POST /v1/instances/{id}/beta-apis", o.forBedrock(o.turnOnBetaAPIs))
	mux.HandleFunc("PUT /v1/plugin-files/{sha256}", o.storeFile(maxPlugin))
	mux.HandleFunc("PUT /v1/pack-files/{sha256}", o.storeFile(maxPack))
	mux.HandleFunc("PUT /v1/addon-files/{sha256}", o.storeAddon)
	mux.HandleFunc("DELETE /v1/backups/{id}", o.deleteBackup)
	mux.HandleFunc("GET /v1/backups/{id}", backupRequest(o.getBackup))
	mux.HandleFunc("PUT /v1/backups/{id}", backupRequest(o.receiveBackup))
	mux.HandleFunc("GET /v1/backups/{id}/content", o.readBackup)
	mux.HandleFunc("GET /v1/backups/{id}/files", backupRequest(o.listBackup))
	mux.HandleFunc("PATCH /v1/backups/{id}/content", backupRequest(o.writeBackupChunk))
}

// forInstance answers 200 with what f returns, or 204 for nil.
func (o *Ops) forInstance(f func(r *http.Request, i Record) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		i, ok := o.store.get(r.PathValue("id"))
		if !ok || i.Deploying {
			core.WriteError(w, core.Refusef(404, "not_found", "This agent does not manage that instance"))
			return
		}
		v, err := f(r, i)
		switch {
		case err != nil:
			core.WriteError(w, err)
		case v == nil:
			w.WriteHeader(204)
		default:
			core.WriteJSON(w, 200, v)
		}
	}
}

func (o *Ops) readPlayers(r *http.Request, i Record) (any, error) {
	if i.Spec.proxy() {
		return nil, core.Refusef(400, "invalid_request", "A proxy has no player lists")
	}
	if i.Spec.bedrock() {
		return o.bedrockPlayers(r.Context(), i)
	}
	files, err := o.readTexts(r.Context(), i.volume(), []string{"whitelist.json", "ops.json", "banned-players.json"})
	if err != nil {
		return nil, err
	}
	return playerLists(files)
}

func (o *Ops) listPlugins(r *http.Request, i Record) (any, error) {
	if i.Spec.bedrock() {
		return nil, errNoPlugins
	}
	files, err := o.jars(r.Context(), i)
	if err != nil {
		return nil, err
	}
	state, err := o.store.plugins(i.Spec.VolumeName)
	if err != nil {
		return nil, err
	}
	items := []map[string]any{}
	for _, f := range files {
		managed := slices.ContainsFunc(state.Files, func(p PluginFile) bool { return p.onDisk() == f.Path })
		name := f.Path
		if managed {
			name = strings.TrimSuffix(name, ".disabled") // the name the control plane knows
		}
		items = append(items, map[string]any{"file_name": name, "managed": managed})
	}
	return map[string]any{"items": items}, nil
}

func (o *Ops) listTexts(r *http.Request, i Record) (any, error) {
	skip := slices.Concat(notSettings, notEditable)
	if i.Spec.bedrock() {
		skip = append(skip, bedrockFolders...)
	}
	if state, err := o.store.plugins(i.Spec.VolumeName); err == nil && mapPlugin(state.Files) {
		skip = append(skip, i.Spec.mapSettings())
	}
	res, err := o.files.Do(r.Context(), i.volume(), volume.Request{Op: "texts", Ext: textTypes, Skip: skip}, nil)
	if err != nil {
		return nil, err
	}
	kept, err := o.store.texts(i.ID)
	if err != nil {
		return nil, err
	}
	type item struct {
		Path     string    `json:"path"`
		Size     int64     `json:"size_bytes"`
		Modified time.Time `json:"modified_at"`
		Versions []string  `json:"versions"`
	}
	items := []item{}
	for _, f := range res.Files {
		if !editable(f.Path) {
			continue
		}
		items = append(items, item{f.Path, f.Size, f.Modified, append([]string{"current"}, kept[f.Path].versions()...)})
	}
	slices.SortFunc(items, func(a, b item) int { return strings.Compare(a.Path, b.Path) })
	return map[string]any{"items": items}, nil
}

// textPath returns the path of a request and what may be done with it.
func (o *Ops) textPath(r *http.Request, i Record) (string, string, error) {
	p := r.URL.Query().Get("path")
	if !volume.Clean(p) {
		return "", "", notAllowed("This is not a path inside the server's data")
	}
	allowed, err := o.rules(i)
	return p, allowed.of(p).access, err
}

// textToChange is textPath for a request that changes a text.
func (o *Ops) textToChange(r *http.Request, i Record) (p, access string, err error) {
	p, access, err = o.textPath(r, i)
	if err == nil && access != accessFull && access != accessEdit {
		err = notAllowed("%s is managed by the platform", p)
	}
	return p, access, err
}

func textAnswer(path, version, text string) map[string]any {
	return map[string]any{"path": path, "version": version, "content": text, "sha256": sum(text)}
}

func sum(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:])
}

// currentText reads a file from the volume, with the secret hidden.
func (o *Ops) currentText(ctx context.Context, i Record, path string) (string, error) {
	res, err := o.files.Do(ctx, i.volume(), volume.Request{Op: "read", Paths: []string{path}}, nil)
	if err != nil {
		return "", err
	}
	switch f := res.Files[0]; f.Problem {
	case "":
		return hide(i, path, f.Text), nil
	case "missing":
		return "", core.Refusef(404, "not_found", "There is no file %s", path)
	case "large":
		return "", core.Refusef(413, "too_large", "The file is larger than 1 MB")
	case "link":
		return "", core.Refusef(403, "file_not_allowed", "The path contains a link")
	default:
		return "", core.Refusef(403, "file_not_allowed", "This is not a text file")
	}
}

func (o *Ops) readText(r *http.Request, i Record) (any, error) {
	path, access, err := o.textPath(r, i)
	if err != nil {
		return nil, err
	}
	if access == accessNone {
		return nil, notAllowed("This file holds a secret and stays on the host")
	}
	version := r.URL.Query().Get("version")
	if version == "" || version == "current" {
		text, err := o.currentText(r.Context(), i, path)
		return textAnswer(path, "current", text), err
	}
	kept, err := o.store.texts(i.ID)
	if err != nil {
		return nil, err
	}
	k := kept[path]
	if text := map[string]*string{"waiting": k.Waiting, "previous": k.Previous, "failed": k.Failed}[version]; text != nil {
		return textAnswer(path, version, *text), nil
	}
	return nil, core.Refusef(404, "not_found", "There is no such version of %s", path)
}

func (o *Ops) stageText(r *http.Request, i Record) (any, error) {
	path, access, err := o.textToChange(r, i)
	if err != nil {
		return nil, err
	}
	var in struct {
		BasedOn string `json:"based_on"`
		Content string `json:"content"`
		When    string `json:"when"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return nil, core.Refusef(400, "invalid_request", "%v", err)
	}
	if len(in.Content) > volume.MaxText {
		return nil, core.Refusef(413, "too_large", "The text is larger than 1 MB")
	}
	if !utf8.ValidString(in.Content) || strings.ContainsRune(in.Content, 0) {
		return nil, core.Refusef(400, "invalid_request", "The text contains characters that a settings file cannot have")
	}
	if in.When == "now" && access != accessFull {
		return nil, notAllowed("%s can only change at the next restart", path)
	}
	// Locked by volume, so that no start applies the texts at this moment.
	unlock, err := o.lockFiles(r.Context(), i)
	if err != nil {
		return nil, err
	}
	defer unlock()
	current, err := o.currentText(r.Context(), i, path)
	if err != nil {
		return nil, err
	}
	base := current
	kept, err := o.store.texts(i.ID)
	if err != nil {
		return nil, err
	}
	k := kept[path]
	if k.Waiting != nil {
		base = *k.Waiting
	}
	if in.BasedOn != sum(base) {
		return nil, core.Refusef(409, "stale_file", "The file has changed since it was opened")
	}
	if in.When == "now" {
		ctx := context.WithoutCancel(r.Context()) // it has a time limit of its own
		text := putSecret(in.Content, i.Spec.secret())
		if err := o.applyEdits(ctx, i.volume(), []edit{{path, &text}}); err != nil {
			return nil, err
		}
		kept[path] = texts{Previous: &current}
		return textAnswer(path, "current", in.Content), o.store.setTexts(i.ID, kept)
	}
	k.Waiting, k.Failed = &in.Content, nil
	kept[path] = k
	if err := o.store.setTexts(i.ID, kept); err != nil {
		return nil, err
	}
	return textAnswer(path, "waiting", in.Content), nil
}

func (o *Ops) discardText(r *http.Request, i Record) (any, error) {
	path, _, err := o.textToChange(r, i)
	if err != nil {
		return nil, err
	}
	unlock, err := o.lockFiles(r.Context(), i)
	if err != nil {
		return nil, err
	}
	defer unlock()
	kept, err := o.store.texts(i.ID)
	if err != nil {
		return nil, err
	}
	k := kept[path]
	k.Waiting, k.Failed = nil, nil
	kept[path] = k
	return nil, o.store.setTexts(i.ID, kept)
}

// storeFile keeps a file under its hash until an operation uses it.
func (o *Ops) storeFile(most int64) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { o.receive(w, r, most) }
}

func (o *Ops) receive(w http.ResponseWriter, r *http.Request, most int64) {
	want := r.PathValue("sha256")
	path := o.pluginPath(want)
	if _, err := os.Stat(path); err == nil {
		now := time.Now()
		os.Chtimes(path, now, now) // it is wanted again, so keep it another day
		w.WriteHeader(204)
		return
	}
	if err := o.keepFile(r.Body, want, most); err != nil {
		core.WriteError(w, err)
		return
	}
	w.WriteHeader(204)
}

// keepFile stores a file under its hash, or refuses it.
func (o *Ops) keepFile(in io.Reader, want string, most int64) error {
	path := o.pluginPath(want)
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(in, most+1))
	err = errors.Join(err, f.Sync(), f.Close())
	switch {
	case err != nil:
		return err
	case n > most:
		return core.Refusef(413, "too_large", "The file is larger than %d MB", most>>20)
	case hex.EncodeToString(h.Sum(nil)) != want:
		return core.Refusef(400, "hash_mismatch", "The content does not match the hash")
	}
	return os.Rename(f.Name(), path)
}
