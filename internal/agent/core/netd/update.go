package netd

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"craftmatrix/internal/agent/core"
	"craftmatrix/pkg/enroll"
)

// UpdateCommand is the hidden command that installs a stored update. It runs
// in a unit of its own, because an update restarts both services, and this
// one may not write outside its folder.
const (
	UpdateCommand = "apply-update"
	UpdateUnit    = "craftmatrix-update.service"
)

// updates is the state of the helper's part in an update.
type updates struct {
	sync.Mutex            // for the file with the last update
	busy       sync.Mutex // one request at a time

	// Tests replace these. Otherwise systemd does the work.
	start  func() error
	active func() bool
}

// StagedAgent is the program of the last update.
func StagedAgent(stateDir string) string { return filepath.Join(core.UpdateDir(stateDir), "agent") }

func lastUpdatePath(stateDir string) string {
	return filepath.Join(core.UpdateDir(stateDir), "last.json")
}

// ReadUpdate returns the last update, or nil if there was none.
func ReadUpdate(stateDir string) (*core.Update, error) {
	var u core.Update
	if err := core.ReadJSONFile(lastUpdatePath(stateDir), &u); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return &u, nil
}

func WriteUpdate(stateDir string, u core.Update) error {
	return core.WriteJSONFile(lastUpdatePath(stateDir), u)
}

func (h *Helper) lastUpdate() *core.Update {
	h.updates.Lock()
	defer h.updates.Unlock()
	u, err := ReadUpdate(h.StateDir)
	if err == nil && u != nil && u.State == "running" && !h.updateActive() {
		// It may have ended just now. Otherwise the host stopped in the middle.
		if u, err = ReadUpdate(h.StateDir); err == nil && u.State == "running" {
			text := "The host stopped during the update. Try again, or run the install command on the host"
			u.State, u.Message = "failed", &text
			err = WriteUpdate(h.StateDir, *u)
		}
	}
	if err != nil {
		slog.Error("the state of the last update", "error", err)
	}
	return u
}

func (h *Helper) updateActive() bool {
	if h.updates.active != nil {
		return h.updates.active()
	}
	return exec.Command("systemctl", "is-active", "--quiet", UpdateUnit).Run() == nil
}

func (h *Helper) startUpdate() error {
	if h.updates.start != nil {
		return h.updates.start()
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	_, err = run(context.Background(), "", "systemd-run", "--quiet", "--collect", "--unit="+UpdateUnit,
		"--description=Update of the CraftMatrix host agent", self, UpdateCommand)
	return err
}

// update checks a new agent program and starts its installation. The agent
// that passes it on is not trusted: only the control plane's signature counts.
func (h *Helper) update(w http.ResponseWriter, r *http.Request) {
	if err := h.takeUpdate(w, r); err != nil {
		slog.Error("an update was not started", "error", err)
		core.WriteError(w, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (h *Helper) takeUpdate(w http.ResponseWriter, r *http.Request) error {
	refuse := func(text string) error { return core.Refusef(409, "update_refused", "%s", text) }
	if !h.updates.busy.TryLock() {
		return refuse("Another update is running on this host")
	}
	defer h.updates.busy.Unlock()
	http.NewResponseController(w).SetReadDeadline(time.Now().Add(5 * time.Minute)) // a slow disk

	ca, err := base64.StdEncoding.DecodeString(r.Header.Get(core.CAHeader))
	if err != nil {
		return refuse("The certificate of the control plane is damaged")
	}
	release, err := enroll.CheckRelease(r.URL.Query(), ca, h.Config.ControlPlaneCA, time.Now())
	if err != nil {
		return refuse("The host refused the update: " + err.Error())
	}
	if release.Arch != runtime.GOARCH {
		return refuse("The program is for " + release.Arch + ", but this host needs " + runtime.GOARCH)
	}
	if last := h.lastUpdate(); last != nil && last.State == "running" {
		return refuse("Another update is running on this host")
	} else if last != nil && last.ID == release.ID {
		return refuse("This update was already used")
	}
	if err := h.stage(r.Body, release.SHA256); err != nil {
		return err
	}

	// The lock keeps lastUpdate from looking before the unit is active.
	h.updates.Lock()
	defer h.updates.Unlock()
	u := core.Update{ID: release.ID, Version: release.Version, State: "running"}
	if err := WriteUpdate(h.StateDir, u); err != nil {
		return err
	}
	if err := h.startUpdate(); err != nil {
		text := "The update could not be started: " + err.Error()
		u.State, u.Message = "failed", &text
		return errors.Join(errors.New(text), WriteUpdate(h.StateDir, u))
	}
	slog.Info("an update of the agent begins", "from", core.Version, "to", release.Version)
	return nil
}

// stage stores the program where only root can change it.
func (h *Helper) stage(body io.Reader, want string) error {
	if err := os.MkdirAll(core.UpdateDir(h.StateDir), 0o700); err != nil {
		return err
	}
	path := StagedAgent(h.StateDir)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	sum := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, sum), io.LimitReader(body, core.MaxAgentSize))
	err = errors.Join(err, f.Close())
	if err == nil && hex.EncodeToString(sum.Sum(nil)) != want {
		err = core.Refusef(400, "hash_mismatch", "The program was damaged on its way to the host. Try again")
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}
