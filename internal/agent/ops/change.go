package ops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/ops/engine"
	"craftmatrix/internal/agent/ops/volume"
)

var portError = regexp.MustCompile(`(?i)address already in use|port is already allocated|cannot expose privileged port|cannot assign requested address|bind: permission denied`)

// change is an action that ends with a running instance, or that applies new
// settings to a stopped one.
type change struct {
	in    request
	spec  *Spec        // configure_instance
	proxy *ProxyConfig // configure_proxy
	goal  bool         // the instance runs at the end
}

// attempt is one change in progress. rec is saved before every effect, so an
// interrupted change can be undone from disk.
type attempt struct {
	*Ops
	rec    Record // the proven state, plus the Trial
	next   Record // the state if the change works
	change change
	result map[string]any
	old    map[string]string // texts before the change, by path
	backup backupInfo        // restore_backup
	level  string            // replace_world: the folder of the server's world
}

func (a *attempt) save() error { return a.store.put(a.rec) }

// change runs the steps. If a step fails after something was altered, it puts
// everything back and starts the instance as it was.
func (o *Ops) change(ctx context.Context, p *core.Progress, r Record, steps []string, c change) (map[string]any, error) {
	unlock, ok := o.lock(ctx, r.Spec.VolumeName, lockWait) // somebody may be changing files
	if !ok {
		return nil, core.Failf("volume_in_use", "Another operation uses the volume of this instance")
	}
	defer unlock()

	// A change that could not be undone earlier must be undone first.
	if r.Trial != nil {
		var err error
		if r, err = o.undo(ctx, r); err != nil {
			return nil, engineError(err)
		}
	}
	a := &attempt{Ops: o, rec: r, next: r, change: c, result: map[string]any{}, old: map[string]string{}}
	if c.spec != nil {
		a.next.Spec = *c.spec
	}
	if c.proxy != nil {
		a.next.Proxy = c.proxy
		secret := c.proxy.ForwardingSecret
		a.next.Spec.ForwardingSecret = &secret
	}
	if c.in.Download != nil {
		defer os.Remove(a.fetched())
	} else if c.in.BackupID != "" {
		defer o.dropReceived(ctx, c.in.BackupID)
	}
	a.rec.Trial = &Trial{Start: c.goal}
	if err := a.save(); err != nil {
		return nil, err
	}
	var failed error
	for _, s := range steps {
		if failed = p.Step(s, func() (string, error) { return a.step(ctx, p, s) }); failed != nil {
			break
		}
	}
	if failed == nil {
		return a.result, a.commit(ctx)
	}
	if ctx.Err() != nil {
		return nil, failed // the agent stops. It undoes the change at its next start
	}
	t := a.rec.Trial
	if !t.changed() {
		a.rec.Trial = nil
		return nil, errors.Join(failed, a.save())
	}
	return nil, a.rollBack(ctx, failed)
}

func (a *attempt) step(ctx context.Context, p *core.Progress, name string) (string, error) {
	t := a.rec.Trial
	switch name {
	case "warn_players", "save_world":
		return a.stopStep(ctx, name, a.rec, a.change.in, "Server is restarting")()
	case "stop":
		t.Stopping = true
		if err := a.save(); err != nil {
			return "", err
		}
		msg, err := a.stopStep(ctx, name, a.rec, a.change.in, "")()
		if err == nil {
			t.Stopped = true
			err = a.save()
		}
		return msg, err
	case "fetch_backup":
		return a.fetchBackup(ctx, func(s string) { p.Note(name, s) })
	case "unpack_backup":
		return a.unpackBackup(ctx)
	case "restore_files":
		if t.Part {
			return a.restoreParts(ctx)
		}
		return "", a.restoreFiles(ctx)
	case "unpack":
		return "", a.unpackWorld(ctx)
	case "replace_world":
		return "", a.replaceWorld(ctx)
	case "update_files":
		return a.updatePack(ctx)
	case "write_config":
		if t.Restore != nil {
			return "", a.writeRestoredConfig(ctx)
		}
		return "", a.writeConfig(ctx)
	case "check_files":
		return a.checkPlugins(ctx)
	case "write_plugins":
		return "", a.writePlugins(ctx)
	case "write_files":
		return "", a.writeTexts(ctx)
	case "create_container":
		return a.replaceContainer(ctx)
	case "start":
		a.rec.Desired, a.next.Desired = "running", "running"
		t.Started = true
		if err := a.save(); err != nil {
			return "", err
		}
		if a.next.Spec.bedrock() {
			if err := a.finishAddons(ctx, a.rec); err != nil {
				return "", engineError(err)
			}
		}
		a.prepareMap(ctx, a.rec)
		return "", a.startContainer(ctx, a.rec.ID)
	case "health_check":
		if err := a.waitHealthy(ctx, a.rec, func(s string) { p.Note(name, s) }); err != nil {
			return "", err
		}
		// A proxy also runs without Geyser, so only a change of this access
		// depends on it. Otherwise Java players would be locked out too.
		if b := a.next.Spec.Network.Bedrock; b != nil && !reflect.DeepEqual(b, a.rec.Spec.Network.Bedrock) {
			return "", a.waitGeyser(ctx, a.next)
		}
		return "", nil
	}
	return "", fmt.Errorf("unknown step %q", name)
}

