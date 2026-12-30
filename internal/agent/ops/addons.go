package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/ops/addon"
	"craftmatrix/internal/agent/ops/volume"
)

// Add-ons are packs in the folder of the world, which is why a backup has them
// and a world keeps them. The server reads which ones are on when it starts.
// So the agent changes the files at once, and never touches a folder that the
// running server may use: a new version gets a folder of its own, and folders
// that are no longer needed are deleted before the next start.

const (
	maxAddon = 1 << 30 // the control plane has the same limit
	// addonsFile records which packs came together. The server ignores it.
	addonsFile = "craftmatrix-addons.json"
	levelFile  = "level.dat"
	// betaAPIs is the name of the experiment `Beta APIs` in a world.
	betaAPIs = "gametest"
)

// packFolders and packLists say where a world has its packs and which are on.
var (
	packFolders = map[string]string{addon.Behavior: "behavior_packs", addon.Resource: "resource_packs"}
	packLists   = map[string]string{addon.Behavior: "world_behavior_packs.json", addon.Resource: "world_resource_packs.json"}
	packKinds   = []string{addon.Behavior, addon.Resource}
)

// addonRecord is the content of addonsFile.
type addonRecord struct {
	Addons []addonFile `json:"addons"`
	// Unused are folders to delete before the next start, by path in the world.
	Unused []string `json:"unused,omitempty"`
	// BetaAPIs is set until the experiment is on, which needs a stopped server.
	BetaAPIs bool      `json:"beta_apis,omitempty"`
	Changed  time.Time `json:"changed_at"`
}

type addonFile struct {
	ID    string   `json:"id"`
	File  string   `json:"file_name"`
	Packs []string `json:"packs"` // ids
}

// worldPack is a pack in a folder of the world.
type worldPack struct {
	addon.Manifest
	folder string
}

// packEntry is a line in one of packLists. The server also accepts others.
type packEntry struct {
	ID      string          `json:"pack_id"`
	Version json.RawMessage `json:"version"`
}

// world is everything that is known about the add-ons of a server.
type world struct {
	record addonRecord
	packs  []worldPack
	lists  map[string][]json.RawMessage // by kind
	beta   bool
}

func (o *Ops) readWorld(ctx context.Context, r Record) (*world, error) {
	const manifest, lang = "manifest.json", "texts/en_US.lang"
	res, err := o.files.Do(ctx, r.volume(), volume.Request{Op: "packs", Dir: bedrockWorld,
		Paths: []string{addonsFile, packLists[addon.Behavior], packLists[addon.Resource]},
		Names: []string{manifest, lang}, Folders: []string{packFolders[addon.Behavior], packFolders[addon.Resource]}, File: levelFile}, nil)
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	for _, f := range res.Files {
		files[strings.TrimPrefix(f.Path, bedrockWorld+"/")] = f.Text
	}
	return parseWorld(files, slices.Contains(res.Names, betaAPIs))
}

func parseWorld(files map[string]string, beta bool) (*world, error) {
	w := &world{lists: map[string][]json.RawMessage{}, beta: beta}
	if text := files[addonsFile]; text != "" {
		if err := json.Unmarshal([]byte(text), &w.record); err != nil {
			return nil, core.Refusef(409, "file_not_allowed", "%s/%s is damaged. Delete it in the file manager. The add-ons themselves stay", bedrockWorld, addonsFile)
		}
	}
	for _, kind := range packKinds {
		if text := files[packLists[kind]]; strings.TrimSpace(text) != "" {
			var list []json.RawMessage
			if err := json.Unmarshal([]byte(text), &list); err != nil {
				return nil, core.Refusef(409, "file_not_allowed", "%s/%s is damaged. Repair or delete it in the file manager", bedrockWorld, packLists[kind])
			}
			w.lists[kind] = list
		}
	}
	for name, text := range files {
		folder, base := path.Split(name)
		folder = strings.TrimSuffix(folder, "/")
		if base != "manifest.json" || slices.Contains(w.record.Unused, folder) {
			continue
		}
		m, err := addon.ReadManifest([]byte(text), files[folder+"/texts/en_US.lang"])
		if err != nil || path.Dir(folder) != packFolders[m.Kind] {
			continue // the server cannot load it either
		}
		w.packs = append(w.packs, worldPack{m, folder})
	}
	slices.SortFunc(w.packs, func(a, b worldPack) int { return strings.Compare(a.folder, b.folder) })
	return w, nil
}

