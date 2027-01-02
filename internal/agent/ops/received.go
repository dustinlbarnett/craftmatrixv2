package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"time"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/ops/volume"
)

// A server can move to another host, and a backup can be restored there. The
// control plane then brings the backup from one agent to the other. Here it is
// a backup like any other, except that it goes once an operation has used it.

// keepReceived is how long a received backup stays that nothing uses.
const keepReceived = 24 * time.Hour

type backupFile struct {
	Size int64           `json:"size_bytes"`
	Info json.RawMessage `json:"info"`
}

// wholeBackup returns what is known about a backup, if all of it is here.
func (o *Ops) wholeBackup(id string) (i backupInfo, err error) {
	if _, err = os.Stat(o.backupPath(id, archiveEnd)); err == nil {
		err = core.ReadJSONFile(o.backupPath(id, infoEnd), &i)
	}
	if errors.Is(err, fs.ErrNotExist) {
		err = core.Failf("backup_missing", "The file of this backup is not on this host any more")
	}
	return i, err
}

// backupRequest calls f with a checked id, which becomes part of a file name.
func backupRequest(f func(w http.ResponseWriter, r *http.Request, id string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := r.PathValue("id"), error(nil)
		if !core.ValidID(id) {
			err = core.Refusef(400, "invalid_request", "The id must be a lower case UUID")
		} else {
			err = f(w, r, id)
		}
		if err != nil {
			core.WriteError(w, err)
		}
	}
}

func (o *Ops) getBackup(w http.ResponseWriter, _ *http.Request, id string) error {
	var out backupFile
	stat, err := os.Stat(o.backupPath(id, archiveEnd))
	if err == nil {
		out.Size = stat.Size()
		err = core.ReadJSONFile(o.backupPath(id, infoEnd), &out.Info)
	}
	if errors.Is(err, fs.ErrNotExist) {
		err = core.Refusef(404, "not_found", "The file of this backup is not on this host any more")
	}
	if err == nil {
		core.WriteJSON(w, 200, out)
	}
	return err
}

func (o *Ops) receiveBackup(w http.ResponseWriter, r *http.Request, id string) error {
	var in backupFile
	var info backupInfo
	err := json.NewDecoder(r.Body).Decode(&in)
	if err == nil {
		err = json.Unmarshal(in.Info, &info)
	}
	if err == nil && in.Size < 1 {
		err = errors.New("size_bytes must be positive")
	}
	if err != nil {
		return core.Refusef(400, "invalid_request", "%v", err)
	}
	info.Received = in.Size
	n, err := o.reserveBackup(id, info)
	if err == nil {
		core.WriteJSON(w, 200, map[string]int64{"received_bytes": n})
	}
	return err
}

func writing() error {
	return core.Refusef(409, "operation_running", "A part of this backup is still arriving")
}

