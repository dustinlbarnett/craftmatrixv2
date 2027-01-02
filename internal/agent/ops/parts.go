package ops

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/ops/volume"
)

// A person can look into a backup, and bring only some files back. Everything
// else on the server stays as it is.

// filesEnd is the list of what is in a backup, compressed.
const filesEnd = ".files"

// backupIndex returns the name of the file with the list, and makes it if the
// backup is from before the agent did that.
func (o *Ops) backupIndex(id string) (string, error) {
	o.indexing.Lock() // one at a time, because reading a large archive is work
	defer o.indexing.Unlock()
	list, missing := o.backupPath(id, filesEnd), core.Refusef(404, "not_found", "The file of this backup is not on this host any more")
	f, err := os.Open(o.backupPath(id, archiveEnd))
	if errors.Is(err, fs.ErrNotExist) {
		return "", missing
	} else if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := os.Stat(list); err == nil {
		return list, nil
	}
	x, err := volume.ReadIndex(f)
	if errors.Is(err, volume.ErrTooMany) {
		return "", core.Refusef(409, "too_large", "This backup has too many files to show them. It can still be restored as a whole, or downloaded")
	} else if err != nil {
		return "", core.Refusef(409, "archive_invalid", "The backup cannot be read: %v", err)
	}
	if err := o.writeIndex(id, x); err != nil {
		return "", err
	}
	if _, err := os.Stat(o.backupPath(id, archiveEnd)); err != nil { // deleted meanwhile
		os.Remove(list)
		return "", missing
	}
	return list, nil
}

func (o *Ops) writeIndex(id string, x *volume.Index) error {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	if err := errors.Join(json.NewEncoder(z).Encode(x), z.Close()); err != nil {
		return err
	}
	return core.WriteFile(o.backupPath(id, filesEnd), b.Bytes(), 0o600)
}

func (o *Ops) listBackup(w http.ResponseWriter, r *http.Request, id string) error {
	name, err := o.backupIndex(id)
	if err != nil {
		return err
	}
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/json")
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		_, err = io.Copy(w, f)
	} else if z, e := gzip.NewReader(f); e != nil {
		return e
	} else {
		_, err = io.Copy(w, z)
	}
	if err != nil {
		panic(http.ErrAbortHandler) // the answer has started, so cut it off
	}
	return nil
}

// planParts checks a request to bring some files back.
func (o *Ops) planParts(r Record, in request) error {
	if len(in.Files) == 0 {
		return core.Refusef(400, "invalid_request", "Choose at least one file")
	}
	if in.Player != "" && (r.Spec.proxy() || r.Spec.bedrock()) {
		return core.Refusef(400, "invalid_request", "Only Java servers keep a file for each player")
	}
	allowed, err := o.rules(r)
	if err != nil {
		return err
	}
	for i, f := range in.Files {
		if !volume.Clean(f.Path) {
			return notAllowed("This is not a path inside the server's data")
		}
		if err := allowed.free(f.To); err != nil {
			return err
		}
		for _, other := range in.Files[:i] {
			if inside(f.Path, other.Path) || inside(other.Path, f.Path) || inside(f.To, other.To) || inside(other.To, f.To) {
				return core.Refusef(400, "invalid_request", "%s is chosen twice", f.Path)
			}
		}
	}
	return nil
}

// inside reports whether p is the folder dir or in it.
func inside(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

// restored returns where the chosen files go.
func (a *attempt) restored() (out []string) {
	for _, f := range a.change.in.Files {
		out = append(out, f.To)
	}
	return out
}

// kept returns what stays as it is in a folder that comes back: what the
// platform manages now, and plugins that it managed then.
func (a *attempt) kept() (out []string, err error) {
	allowed, err := a.rules(a.rec)
	for p, x := range allowed {
		if x.access != accessFull {
			out = append(out, p)
		}
	}
	for _, f := range a.backup.Plugins.Files {
		for _, on := range []bool{true, false} {
			f.Enabled = on
			out = append(out, path.Join(a.rec.Spec.pluginDir(), f.onDisk()))
		}
	}
	slices.Sort(out)
	return slices.Compact(out), err
}

// checkParts refuses a file that was a plugin of the platform back then. Its
// list would not know about it.
func (a *attempt) checkParts() error {
	keep, err := a.kept()
	for _, p := range a.restored() {
		if volume.Covers(keep, p) {
			return core.Failf("command_failed", "%s was installed by the platform. Install it there again instead", p)
		}
	}
	return err
}

// restoreParts puts the unpacked files to use. The server may be running, and
// then the player whose files come back must not be on it: it would save over
// them, and only reads them when the player joins.
func (a *attempt) restoreParts(ctx context.Context) (string, error) {
	message, player := "", a.change.in.Player
	c, err := a.engine.Inspect(ctx, containerName(a.rec.ID))
	running := err == nil && (c.Up() || c.State.Status == "restarting")
	if player != "" && running {
		name, err := a.sendAway(ctx, player)
		if err != nil {
			return "", err
		}
		if name != "" {
			message = name + " was online and was disconnected for this"
		}
	}
	keep, err := a.kept()
	if err != nil {
		return "", err
	}
	_, err = a.files.Do(ctx, a.rec.volume(), volume.Request{Op: "swap_parts", Paths: a.restored(), Skip: keep}, nil)
	if r := (*volume.Refusal)(nil); errors.As(err, &r) {
		return "", core.Failf("command_failed", "%s", r.Message)
	} else if err != nil {
		return "", engineError(err)
	}
	if player != "" && running {
		name, err := a.playing(ctx, player)
		if err != nil {
			return "", err
		}
		if name != "" {
			return "", core.Failf("command_failed", "%s came back while the files were replaced. Ask them to wait for a moment, and try again", name)
		}
	}
	return message, nil
}

// playing returns the name of a player if they are on the server.
func (a *attempt) playing(ctx context.Context, id string) (string, error) {
	for _, command := range a.rec.Spec.gameCommand("list uuids") {
		out, err := a.rcon(ctx, containerName(a.rec.ID), command)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			break
		}
		if p, ok := javaOnline(out); ok {
			name := p.ids[strings.ToLower(id)]
			if name == "" && p.Online > len(p.ids) {
				break // the answer was cut off
			}
			return name, nil
		}
	}
	return "", core.Failf("command_failed", "The server does not say whether the player is online. Try again once it has started, or stop it first")
}

// sendAway disconnects a player and waits until the server has saved them. It
// returns their name if they were there.
func (a *attempt) sendAway(ctx context.Context, id string) (string, error) {
	name, err := a.playing(ctx, id)
	if err != nil || name == "" {
		return "", err
	}
	command := a.rec.Spec.gameCommand(kickCommand(name, "Your items are being restored from a backup. Join again in a minute"))[0]
	if _, err := a.rcon(ctx, containerName(a.rec.ID), command); err != nil {
		return "", engineError(err)
	}
	for range 10 {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(a.Poll):
		}
		if still, err := a.playing(ctx, id); err != nil {
			return "", err
		} else if still == "" {
			return name, nil
		}
	}
	return "", core.Failf("command_failed", "The server did not disconnect %s", name)
}