// pack returns the pack with an id, or nil.
func (w *world) pack(id string) *worldPack {
	if at := slices.IndexFunc(w.packs, func(p worldPack) bool { return p.ID == id }); at >= 0 {
		return &w.packs[at]
	}
	return nil
}

func (w *world) on(p *worldPack) bool {
	return slices.ContainsFunc(w.lists[p.Kind], func(raw json.RawMessage) bool { return entryID(raw) == p.ID })
}

func entryID(raw json.RawMessage) string {
	var e packEntry
	_ = json.Unmarshal(raw, &e)
	return strings.ToLower(e.ID)
}

// turn puts a pack into the server's list or takes it out. Packs in front of
// others win where both change the same thing, so a new one goes last.
func (w *world) turn(p *worldPack, on bool) {
	entry, _ := json.Marshal(packEntry{p.ID, p.Version})
	list := w.lists[p.Kind]
	same := func(raw json.RawMessage) bool { return entryID(raw) == p.ID }
	at := slices.IndexFunc(list, same)
	switch {
	case !on:
		list = slices.DeleteFunc(list, same)
	case at < 0:
		list = append(list, entry)
	default:
		list[at] = entry
	}
	w.lists[p.Kind] = list
}

// groups returns the add-ons, and each pack that did not come with one, such
// as those from the file manager, as an add-on of its own.
func (w *world) groups() (out []addonFile) {
	grouped := map[string]bool{}
	for _, a := range w.record.Addons {
		a.Packs = slices.DeleteFunc(slices.Clone(a.Packs), func(id string) bool { return w.pack(id) == nil })
		for _, id := range a.Packs {
			grouped[id] = true
		}
		if len(a.Packs) > 0 {
			out = append(out, a)
		}
	}
	for _, p := range w.packs {
		if !grouped[p.ID] {
			grouped[p.ID] = true
			out = append(out, addonFile{ID: p.ID, Packs: []string{p.ID}})
		}
	}
	return out
}

// add takes over the packs of a new file. It returns where each belongs.
func (w *world) add(a *addon.Addon, fileName string, now time.Time) (place func(addon.Pack) string, id string) {
	folders, replaced, on := map[string]string{}, false, false
	next := addonFile{ID: a.Packs[0].ID, File: fileName}
	for _, p := range a.Packs {
		folder := fmt.Sprintf("%s/%s-%x", packFolders[p.Kind], p.ID[:8], now.UnixMilli())
		for used := folder; slices.Contains(mapValues(folders), folder); { // two ids that begin the same
			folder = fmt.Sprintf("%s-%d", used, len(folders))
		}
		folders[p.ID] = folder
		next.Packs = append(next.Packs, p.ID)
		for old := w.pack(p.ID); old != nil; old = w.pack(p.ID) {
			replaced, on = true, on || w.on(old)
			w.turn(old, false)
			w.drop(old)
		}
	}
	for _, p := range a.Packs {
		w.packs = append(w.packs, worldPack{p.Manifest, folders[p.ID]})
		// An add-on that is off stays off when it gets a new version.
		w.turn(&w.packs[len(w.packs)-1], on || !replaced)
	}
	// A pack belongs to the file that it came with last.
	list := []addonFile{}
	for _, old := range w.record.Addons {
		old.Packs = slices.DeleteFunc(slices.Clone(old.Packs), func(id string) bool { return folders[id] != "" })
		if len(old.Packs) == 0 {
			continue
		}
		if !slices.Contains(old.Packs, old.ID) {
			old.ID = old.Packs[0]
		}
		list = append(list, old)
	}
	w.record.Addons = append(list, next)
	return func(p addon.Pack) string { return bedrockWorld + "/" + folders[p.ID] }, next.ID
}

func mapValues(m map[string]string) (out []string) {
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

// drop forgets a pack, and leaves its folder for later.
func (w *world) drop(p *worldPack) {
	folder := p.folder
	w.record.Unused = append(w.record.Unused, folder)
	w.packs = slices.DeleteFunc(w.packs, func(q worldPack) bool { return q.folder == folder })
}

// edits returns the files that describe the add-ons.
func (w *world) edits(now time.Time) (out []edit, err error) {
	w.record.Changed = now.UTC()
	files := map[string]any{addonsFile: w.record}
	for _, kind := range packKinds {
		files[packLists[kind]] = append([]json.RawMessage{}, w.lists[kind]...)
	}
	for _, name := range []string{packLists[addon.Behavior], packLists[addon.Resource], addonsFile} {
		b, e := json.MarshalIndent(files[name], "", "  ")
		text := string(b) + "\n"
		out, err = append(out, edit{bedrockWorld + "/" + name, &text}), errors.Join(err, e)
	}
	return out, err
}

type addonPack struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Version string `json:"version"`
}

