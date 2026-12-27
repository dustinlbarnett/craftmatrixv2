package netd

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"craftmatrix/internal/agent/core"
	"craftmatrix/pkg/enroll"
)

func TestUpdate(t *testing.T) {
	ca, err := enroll.NewCA()
	if err != nil {
		t.Fatal(err)
	}
	started, active := 0, true
	var broken error
	h := &Helper{StateDir: t.TempDir(), Config: core.Config{ControlPlaneCA: enroll.Fingerprint(ca.Cert)}}
	h.updates.start = func() error { started++; return broken }
	h.updates.active = func() bool { return active }
	const program = "the new agent"
	sum := sha256.Sum256([]byte(program))
	send := func(signer *enroll.CA, id, arch, body string) string {
		t.Helper()
		q, err := signer.SignRelease(enroll.Release{ID: id, Version: "0.2.0", Arch: arch, SHA256: hex.EncodeToString(sum[:]), IssuedAt: time.Now().Unix()})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("PUT", "/update?"+q.Encode(), strings.NewReader(body))
		r.Header.Set(core.CAHeader, base64.StdEncoding.EncodeToString(signer.Cert.Raw))
		w := httptest.NewRecorder()
		h.update(w, r)
		var e struct{ Code string }
		json.Unmarshal(w.Body.Bytes(), &e)
		if w.Code != 202 && e.Code == "" {
			t.Errorf("answer %d without a code", w.Code)
		}
		return e.Code
	}
	want := func(what, got, code string) {
		t.Helper()
		if got != code {
			t.Errorf("%s: got %q, want %q", what, got, code)
		}
	}

	other, _ := enroll.NewCA()
	want("another control plane", send(other, "1", runtime.GOARCH, program), "update_refused")
	want("another processor", send(ca, "1", "mips", program), "update_refused")
	want("a changed program", send(ca, "1", runtime.GOARCH, "malware"), "hash_mismatch")
	if _, err := os.Stat(StagedAgent(h.StateDir)); err == nil || started != 0 || h.lastUpdate() != nil {
		t.Error("a refused update left something behind")
	}

	want("a good one", send(ca, "1", runtime.GOARCH, program), "")
	if b, _ := os.ReadFile(StagedAgent(h.StateDir)); string(b) != program || started != 1 || h.lastUpdate().State != "running" {
		t.Errorf("stored %q, started %d times, %v", b, started, h.lastUpdate())
	}
	want("a second one meanwhile", send(ca, "2", runtime.GOARCH, program), "update_refused")
	active = false // the host lost power
	if u := h.lastUpdate(); u.State != "failed" || u.Message == nil {
		t.Errorf("got %v", u)
	}
	want("the same one again", send(ca, "1", runtime.GOARCH, program), "update_refused")
	broken = errors.New("no systemd")
	want("one that does not start", send(ca, "3", runtime.GOARCH, program), "internal")
	if u := h.lastUpdate(); u.ID != "3" || u.State != "failed" {
		t.Errorf("got %v", u)
	}
	h.Config.ControlPlaneCA = ""
	want("a host without a known CA", send(ca, "4", runtime.GOARCH, program), "update_refused")
}

// The agent reads the last update through the socket.
func TestUpdateStatus(t *testing.T) {
	// Without a valid Listen, it cannot set a firewall rule on this machine.
	h := &Helper{StateDir: t.TempDir(), Config: core.Config{ControlPlaneCA: "x", Network: core.NetworkShared, Listen: "bad"}}
	socket := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	h.AgentUID = uint32(os.Getuid())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- h.Run(ctx, l, func() {}) }()
	defer func() { cancel(); <-done }()
	n, err := core.OpenNetwork(core.Config{HelperSocket: socket, StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if s, err := n.Helper(ctx); err != nil || !s.Updates || s.Update != nil {
		t.Errorf("got %v, %v", s, err)
	}
	if err := errors.Join(os.MkdirAll(core.UpdateDir(h.StateDir), 0o700), WriteUpdate(h.StateDir, core.Update{ID: "1", State: "succeeded"})); err != nil {
		t.Fatal(err)
	}
	if s, err := n.Helper(ctx); err != nil || s.Update == nil || s.Update.State != "succeeded" {
		t.Errorf("got %v, %v", s, err)
	}
}
