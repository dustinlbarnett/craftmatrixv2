package ops

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/ops/engine"
	"craftmatrix/internal/agent/ops/volume"
)

// Backups are files in the agent's state folder, outside the volumes. A backup
// is an archive and what the agent knew about it, which is written last but
// one: only a complete archive gets its final name.
const (
	archiveEnd = ".tar.gz"
	partialEnd = ".partial"
	infoEnd    = ".json"

	keepFreeMB = keepFree >> 20
)

type backupInfo struct {
	Instance string      `json:"instance"` // its name, for a person who looks at the folder
	Software string      `json:"software"`
	Version  *string     `json:"minecraft_version"`
	Created  time.Time   `json:"created_at"`
	Size     int64       `json:"files_bytes"` // unpacked
	Plugins  PluginState `json:"plugins"`
	// Received is the size of an archive that came from another host.
	Received int64 `json:"received_bytes,omitempty"`
}

func (o *Ops) backupPath(id, end string) string {
	return filepath.Join(o.StateDir, "backups", id+end)
}

// openBackups makes the folder, and deletes what an interrupted backup left.
func (o *Ops) openBackups() error {
	dir := o.backupPath("", "")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	o.dropOldReceived()
	list, err := os.ReadDir(dir)
	for _, f := range list {
		id, isInfo := strings.CutSuffix(f.Name(), infoEnd)
		if isInfo {
			_, e := os.Stat(o.backupPath(id, archiveEnd))
			isInfo = errors.Is(e, fs.ErrNotExist)
		}
		if of, isList := strings.CutSuffix(f.Name(), filesEnd); isList {
			_, e := os.Stat(o.backupPath(of, archiveEnd))
			isInfo = errors.Is(e, fs.ErrNotExist)
		}
		if isInfo || strings.HasSuffix(f.Name(), partialEnd) {
			err = errors.Join(err, os.Remove(filepath.Join(dir, f.Name())))
		}
	}
	return err
}

// backupPlugins returns the plugin files that a restore could need again.
func (o *Ops) backupPlugins() (out []PluginState, err error) {
	list, err := filepath.Glob(o.backupPath("*", infoEnd))
	for _, f := range list {
		var i backupInfo
		if e := core.ReadJSONFile(f, &i); e != nil && !errors.Is(e, fs.ErrNotExist) {
			return nil, e
		}
		out = append(out, i.Plugins)
	}
	return out, err
}

func size(bytes int64) string {
	if bytes < 1<<30 {
		return fmt.Sprintf("%d MB", max(bytes>>20, 1))
	}
	return fmt.Sprintf("%.1f GB", float64(bytes)/(1<<30))
}

func (o *Ops) backup(ctx context.Context, p *core.Progress, r Record, id string) (map[string]any, error) {
	unlock, ok := o.lock(ctx, r.Spec.VolumeName, lockWait) // somebody may be changing files
	if !ok {
		return nil, core.Failf("volume_in_use", "Another operation uses the volume of this instance")
	}
	defer unlock()
	if r.Trial != nil { // a change that could not be undone earlier
		var err error
		if r, err = o.undo(ctx, r); err != nil {
			return nil, engineError(err)
		}
	}
	name := containerName(r.ID)
	var only *volume.Only
	err := p.Step("pause_saving", func() (string, error) {
		if err := o.store.setPaused(r.ID, true); err != nil {
			return "", err
		}
		if r.Spec.bedrock() {
			var err error
			only, err = o.holdSaves(ctx, name)
			return "", err
		}
		for _, command := range []string{"save-off", "save-all flush"} {
			if _, err := o.rconFor(ctx, 5*time.Minute, name, command); err != nil {
				if ctx.Err() != nil {
					return "", ctx.Err()
				}
				return "", core.Failf("command_failed", "The server takes no commands, so its world cannot be copied while it runs. Try again once it has started, or stop it first")
			}
		}
		return "", nil
	})
	var bytes int64
	if err == nil {
		err = p.Step("copy_files", func() (string, error) {
			bytes, err = o.copyFiles(ctx, r, id, only, func(s string) { p.Note("copy_files", s) })
			return size(bytes), err
		})
	}
	// Whatever happened, and also if the agent is about to stop.
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 40*time.Second)
	defer cancel()
	if again := p.Step("resume_saving", func() (string, error) {
		if err := o.resumeSaving(c, r.ID); err != nil {
			return "The server takes no commands now. The agent keeps trying", nil
		}
		return "", nil
	}); err == nil {
		err = again
	}
	return map[string]any{"size_bytes": bytes}, err
}