type addonItem struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Version     string      `json:"version"`
	FileName    *string     `json:"file_name"`
	Enabled     bool        `json:"enabled"`
	Packs       []addonPack `json:"packs"`
	NeedsBeta   bool        `json:"needs_beta_apis"`
	Missing     int         `json:"missing_packs"`
}

func (w *world) items() []addonItem {
	out := []addonItem{}
	for _, a := range w.groups() {
		item := addonItem{ID: a.ID, Packs: []addonPack{}}
		if a.File != "" {
			item.FileName = &a.File
		}
		missing := map[string]bool{}
		main := w.pack(a.Packs[0])
		for _, id := range a.Packs {
			p := w.pack(id)
			// The behavior pack usually has the better name.
			if p.Kind == addon.Behavior && main.Kind != addon.Behavior {
				main = p
			}
			item.Packs = append(item.Packs, addonPack{p.ID, p.Name, p.Kind, addon.VersionText(p.Version)})
			item.Enabled = item.Enabled || w.on(p)
			item.NeedsBeta = item.NeedsBeta || p.Beta
			for _, need := range p.Needs {
				if w.pack(need) == nil {
					missing[need] = true
				}
			}
		}
		item.Name, item.Description, item.Version, item.Missing = main.Name, main.Description, addon.VersionText(main.Version), len(missing)
		if item.Name == "" {
			item.Name = strings.TrimSuffix(a.File, path.Ext(a.File))
		}
		if item.Name == "" {
			item.Name = path.Base(main.folder)
		}
		out = append(out, item)
	}
	slices.SortStableFunc(out, func(a, b addonItem) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out
}

// ---------------------------------------------------------------- requests

func (o *Ops) forBedrock(f func(r *http.Request, i Record) (any, error)) http.HandlerFunc {
	return o.forInstance(func(r *http.Request, i Record) (any, error) {
		if !i.Spec.bedrock() {
			return nil, core.Refusef(400, "invalid_request", "Only a Bedrock server has add-ons")
		}
		return f(r, i)
	})
}

func (o *Ops) listAddons(r *http.Request, i Record) (any, error) {
	w, err := o.readWorld(r.Context(), i)
	if err != nil {
		return nil, err
	}
	return o.addonAnswer(r.Context(), i, w), nil
}

func (o *Ops) addonAnswer(ctx context.Context, i Record, w *world) map[string]any {
	state := "off"
	switch {
	case w.beta:
		state = "on"
	case w.record.BetaAPIs:
		state = "waiting"
	}
	restart := false
	if c, err := o.engine.Inspect(ctx, containerName(i.ID)); err == nil && c.State.Running {
		started, err := time.Parse(time.RFC3339Nano, c.State.StartedAt)
		restart = err == nil && w.record.Changed.After(started)
	}
	return map[string]any{"items": w.items(), "beta_apis": state, "restart_needed": restart}
}

// changeWorld reads the add-ons, lets f change them, and writes the result.
// nothing else can change the volume meanwhile.
func (o *Ops) changeWorld(r *http.Request, i Record, f func(ctx context.Context, w *world) error) (any, error) {
	unlock, err := o.lockFiles(r.Context(), i)
	if err != nil {
		return nil, err
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), changeTime)
	defer cancel()
	w, err := o.readWorld(ctx, i)
	if err != nil {
		return nil, err
	}
	if err := f(ctx, w); err != nil {
		return nil, err
	}
	edits, err := w.edits(time.Now())
	if err != nil {
		return nil, err
	}
	if err := o.applyEdits(ctx, i.volume(), edits); err != nil {
		return nil, err
	}
	return o.addonAnswer(ctx, i, w), nil
}

