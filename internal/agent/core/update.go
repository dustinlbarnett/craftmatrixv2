package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"time"
)

// MaxAgentSize limits the agent program of an update.
const MaxAgentSize = 200 << 20

// UpdateTime is more than any update takes, including its way back.
const UpdateTime = 15 * time.Minute

// Update is how the last update of the agent went. The root helper keeps it.
type Update struct {
	ID      string  `json:"id"`
	Version string  `json:"version"`
	State   string  `json:"state"` // running, succeeded or failed
	Message *string `json:"message"`
}

// CAHeader passes the CA certificate from the agent to the root helper.
const CAHeader = "Craftmatrix-Ca"

// updating is true while an update is on its way through this process.
var updating atomic.Bool

// update stores the program first, so that a slow connection does not block
// operations, and hands it to the root helper. The agent has no right to
// replace itself, and the helper checks the signature on its own.
func (s *Server) update(w http.ResponseWriter, r *http.Request) {
	if !updating.CompareAndSwap(false, true) {
		WriteError(w, Refusef(409, "update_refused", "Another update is running on this host"))
		return
	}
	defer updating.Store(false)
	if err := s.passUpdate(r); err != nil {
		WriteError(w, err)
		return
	}
	slog.Info("an update of the agent begins", "version", r.URL.Query().Get("version"))
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) passUpdate(r *http.Request) error {
	if s.updateStatus(r.Context()) == nil {
		return Refusef(409, "update_refused", "This host cannot be updated from the console yet. Run the install command on it once more")
	}
	if _, free, err := DiskSpace(s.Config.StateDir); err == nil && free < 3*MaxAgentSize>>20 {
		return Refusef(507, "not_enough_disk", "The host needs %d MB of free disk space for an update", 3*MaxAgentSize>>20)
	}
	f, err := os.CreateTemp(s.Config.StateDir, ".update-*")
	if err != nil {
		return err
	}
	defer f.Close()
	if err := os.Remove(f.Name()); err != nil { // it stays readable until it is closed
		return err
	}
	n, err := io.Copy(f, io.LimitReader(r.Body, MaxAgentSize+1))
	if err != nil {
		return err
	}
	if n > MaxAgentSize {
		return Refusef(413, "too_large", "The program is larger than %d MB", MaxAgentSize>>20)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := s.Operations.Hold(); err != nil {
		return err
	}
	if err := s.Network.update(r.Context(), r.URL.Query(), s.id.CA().Raw, io.LimitReader(f, n)); err != nil {
		s.Operations.Release()
		return err
	}
	go s.holdDuringUpdate(s.base)
	return nil
}

// holdDuringUpdate refuses operations while the installation of an update can
// still restart the agent, also right after such a restart.
func (s *Server) holdDuringUpdate(ctx context.Context) {
	for end := time.Now().Add(UpdateTime); time.Now().Before(end); {
		h, err := s.Network.Helper(ctx)
		if err == nil {
			if h.Update == nil || h.Update.State != "running" {
				break
			}
			s.Operations.Hold()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
	s.Operations.Release()
}

// updateStatus is nil if the root helper installs no updates.
func (s *Server) updateStatus(ctx context.Context) any {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	h, err := s.Network.Helper(ctx)
	if err != nil || !h.Updates {
		return nil
	}
	return map[string]any{"arch": runtime.GOARCH, "last": h.Update}
}

// update sends the program to the root helper.
func (n *Network) update(ctx context.Context, release url.Values, ca []byte, program io.Reader) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, "http://helper/update?"+release.Encode(), program)
	if err != nil {
		return err
	}
	req.Header.Set(CAHeader, base64.StdEncoding.EncodeToString(ca))
	res, err := (&http.Client{Transport: n.client.Transport}).Do(req)
	if err != nil {
		return Refusef(502, "internal", "The root helper does not answer. Check the service craftmatrix-net: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusAccepted {
		return nil
	}
	e := RequestError{Status: res.StatusCode, Code: "internal", Message: "The root helper answered " + res.Status}
	json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&e)
	return &e
}

// UpdateDir is where the root helper keeps an update, inside its own folder.
func UpdateDir(helperDir string) string { return filepath.Join(helperDir, "update") }