var errDiskFull = errors.New("the disk is almost full")

func (o *Ops) copyFiles(ctx context.Context, r Record, id string, only *volume.Only, note func(string)) (int64, error) {
	dir, partial := filepath.Dir(o.backupPath(id, "")), o.backupPath(id, partialEnd)
	full := func() bool {
		_, free, err := core.DiskSpace(dir)
		return err == nil && free < keepFreeMB
	}
	tooFull := core.Failf("not_enough_disk", "The backup would leave less than %d GB free on this host. Delete old backups, or free up space", keepFreeMB>>10)
	if full() {
		return 0, tooFull
	}
	plugins, err := o.store.plugins(r.Spec.VolumeName)
	if err != nil {
		return 0, err
	}
	// The tool writes as root of its container, but the file stays the agent's.
	f, err := os.OpenFile(partial, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	f.Close()
	defer os.Remove(partial)

	c, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-c.Done():
				return
			case <-t.C:
			}
			if full() {
				cancel(errDiskFull)
			} else if i, err := os.Stat(partial); err == nil && c.Err() == nil {
				note(size(i.Size()) + " so far")
			}
		}
	}()
	unpacked, index, err := o.files.Archive(c, r.volume(), partial, only)
	if errors.Is(context.Cause(c), errDiskFull) {
		return 0, tooFull
	}
	cancel(nil)
	if err != nil {
		return 0, engineError(err)
	}
	i, err := os.Stat(partial)
	if err != nil {
		return 0, err
	}
	info := backupInfo{Instance: r.Spec.Name, Software: r.Spec.Software, Version: r.Spec.MinecraftVersion, Created: time.Now().UTC(), Size: unpacked, Plugins: plugins}
	if err := core.WriteJSONFile(o.backupPath(id, infoEnd), info); err != nil {
		return 0, err
	}
	if index != nil { // otherwise it has too many files
		if err := o.writeIndex(id, index); err != nil {
			return 0, err
		}
	}
	return i.Size(), os.Rename(partial, o.backupPath(id, archiveEnd))
}

// resumeSaving turns saving on again after a backup. If the server does not
// listen, pingAll tries again.
func (o *Ops) resumeSaving(ctx context.Context, id string) error {
	name := containerName(id)
	r, _ := o.store.get(id)
	for {
		c, err := o.engine.Inspect(ctx, name)
		if engine.IsNotFound(err) || err == nil && !c.Up() {
			break // a server saves again after each start
		}
		if err == nil {
			if r.Spec.bedrock() {
				err = o.send(ctx, name, "save resume")
			} else {
				_, err = o.rcon(ctx, name, "save-on")
			}
		}
		if err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(2 * o.Poll):
		}
	}
	return o.store.setPaused(id, false)
}

func (o *Ops) deleteBackup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !core.ValidID(id) {
		core.WriteError(w, core.Refusef(400, "invalid_request", "The id must be a lower case UUID"))
		return
	}
	if err := o.removeBackup(id); err != nil {
		core.WriteError(w, err)
		return
	}
	w.WriteHeader(204)
}

func (o *Ops) readBackup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !core.ValidID(id) {
		core.WriteError(w, core.Refusef(400, "invalid_request", "The id must be a lower case UUID"))
		return
	}
	f, err := os.Open(o.backupPath(id, archiveEnd))
	if errors.Is(err, fs.ErrNotExist) {
		err = core.Refusef(404, "not_found", "The file of this backup is not on this host any more")
	}
	if err != nil {
		core.WriteError(w, err)
		return
	}
	defer f.Close()
	i, err := f.Stat()
	if err != nil {
		core.WriteError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	http.ServeContent(w, r, "", i.ModTime(), f) // knows Range
}

// ---------------------------------------------------------------- restore

// Restore is the part of a Trial that replaces all files of a volume.
type Restore struct {
	Swapped bool        `json:"swapped"`
	Plugins PluginState `json:"plugins"` // the list before, once Swapped
}