// commit makes the new state the proven one.
func (a *attempt) commit(ctx context.Context) error {
	t := a.rec.Trial
	if len(t.Texts) > 0 {
		kept, err := a.store.texts(a.rec.ID)
		if err != nil {
			return err
		}
		for _, path := range t.Texts {
			previous := hideSecret(a.old[path], a.rec.Spec.secret())
			kept[path] = texts{Previous: &previous}
		}
		if err := a.store.setTexts(a.rec.ID, kept); err != nil {
			return err
		}
	}
	if t.Part {
		// A text that waits for a restart was made from the file before.
		for _, p := range a.restored() {
			if err := a.follow(a.rec.ID, volume.Change{Action: "delete", Path: p}); err != nil {
				return err
			}
		}
	}
	if a.change.proxy != nil {
		a.result["applied_revision"] = a.change.proxy.Revision
	}
	old := a.rec
	had, err := a.store.plugins(a.rec.Spec.VolumeName)
	if err != nil {
		return err
	}
	if t.Plugins != nil {
		had = *t.Plugins
	}
	a.next.Desired, a.next.Staged, a.next.Trial = a.rec.Desired, a.rec.Staged, nil
	if t.Restore != nil {
		// What waited for a restart was made for the files from before.
		plugins := PluginState{Revision: a.change.in.Revision, Files: a.backup.Plugins.Files}
		if err := a.store.setPlugins(a.rec.Spec.VolumeName, plugins); err != nil {
			return err
		}
		a.result["plugins_revision"] = plugins.Revision
		a.next.Staged = nil
	}
	if t.aside() {
		a.next.Replaced = true
	}
	a.rec = a.next
	if err := a.save(); err != nil {
		return err
	}
	if t.Restore != nil {
		if err := a.store.setTexts(a.rec.ID, map[string]texts{}); err != nil {
			return err
		}
	}
	if t.aside() {
		var err error
		if a.rec, err = a.dropReplaced(ctx, a.rec); err != nil {
			return err
		}
	}
	a.dropMap(ctx, a.rec, had.Files)
	if t.World {
		if err := a.Import.Delete(a.change.in.UploadID); err != nil {
			slog.Warn("the archive of a world could not be deleted. It goes when it expires", "upload", a.change.in.UploadID, "error", err)
		}
	}
	if t.Replaced {
		if err := a.discard(ctx, a.rec.ID, oldName(a.rec.ID)); err != nil {
			return engineError(err)
		}
		if n, m := old.Spec.Network.ProxyNetwork, a.rec.Spec.Network.ProxyNetwork; n != nil && (m == nil || *n != *m) {
			a.dropNetwork(ctx, old.Spec)
		}
	}
	a.seen.setOutside(a.rec)
	return nil
}

func (a *attempt) rollBack(ctx context.Context, cause error) error {
	t, before := *a.rec.Trial, "previous settings"
	if t.replaces() {
		before = "files from before"
	}
	why := (*core.OpError)(nil)
	if !errors.As(cause, &why) {
		why = core.Failf("internal", "%v", cause)
	}
	r, err := a.undo(ctx, a.rec)
	if err != nil {
		return &core.OpError{Code: why.Code, LogTail: why.LogTail,
			Message: fmt.Sprintf("%s. The %s could not be put back: %v", why.Message, before, err)}
	}
	if !t.Started && (!t.Stopped || !t.Stopping) {
		// It still runs, or was down before and stays so. The reason itself is the answer.
		return why
	}
	r.Desired = "running"
	if err := a.store.put(r); err != nil {
		return err
	}
	msg := "The change was undone, and the server runs with its " + before + " again. Reason: " + why.Message
	err = a.startContainer(ctx, r.ID)
	if err == nil {
		err = a.waitHealthy(ctx, r, func(string) {})
	}
	if err != nil {
		msg = fmt.Sprintf("The change was undone, but the server does not start with its %s either (%v). Reason for undoing: %s", before, err, why.Message)
	}
	return &core.OpError{Code: "config_rolled_back", Message: msg, LogTail: why.LogTail}
}