// addonSpace refuses what would fill the disk of the host.
func (o *Ops) addonSpace(ctx context.Context, need int64) error {
	dirs := []string{o.StateDir}
	if e, err := o.engineInfo(ctx); err == nil {
		dirs = append(dirs, e.DataDir)
	}
	if _, free, err := core.DiskSpace(dirs...); err == nil && need > free<<20-keepFree {
		return core.Refusef(507, "not_enough_disk", "The host does not have enough free disk space for this add-on")
	}
	return nil
}

// storeAddon is storeFile for add-ons, which can be large.
func (o *Ops) storeAddon(w http.ResponseWriter, r *http.Request) {
	if err := o.addonSpace(r.Context(), max(r.ContentLength, 0)); err != nil {
		core.WriteError(w, err)
		return
	}
	o.receive(w, r, maxAddon)
}

func (o *Ops) addAddon(r *http.Request, i Record) (any, error) {
	q := r.URL.Query()
	name := q.Get("file_name")
	size, err := strconv.ParseInt(q.Get("size_bytes"), 10, 64)
	if err != nil || name == "" || !utf8.ValidString(name) {
		return nil, core.Refusef(400, "invalid_request", "file_name and size_bytes are needed")
	}
	if size > maxAddon {
		return nil, core.Refusef(413, "too_large", "The file is larger than %d MB", maxAddon>>20)
	}
	if err := o.addonSpace(r.Context(), 2*size); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(o.store.dir, "addon-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	file := path.Join(dir, "upload")
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	n, err := io.Copy(f, io.LimitReader(r.Body, size+1))
	if err = errors.Join(err, f.Close()); err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	if err != nil || n != size {
		return nil, errLength
	}
	a, err := addon.Open(file, dir)
	if err != nil {
		return nil, addonError(err)
	}
	defer a.Close()
	if err := o.addonSpace(r.Context(), a.Bytes()); err != nil {
		return nil, err
	}
	return o.changeWorld(r, i, func(ctx context.Context, w *world) error {
		place, _ := w.add(a, name, time.Now())
		pr, pw := io.Pipe()
		written := make(chan error, 1)
		go func() {
			err := a.WriteTar(pw, volume.ServerID, place)
			pw.CloseWithError(err)
			written <- err
		}()
		err := o.files.PutTar(ctx, i.volume(), pr)
		pr.CloseWithError(errStopped)
		if e := <-written; e != nil && !errors.Is(e, errStopped) {
			err = e
		}
		if err == nil {
			return nil
		}
		// Half an add-on must not look like one from the file manager.
		var req volume.Request
		req.Op = "change"
		for _, p := range a.Packs {
			req.Changes = append(req.Changes, volume.Change{Action: "delete", Path: place(p)})
		}
		for _, c := range req.Changes { // each on its own, because some may not exist
			_, _ = o.files.Do(ctx, i.volume(), volume.Request{Op: "change", Changes: []volume.Change{c}}, nil)
		}
		return addonError(err)
	})
}

// addonUpload is a file that was sent before the deployment.
type addonUpload struct {
	FileName string `json:"file_name"`
	SHA256   string `json:"sha256"`
}

// firstAddons puts add-ons into the volume of a new server, which makes its
// world around them when it starts.
func (o *Ops) firstAddons(ctx context.Context, r Record, files []addonUpload, beta bool) error {
	dir, err := os.MkdirTemp(o.store.dir, "addon-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	w, now := &world{lists: map[string][]json.RawMessage{}}, time.Now()
	for n, f := range files {
		if err := func() error {
			a, err := addon.Open(o.pluginPath(f.SHA256), dir)
			if err != nil {
				return err
			}
			defer a.Close()
			if o.addonSpace(ctx, a.Bytes()) != nil {
				return core.Failf("not_enough_disk", "The host does not have enough free disk space for %s", f.FileName)
			}
			// Each has another time, because it is in the names of the folders.
			place, _ := w.add(a, f.FileName, now.Add(time.Duration(n)*time.Millisecond))
			return o.putFiles(ctx, r, func(to io.Writer) error {
				err := a.WriteTar(to, volume.ServerID, place)
				return addonFailure(f.FileName, err)
			})
		}(); err != nil {
			return addonFailure(f.FileName, err)
		}
	}
	w.record.BetaAPIs = beta
	edits, err := w.edits(now)
	if err != nil {
		return err
	}
	return o.applyEdits(ctx, r.volume(), edits)
}

// addonFailure names the file in the error of a job.
func addonFailure(name string, err error) error {
	if e := addon.Invalid(""); errors.As(err, &e) {
		return core.Failf("archive_invalid", "%s: %s", name, string(e))
	}
	return err
}

// dropUploads deletes what an agent that was stopped midway left of an upload.
func (o *Ops) dropUploads() error {
	list, err := filepath.Glob(filepath.Join(o.store.dir, "addon-*"))
	for _, d := range list {
		err = errors.Join(err, os.RemoveAll(d))
	}
	return err
}

func addonError(err error) error {
	if e := addon.Invalid(""); errors.As(err, &e) {
		return core.Refusef(400, "archive_invalid", "%s", string(e))
	}
	return err
}

// packsOf returns the packs of the add-on in the path of a request.
func (w *world) packsOf(id string) ([]string, error) {
	for _, a := range w.groups() {
		if a.ID == id {
			return a.Packs, nil
		}
	}
	return nil, core.Refusef(404, "not_found", "The server does not have this add-on any more")
}

func (o *Ops) switchAddon(r *http.Request, i Record) (any, error) {
	var in struct{ Enabled *bool }
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in); err != nil || in.Enabled == nil {
		return nil, core.Refusef(400, "invalid_request", "enabled is needed")
	}
	return o.changeWorld(r, i, func(_ context.Context, w *world) error {
		ids, err := w.packsOf(r.PathValue("addon"))
		for _, id := range ids {
			w.turn(w.pack(id), *in.Enabled)
		}
		return err
	})
}

func (o *Ops) removeAddon(r *http.Request, i Record) (any, error) {
	return o.changeWorld(r, i, func(_ context.Context, w *world) error {
		ids, err := w.packsOf(r.PathValue("addon"))
		for _, id := range ids {
			for p := w.pack(id); p != nil; p = w.pack(id) {
				w.turn(p, false)
				w.drop(p)
			}
		}
		w.record.Addons = slices.DeleteFunc(w.record.Addons, func(a addonFile) bool {
			return !slices.ContainsFunc(a.Packs, func(id string) bool { return w.pack(id) != nil })
		})
		return err
	})
}

func (o *Ops) turnOnBetaAPIs(r *http.Request, i Record) (any, error) {
	return o.changeWorld(r, i, func(_ context.Context, w *world) error {
		w.record.BetaAPIs = !w.beta
		return nil
	})
}

// finishAddons does what had to wait until the server is stopped. The caller
// holds the lock of the volume.
func (o *Ops) finishAddons(ctx context.Context, r Record) error {
	c, err := o.engine.Inspect(ctx, containerName(r.ID))
	if err == nil && c.Up() {
		return nil
	}
	w, err := o.readWorld(ctx, r)
	if e := (*core.RequestError)(nil); errors.As(err, &e) {
		return nil // a damaged list. The server starts without it, and the page of the add-ons says so
	}
	if err != nil || len(w.record.Unused) == 0 && !w.record.BetaAPIs {
		return err
	}
	if w.record.BetaAPIs {
		_, err := o.files.Do(ctx, r.volume(), volume.Request{Op: "experiments", File: bedrockWorld + "/" + levelFile, Names: []string{betaAPIs}}, nil)
		if e := (*volume.Refusal)(nil); errors.As(err, &e) {
			return nil // there is no world yet, so it waits for the next start
		}
		if err != nil {
			return core.Failf("command_failed", "Beta APIs could not be turned on: %v", err)
		}
	}
	for _, folder := range w.record.Unused {
		p := bedrockWorld + "/" + folder
		if !ownPack(folder) {
			continue
		}
		_, err := o.files.Do(ctx, r.volume(), volume.Request{Op: "change", Changes: []volume.Change{{Action: "delete", Path: p}}}, nil)
		if e := (*volume.Refusal)(nil); err != nil && !errors.As(err, &e) {
			return err
		}
	}
	changed := w.record.Changed
	w.record.Unused, w.record.BetaAPIs = nil, false
	edits, err := w.edits(changed)
	if err != nil {
		return err
	}
	return o.applyEdits(ctx, r.volume(), edits)
}

// ownPack makes sure that a damaged record cannot delete anything but a pack.
func ownPack(folder string) bool {
	dir, name := path.Split(folder)
	return name != "" && volume.Clean(folder) && slices.Contains([]string{packFolders[addon.Behavior] + "/", packFolders[addon.Resource] + "/"}, dir)
}
