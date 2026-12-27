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

// maxPlugin leaves room above the 100 MB that the console allows.
const maxPlugin = 256 << 20

// Routes adds the calls that read or stage files.
func (o *Ops) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/instances/{id}/players", o.forInstance(o.readPlayers))
	mux.HandleFunc("GET /v1/instances/{id}/plugin-files", o.forInstance(o.listPlugins))
	mux.HandleFunc("GET /v1/instances/{id}/config-files", o.forInstance(o.listTexts))
	mux.HandleFunc("GET /v1/instances/{id}/config-files/content", o.forInstance(o.readText))
	mux.HandleFunc("PUT /v1/instances/{id}/config-files/content", o.forInstance(o.stageText))
	mux.HandleFunc("DELETE /v1/instances/{id}/config-files/content", o.forInstance(o.discardText))
	mux.HandleFunc("PUT /v1/plugin-files/{sha256}", o.storePlugin)
	mux.HandleFunc("DELETE /v1/backups/{id}", o.deleteBackup)
	mux.HandleFunc("GET /v1/backups/{id}/content", o.readBackup)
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
	files, err := o.readTexts(r.Context(), i.volume(), []string{"whitelist.json", "ops.json", "banned-players.json"})
	if err != nil {
		return nil, err
	}
	return playerLists(files)
}

func (o *Ops) listPlugins(r *http.Request, i Record) (any, error) {
	res, err := o.files.Do(r.Context(), i.volume(), volume.Request{Op: "jars", Dir: i.Spec.pluginDir()}, nil)
	if err != nil {
		return nil, err
	}
	state, err := o.store.plugins(i.Spec.VolumeName)
	if err != nil {
		return nil, err
	}
	items := []map[string]any{}
	for _, f := range res.Files {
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
	res, err := o.files.Do(r.Context(), i.volume(), volume.Request{Op: "texts", Ext: textTypes, Skip: slices.Concat(notSettings, notEditable)}, nil)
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
		it := item{f.Path, f.Size, f.Modified, []string{"current"}}
		k := kept[f.Path]
		for name, v := range map[string]*string{"waiting": k.Waiting, "previous": k.Previous, "failed": k.Failed} {
			if v != nil {
				it.Versions = append(it.Versions, name)
			}
		}
		slices.Sort(it.Versions)
		items = append(items, it)
	}
	slices.SortFunc(items, func(a, b item) int { return strings.Compare(a.Path, b.Path) })
	return map[string]any{"items": items}, nil
}

func textPath(r *http.Request) (string, error) {
	p := r.URL.Query().Get("path")
	if !volume.Clean(p) || !editable(p) {
		return "", core.Refusef(403, "file_not_allowed", "This file cannot be edited here")
	}
	return p, nil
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
		return hideSecret(f.Text, i.Spec.secret()), nil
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
	path, err := textPath(r)
	if err != nil {
		return nil, err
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
	path, err := textPath(r)
	if err != nil {
		return nil, err
	}
	var in struct {
		BasedOn string `json:"based_on"`
		Content string `json:"content"`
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
	base, err := o.currentText(r.Context(), i, path)
	if err != nil {
		return nil, err
	}
	// Locked by volume, so that no start applies the texts at this moment.
	if _, taken := o.volumes.LoadOrStore(i.Spec.VolumeName, true); taken {
		return nil, core.Refusef(409, "instance_busy", "An operation is changing this instance. Try again when it has finished")
	}
	defer o.volumes.Delete(i.Spec.VolumeName)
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
	k.Waiting, k.Failed = &in.Content, nil
	kept[path] = k
	if err := o.store.setTexts(i.ID, kept); err != nil {
		return nil, err
	}
	return textAnswer(path, "waiting", in.Content), nil
}

func (o *Ops) discardText(r *http.Request, i Record) (any, error) {
	path, err := textPath(r)
	if err != nil {
		return nil, err
	}
	if _, taken := o.volumes.LoadOrStore(i.Spec.VolumeName, true); taken {
		return nil, core.Refusef(409, "instance_busy", "An operation is changing this instance. Try again when it has finished")
	}
	defer o.volumes.Delete(i.Spec.VolumeName)
	kept, err := o.store.texts(i.ID)
	if err != nil {
		return nil, err
	}
	k := kept[path]
	k.Waiting, k.Failed = nil, nil
	kept[path] = k
	return nil, o.store.setTexts(i.ID, kept)
}

func (o *Ops) storePlugin(w http.ResponseWriter, r *http.Request) {
	want := r.PathValue("sha256")
	path := o.pluginPath(want)
	if _, err := os.Stat(path); err == nil {
		now := time.Now()
		os.Chtimes(path, now, now) // it is wanted again, so keep it another day
		w.WriteHeader(204)
		return
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		core.WriteError(w, err)
		return
	}
	defer os.Remove(f.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(r.Body, maxPlugin+1))
	err = errors.Join(err, f.Sync(), f.Close())
	switch {
	case err != nil:
		core.WriteError(w, err)
	case n > maxPlugin:
		core.WriteError(w, core.Refusef(413, "too_large", "The file is larger than %d MB", maxPlugin>>20))
	case hex.EncodeToString(h.Sum(nil)) != want:
		core.WriteError(w, core.Refusef(400, "hash_mismatch", "The content does not match the hash"))
	default:
		if err := os.Rename(f.Name(), path); err != nil {
			core.WriteError(w, err)
			return
		}
		w.WriteHeader(204)
	}
}