// undo restores files, plugins and the container from the Trial. It can be
// repeated after an interruption.
func (o *Ops) undo(ctx context.Context, r Record) (Record, error) {
	t, name := r.Trial, containerName(r.ID)
	if t.Stopped || !t.Stopping {
		if err := o.endFailed(ctx, r, t); err != nil {
			return r, err
		}
	}
	if t.Replaced {
		_, err := o.engine.Inspect(ctx, oldName(r.ID))
		if err == nil {
			err = o.discard(ctx, r.ID, name)
			if err == nil {
				err = o.engine.Rename(ctx, oldName(r.ID), name)
			}
		} else if engine.IsNotFound(err) {
			err = nil // not renamed yet, or already renamed back
		}
		if err != nil {
			return r, err
		}
	}
	if t.replaces() {
		if err := o.undoRestore(ctx, r); err != nil {
			return r, err
		}
	}
	if len(t.Files) > 0 {
		var edits []edit
		for _, u := range t.Files {
			edits = append(edits, edit(u))
		}
		if err := o.applyEdits(ctx, r.volume(), edits); err != nil {
			return r, err
		}
	}
	if t.Plugins != nil {
		failed, err := o.store.plugins(r.Spec.VolumeName)
		if err != nil {
			return r, err
		}
		if err := o.syncPlugins(ctx, r, *t.Plugins); err != nil {
			return r, err
		}
		o.dropMap(ctx, r, failed.Files)
		r.Staged = nil
	}
	if t.Pack { // last, because the settings files were changed after it
		if _, err := o.files.Do(ctx, r.volume(), volume.Request{Op: "undo_pack"}, nil); err != nil {
			return r, err
		}
	}
	if len(t.Texts) > 0 {
		kept, err := o.store.texts(r.ID)
		if err != nil {
			return r, err
		}
		for _, path := range t.Texts {
			k := kept[path]
			if k.Waiting != nil {
				k.Failed, k.Waiting = k.Waiting, nil
			}
			kept[path] = k
		}
		if err := o.store.setTexts(r.ID, kept); err != nil {
			return r, err
		}
	}
	r.Trial = nil
	return r, o.store.put(r)
}

// endFailed ends the server that did not pass its health check. It first asks
// nicely, because the world may already be loaded.
func (o *Ops) endFailed(ctx context.Context, r Record, t *Trial) error {
	if !t.Stopped && !t.Started || !t.changed() {
		return nil
	}
	name := containerName(r.ID)
	c, err := o.engine.Inspect(ctx, name)
	if engine.IsNotFound(err) || err == nil && !c.Up() && c.State.Status != "restarting" {
		return nil
	} else if err != nil {
		return err
	}
	if _, err := o.stop(ctx, r, min(time.Duration(r.Spec.StopTimeout)*time.Second, time.Minute)); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return o.killAndWait(ctx, name)
	}
	return nil
}

func (a *attempt) replaceContainer(ctx context.Context) (string, error) {
	name := containerName(a.rec.ID)
	_, err := a.engine.Inspect(ctx, name)
	switch {
	case err == nil:
		a.rec.Trial.Replaced = true
		if err := a.save(); err != nil {
			return "", err
		}
		if err := a.engine.Rename(ctx, name, oldName(a.rec.ID)); err != nil {
			return "", engineError(err)
		}
	case !engine.IsNotFound(err):
		return "", engineError(err)
	}
	return a.createContainer(ctx, a.rec.ID, a.next.Spec, &a.rec.Spec)
}

// readTexts returns the content of the files that exist.
func (o *Ops) readTexts(ctx context.Context, v volume.Volume, paths []string) (map[string]string, error) {
	res, err := o.files.Do(ctx, v, volume.Request{Op: "read", Paths: paths}, nil)
	if err != nil {
		return nil, engineError(err)
	}
	out := map[string]string{}
	for _, f := range res.Files {
		switch f.Problem {
		case "":
			out[f.Path] = f.Text
		case "missing":
		default:
			return nil, core.Failf("engine_error", "%s cannot be managed, because it is %s", f.Path,
				map[string]string{"link": "a link", "large": "too large", "binary": "not a text file"}[f.Problem])
		}
	}
	return out, nil
}