// reserveBackup returns how many bytes are here.
func (o *Ops) reserveBackup(id string, info backupInfo) (int64, error) {
	if _, taken := o.receiving.LoadOrStore(id, true); taken {
		return 0, writing()
	}
	defer o.receiving.Delete(id)
	o.dropOldReceived()
	archive, partial := o.backupPath(id, archiveEnd), o.backupPath(id, partialEnd)
	var known backupInfo
	err := core.ReadJSONFile(o.backupPath(id, infoEnd), &known)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	if err == nil {
		if known.Received == 0 { // it was made here
			return info.Received, nil
		}
		if reflect.DeepEqual(known, info) {
			for _, path := range []string{archive, partial} {
				if stat, err := os.Stat(path); err == nil {
					now := time.Now()
					return stat.Size(), os.Chtimes(path, now, now)
				}
			}
		}
	}
	if err := o.removeBackup(id); err != nil {
		return 0, err
	}
	need := info.Received>>20 + keepFreeMB
	tooFull := core.Refusef(507, "not_enough_disk", "The files need %s, and %d GB must stay free on this host", size(info.Received), keepFreeMB>>10)
	if _, free, err := core.DiskSpace(filepath.Dir(archive)); err != nil {
		return 0, err
	} else if free < need {
		return 0, tooFull
	}
	f, err := os.OpenFile(partial, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	// Take the space now. The flag 1 keeps the length, which says how much is here.
	err = syscall.Fallocate(int(f.Fd()), 1, 0, info.Received)
	if err == nil || errors.Is(err, syscall.EOPNOTSUPP) || errors.Is(err, syscall.ENOSYS) {
		err = core.WriteJSONFile(o.backupPath(id, infoEnd), info)
	}
	if err != nil {
		if errors.Is(err, syscall.ENOSPC) {
			err = tooFull
		}
		return 0, errors.Join(err, o.removeBackup(id))
	}
	return 0, nil
}

func (o *Ops) writeBackupChunk(w http.ResponseWriter, r *http.Request, id string) error {
	offset, err := strconv.ParseInt(r.Header.Get("Upload-Offset"), 10, 64)
	if err != nil {
		return core.Refusef(400, "invalid_request", "Upload-Offset is not a number")
	}
	n, err := o.appendBackup(id, offset, r.Body)
	if err != nil {
		return err
	}
	w.Header().Set("Upload-Offset", fmt.Sprint(n))
	w.WriteHeader(204)
	return nil
}

// appendBackup returns how many bytes are here afterwards. The last one makes
// the backup complete.
func (o *Ops) appendBackup(id string, offset int64, in io.Reader) (int64, error) {
	if _, taken := o.receiving.LoadOrStore(id, true); taken {
		return 0, writing()
	}
	defer o.receiving.Delete(id)
	var info backupInfo
	err := core.ReadJSONFile(o.backupPath(id, infoEnd), &info)
	partial := o.backupPath(id, partialEnd)
	var f *os.File
	if err == nil {
		f, err = os.OpenFile(partial, os.O_WRONLY|os.O_APPEND, 0)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return 0, core.Refusef(404, "not_found", "Nothing of this backup is expected here")
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if stat.Size() != offset {
		return 0, core.Refusef(409, "offset_mismatch", "The backup is at %d", stat.Size())
	}
	n, err := io.Copy(f, io.LimitReader(in, info.Received-offset))
	if n += offset; err != nil || n < info.Received {
		if errors.Is(err, syscall.ENOSPC) {
			return n, core.Refusef(507, "not_enough_disk", "The disk of this host is full")
		}
		return n, err
	}
	if extra, _ := io.ReadFull(in, make([]byte, 1)); extra > 0 {
		return 0, errors.Join(core.Refusef(413, "too_large", "More bytes than announced"), f.Truncate(offset))
	}
	if err := f.Sync(); err != nil {
		return n, err
	}
	return n, os.Rename(partial, o.backupPath(id, archiveEnd))
}

// removeBackup deletes everything of a backup. That it is gone is no error.
func (o *Ops) removeBackup(id string) (err error) {
	// The info goes last, because without it nobody would look for the rest.
	for _, end := range []string{partialEnd, archiveEnd, filesEnd, infoEnd} {
		if e := os.Remove(o.backupPath(id, end)); e != nil && !errors.Is(e, fs.ErrNotExist) {
			err = errors.Join(err, e)
		}
	}
	return err
}

// dropReceived deletes a backup after its use if it came from another host.
func (o *Ops) dropReceived(ctx context.Context, id string) {
	if ctx.Err() != nil {
		return // the agent stops, and looks again later
	}
	var i backupInfo
	if err := core.ReadJSONFile(o.backupPath(id, infoEnd), &i); err == nil && i.Received > 0 {
		_ = o.removeBackup(id) // or dropOldReceived does it
	}
}

// dropOldReceived deletes what came from another host and was never used.
func (o *Ops) dropOldReceived() {
	list, _ := filepath.Glob(o.backupPath("*", infoEnd))
	for _, f := range list {
		id := strings.TrimSuffix(filepath.Base(f), infoEnd)
		var i backupInfo
		if err := core.ReadJSONFile(f, &i); err != nil || i.Received == 0 {
			continue
		}
		last, err := os.Stat(o.backupPath(id, partialEnd))
		if err != nil {
			last, err = os.Stat(o.backupPath(id, archiveEnd))
		}
		if err != nil || time.Since(last.ModTime()) > keepReceived {
			_ = o.removeBackup(id)
		}
	}
}

// deployedBackup is the part of a deploy that fills the new volume.
type deployedBackup struct {
	ID       string `json:"id"`
	Revision int    `json:"revision"`
}

// fillVolume puts the files of a backup into a new volume.
func (o *Ops) fillVolume(ctx context.Context, r Record, from deployedBackup) (string, error) {
	info, err := o.wholeBackup(from.ID)
	if err != nil {
		return "", err
	}
	if info.Software != r.Spec.Software {
		return "", core.Failf("command_failed", "The backup is of a %s server", info.Software)
	}
	if err := o.roomFor(ctx, info.Size); err != nil {
		return "", err
	}
	if err := o.files.Unpack(ctx, r.volume(), o.backupPath(from.ID, archiveEnd)); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", core.Failf("archive_invalid", "The backup cannot be unpacked: %v", err)
	}
	for _, op := range []string{"swap", "clean"} {
		if _, err := o.files.Do(ctx, r.volume(), volume.Request{Op: op}, nil); err != nil {
			return "", engineError(err)
		}
	}
	return size(info.Size), o.store.setPlugins(r.Spec.VolumeName, PluginState{Revision: from.Revision, Files: info.Plugins.Files})
}