// unpackBackup puts the files into the volume, next to those in use.
func (a *attempt) unpackBackup(ctx context.Context) (string, error) {
	id, file := a.change.in.BackupID, a.fetched()
	missing := core.Failf("backup_missing", "The file of this backup is not on this host any more")
	if a.change.in.Download == nil {
		file = a.backupPath(id, archiveEnd)
		if err := core.ReadJSONFile(a.backupPath(id, infoEnd), &a.backup); errors.Is(err, fs.ErrNotExist) {
			return "", missing
		} else if err != nil {
			return "", err
		}
	}
	if a.backup.Software != a.rec.Spec.Software {
		return "", core.Failf("command_failed", "The backup is of a %s server", a.backup.Software)
	}
	if _, err := os.Stat(file); err != nil {
		return "", missing
	}
	if err := a.checkParts(); err != nil {
		return "", err
	}
	part, bytes, take := a.change.in.Action == "restore_files", a.backup.Size, []volume.Take(nil)
	if part {
		bytes, take = a.change.in.FilesBytes, a.change.in.Files
	}
	if err := a.roomFor(ctx, bytes); err != nil {
		return "", err
	}
	if part {
		a.rec.Trial.Part = true
	} else {
		a.rec.Trial.Restore = &Restore{}
	}
	if err := a.save(); err != nil {
		return "", err
	}
	if err := a.files.Unpack(ctx, a.rec.volume(), file, take...); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if r := (*volume.Refusal)(nil); errors.As(err, &r) {
			return "", core.Failf("command_failed", "%s", r.Message)
		}
		return "", core.Failf("archive_invalid", "The backup cannot be unpacked: %v", err)
	}
	return size(bytes), nil
}

// roomFor fails if files of this size do not fit on the disk.
func (o *Ops) roomFor(ctx context.Context, bytes int64) error {
	e, err := o.engineInfo(ctx)
	if err != nil {
		return engineError(err)
	}
	// Docker's own folder is closed to the agent, but can usually be measured.
	if _, free, err := core.DiskSpace(e.DataDir, o.StateDir); err != nil {
		return err
	} else if need := bytes>>20 + keepFreeMB; free < need {
		return core.Failf("not_enough_disk", "The files need %s, and %d GB must stay free on this host. Files from before are only deleted once the server runs with the backup",
			size(bytes), keepFreeMB>>10)
	}
	return nil
}

// restoreFiles puts the unpacked files to use. The server is stopped.
func (a *attempt) restoreFiles(ctx context.Context) error {
	before, err := a.store.plugins(a.rec.Spec.VolumeName)
	if err != nil {
		return err
	}
	t := a.rec.Trial
	t.Restore.Swapped, t.Restore.Plugins = true, before
	t.Stopped = true // so that undoing it also ends a server that was down before
	if err := a.save(); err != nil {
		return err
	}
	_, err = a.files.Do(ctx, a.rec.volume(), volume.Request{Op: "swap"}, nil)
	return engineError(err)
}

// writeRestoredConfig puts what the platform manages into the files of the
// backup. There is nothing to remember, because undoing drops all of them.
func (a *attempt) writeRestoredConfig(ctx context.Context) error {
	if a.next.Spec.bedrock() {
		return a.ownVolume(ctx, a.rec)
	}
	want := managedFiles(a.next.Spec)
	if !a.next.Spec.proxy() {
		want = append(want[:len(want):len(want)], "server.properties")
	}
	files, err := a.readTexts(ctx, a.rec.volume(), want)
	if err != nil {
		return err
	}
	edits, err := configEdits(a.next, files)
	if err != nil {
		return err
	}
	return a.applyEdits(ctx, a.rec.volume(), edits)
}

// undoRestore brings the files from before a restore or a new world back, and
// the plugin list from before a restore.
func (o *Ops) undoRestore(ctx context.Context, r Record) error {
	op := "unswap"
	if r.Trial.Part {
		op = "unswap_parts"
	}
	if _, err := o.files.Do(ctx, r.volume(), volume.Request{Op: op}, nil); err != nil {
		return err
	}
	if r.Trial.Restore != nil && r.Trial.Restore.Swapped {
		return o.store.setPlugins(r.Spec.VolumeName, r.Trial.Restore.Plugins)
	}
	return nil
}

// dropReplaced deletes the files from before a restore or a new world that
// worked.
func (o *Ops) dropReplaced(ctx context.Context, r Record) (Record, error) {
	if _, err := o.files.Do(ctx, r.volume(), volume.Request{Op: "clean"}, nil); err != nil {
		slog.Warn("the files from before could not be deleted. The next start of the agent tries again", "name", r.Spec.Name, "error", err)
		return r, nil
	}
	r.Replaced = false
	return r, o.store.put(r)
}