func (o *Ops) applyEdits(ctx context.Context, v volume.Volume, edits []edit) error {
	req := volume.Request{Op: "apply"}
	for _, e := range edits {
		if e.Text == nil {
			req.Delete = append(req.Delete, e.Path)
		} else {
			req.Writes = append(req.Writes, volume.Write{Path: e.Path, Text: *e.Text})
		}
	}
	if len(edits) == 0 {
		return nil
	}
	_, err := o.files.Do(ctx, v, req, nil)
	return engineError(err)
}

// remember saves how files looked before their first change.
func (a *attempt) remember(files map[string]string, paths []string) error {
	for _, path := range paths {
		if slices.ContainsFunc(a.rec.Trial.Files, func(u Undo) bool { return u.Path == path }) {
			continue
		}
		u := Undo{Path: path}
		if text, ok := files[path]; ok {
			u.Text = &text
			a.old[path] = text
		}
		a.rec.Trial.Files = append(a.rec.Trial.Files, u)
	}
	return a.save()
}

func paths(edits []edit) (out []string) {
	for _, e := range edits {
		out = append(out, e.Path)
	}
	return
}

// configEdits works out what the platform's own settings need.
func configEdits(r Record, files map[string]string) (edits []edit, err error) {
	if r.Spec.proxy() {
		edits, err = proxyConfig(r.Spec, r.Proxy, files)
	} else {
		edits, err = serverConfig(r.Spec, files)
	}
	if err != nil {
		return nil, core.Failf("command_failed", "A settings file cannot be read: %v", err)
	}
	return edits, nil
}

func (a *attempt) writeConfig(ctx context.Context) error {
	want := managedFiles(a.next.Spec)
	if !a.next.Spec.proxy() {
		want = append(slices.Clone(want), "server.properties")
	}
	files, err := a.readTexts(ctx, a.rec.volume(), want)
	if err != nil {
		return err
	}
	edits, err := configEdits(a.next, files)
	if err != nil {
		return err
	}
	changed := paths(edits)
	if !a.next.Spec.proxy() {
		// The image writes this file at the next start.
		changed = append(changed, "server.properties")
	}
	if err := a.remember(files, changed); err != nil {
		return err
	}
	return a.applyEdits(ctx, a.rec.volume(), edits)
}

// writeTexts applies the settings files that an Admin changed.
func (a *attempt) writeTexts(ctx context.Context) error {
	kept, err := a.store.texts(a.rec.ID)
	if err != nil {
		return err
	}
	var names []string
	for _, path := range slices.Sorted(maps.Keys(kept)) {
		if kept[path].Waiting != nil && !slices.ContainsFunc(a.restored(), func(p string) bool { return inside(path, p) }) {
			names = append(names, path)
		}
	}
	managed := managedFiles(a.next.Spec)
	files, err := a.readTexts(ctx, a.rec.volume(), slices.Compact(slices.Sorted(slices.Values(slices.Concat(names, managed)))))
	if err != nil {
		return err
	}
	a.rec.Trial.Texts = names
	if err := a.remember(files, names); err != nil {
		return err
	}
	after := maps.Clone(files)
	for _, path := range names {
		after[path] = putSecret(*kept[path].Waiting, a.next.Spec.secret())
	}
	// The new text may have changed values that the platform needs.
	fixes, err := configEdits(a.next, after)
	if err != nil {
		return err
	}
	for _, e := range fixes {
		after[e.Path] = *e.Text
	}
	if err := a.remember(files, paths(fixes)); err != nil {
		return err
	}
	var edits []edit
	for _, path := range slices.Sorted(maps.Keys(after)) {
		text := after[path]
		if old, ok := files[path]; !ok || old != text {
			edits = append(edits, edit{path, &text})
		}
	}
	return a.applyEdits(ctx, a.rec.volume(), edits)
}

// ---------------------------------------------------------------- plugins

func checkPluginList(s Spec, list []PluginFile) error {
	seen := map[string]bool{}
	for _, p := range list {
		if p.Folder != "" && (p.Folder != geyserExtensions || !s.proxy()) {
			return core.Refusef(400, "invalid_request", "%s cannot be installed in the folder %q", p.FileName, p.Folder)
		}
		if n := strings.ToLower(p.file()); seen[n] {
			return core.Refusef(400, "invalid_request", "The file %s is listed twice", p.FileName)
		} else {
			seen[n] = true
		}
	}
	return nil
}

func (o *Ops) pluginPath(sum string) string { return filepath.Join(o.store.dir, "plugins", sum) }

func (o *Ops) havePlugins(list []PluginFile) error {
	var missing []string
	for _, p := range list {
		if _, err := os.Stat(o.pluginPath(p.SHA256)); err != nil {
			missing = append(missing, p.FileName)
		}
	}
	if len(missing) > 0 {
		return core.Failf("plugin_file_missing", "The agent does not have %s. Send the file first", strings.Join(missing, ", "))
	}
	return nil
}

// haveWrites checks that the agent has every plugin file that a request writes.
func (o *Ops) haveWrites(req volume.Request) error {
	var list []PluginFile
	for _, w := range req.Writes {
		list = append(list, PluginFile{FileName: path.Base(w.Path), SHA256: w.Blob})
	}
	return o.havePlugins(list)
}

// recoverPlugins stores the installed files that the agent does not have, such
// as those that came with a backup from another host. They are needed to
// change the list, and to undo that. A file whose content has changed since it
// was installed is left out.
func (o *Ops) recoverPlugins(ctx context.Context, r Record, now PluginState) error {
	var missing []string
	sums := map[string]string{}
	for _, p := range now.Files {
		if _, err := os.Stat(o.pluginPath(p.SHA256)); err != nil {
			missing = append(missing, p.onDisk())
			sums[p.onDisk()] = p.SHA256
		}
	}
	if len(missing) == 0 {
		return nil
	}
	dir := r.Spec.pluginDir()
	files, err := o.jars(ctx, r)
	if err != nil {
		return engineError(err)
	}
	var paths []string
	for _, f := range files {
		if slices.Contains(missing, f.Path) && f.Size <= maxPlugin {
			paths = append(paths, dir+"/"+f.Path)
		}
	}
	return engineError(o.files.Each(ctx, r.volume(), paths, func(p string, in io.Reader) error {
		err := o.keepFile(in, sums[strings.TrimPrefix(p, dir+"/")], maxPlugin)
		if refused := (*core.RequestError)(nil); errors.As(err, &refused) {
			return nil // not the file that was installed
		}
		return err
	}))
}

func (a *attempt) checkPlugins(ctx context.Context) (string, error) {
	list := a.change.in.Plugins
	now, err := a.store.plugins(a.rec.Spec.VolumeName)
	if err != nil {
		return "", err
	}
	if err := a.recoverPlugins(ctx, a.rec, now); err != nil {
		return "", err
	}
	req, err := a.pluginRequest(ctx, a.rec, now, PluginState{Files: list})
	if err != nil {
		return "", err
	}
	if err := a.haveWrites(req); err != nil {
		return "", err
	}
	a.rec.Staged = &Staged{Revision: a.change.in.Revision, Plugins: list}
	return "", a.save()
}

func (a *attempt) writePlugins(ctx context.Context) error {
	if a.rec.Staged == nil {
		return nil
	}
	before, err := a.store.plugins(a.rec.Spec.VolumeName)
	if err != nil {
		return err
	}
	a.rec.Trial.Plugins = &before
	if err := a.save(); err != nil {
		return err
	}
	after := PluginState{Revision: a.rec.Staged.Revision, Files: a.rec.Staged.Plugins}
	if err := a.syncPlugins(ctx, a.rec, after); err != nil {
		return err
	}
	a.result["plugins_revision"] = after.Revision
	a.rec.Staged = nil
	return a.save()
}

// jars lists the files in the folder of the plugins, and for a proxy also the
// extensions of Geyser. The paths start in that folder.
func (o *Ops) jars(ctx context.Context, r Record) ([]volume.File, error) {
	dir := r.Spec.pluginDir()
	res, err := o.files.Do(ctx, r.volume(), volume.Request{Op: "jars", Dir: dir}, nil)
	if err != nil || !r.Spec.proxy() {
		return res.Files, err
	}
	more, err := o.files.Do(ctx, r.volume(), volume.Request{Op: "jars", Dir: dir + "/" + geyserExtensions}, nil)
	for _, f := range more.Files {
		f.Path = geyserExtensions + "/" + f.Path
		res.Files = append(res.Files, f)
	}
	return res.Files, err
}

// pluginRequest compares the wanted list with the folder. It never touches a
// file that the platform did not install.
func (o *Ops) pluginRequest(ctx context.Context, r Record, now, want PluginState) (volume.Request, error) {
	dir := r.Spec.pluginDir()
	files, err := o.jars(ctx, r)
	if err != nil {
		return volume.Request{}, engineError(err)
	}
	present := map[string]bool{}
	for _, f := range files {
		present[f.Path] = true
	}
	ours := map[string]PluginFile{} // by name on disk
	for _, p := range now.Files {
		ours[p.onDisk()] = p
	}
	// Both lists can own a file while an interrupted change is undone.
	owned := func(name string) bool {
		_, ok := ours[name]
		return ok || slices.ContainsFunc(want.Files, func(p PluginFile) bool { return r.Trial != nil && r.Trial.Plugins != nil && p.onDisk() == name })
	}
	req, keep := volume.Request{Op: "apply"}, map[string]bool{}
	for _, p := range want.Files {
		name := p.onDisk()
		keep[name] = true
		for _, n := range []string{p.file(), p.file() + ".disabled"} {
			if present[n] && !owned(n) && !slices.ContainsFunc(now.Files, func(q PluginFile) bool { return q.file() == p.file() }) {
				return req, core.Failf("plugin_file_conflict", "%s/%s already exists and was not installed by the platform", dir, n)
			}
		}
		if old, ok := ours[name]; !ok || old.SHA256 != p.SHA256 || !present[name] {
			req.Writes = append(req.Writes, volume.Write{Path: dir + "/" + name, Blob: p.SHA256})
		}
	}
	for name := range ours {
		if !keep[name] && present[name] {
			req.Delete = append(req.Delete, dir+"/"+name)
		}
	}
	return req, nil
}

// syncPlugins makes the folder match the list and records it for the volume.
func (o *Ops) syncPlugins(ctx context.Context, r Record, want PluginState) error {
	now, err := o.store.plugins(r.Spec.VolumeName)
	if err != nil {
		return err
	}
	// Until the files are in place, the record must cover both lists. An
	// interruption could otherwise turn our own file into a foreign one.
	both := PluginState{Revision: now.Revision, Files: slices.Clone(now.Files)}
	req, err := o.pluginRequest(ctx, r, now, want)
	if err != nil {
		return err
	}
	for _, p := range want.Files {
		if !slices.ContainsFunc(now.Files, func(q PluginFile) bool { return q.onDisk() == p.onDisk() }) {
			q := p
			q.SHA256 = "" // not known to be complete
			both.Files = append(both.Files, q)
		}
	}
	if err := o.haveWrites(req); err != nil {
		return err
	}
	if len(req.Writes)+len(req.Delete) > 0 {
		if err := o.store.setPlugins(r.Spec.VolumeName, both); err != nil {
			return err
		}
		blobs := map[string]string{}
		for _, w := range req.Writes {
			blobs[w.Blob] = o.pluginPath(w.Blob)
		}
		if _, err := o.files.Do(ctx, r.volume(), req, blobs); err != nil {
			return engineError(err)
		}
	}
	return o.store.setPlugins(r.Spec.VolumeName, want)
}

const keepPlugins = 24 * time.Hour

// dropPlugins deletes stored files that nothing has used for a day.
func (o *Ops) dropPlugins() error {
	used := map[string]bool{}
	mark := func(list []PluginFile) {
		for _, p := range list {
			used[p.SHA256] = true
		}
	}
	states, err := o.store.pluginStates()
	if err != nil {
		return err
	}
	kept, err := o.backupPlugins()
	if err != nil {
		return err
	}
	for _, s := range append(states, kept...) {
		mark(s.Files)
	}
	for _, r := range o.store.all() {
		if r.Staged != nil {
			mark(r.Staged.Plugins)
		}
		if r.Trial != nil && r.Trial.Plugins != nil {
			mark(r.Trial.Plugins.Files)
		}
	}
	return filepath.WalkDir(filepath.Join(o.store.dir, "plugins"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || used[d.Name()] {
			return err
		}
		if info, err := d.Info(); err == nil && time.Since(info.ModTime()) > keepPlugins {
			return os.Remove(p)
		}
		return nil
	})
}
