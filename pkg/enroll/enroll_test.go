package enroll

import (
	"errors"
	"testing"
	"time"
)

// An agent that restarts continues with the certificate it saved, and never
// uses one that it could not save.
func TestAgentRestoresSavedIdentity(t *testing.T) {
	ca, err := NewCA()
	if err != nil {
		t.Fatal(err)
	}
	a, err := NewAgent(NewToken("host-1", ca.Cert))
	if err != nil {
		t.Fatal(err)
	}
	install := func(a *Agent) error {
		csr, err := a.Request()
		if err != nil {
			t.Fatal(err)
		}
		der, err := ca.SignAgent(csr, "host-1")
		if err != nil {
			t.Fatal(err)
		}
		return a.Install([]byte(CertPEM(der)), []byte(CertPEM(ca.Cert.Raw)))
	}

	full := errors.New("disk is full")
	a.Save = func(Identity) error { return full }
	if err := install(a); !errors.Is(err, full) || a.Enrolled() {
		t.Fatal("agent used a certificate it could not store", err)
	}
	var saved Identity
	a.Save = func(id Identity) error { saved = id; return nil }
	if err := install(a); err != nil || !a.Enrolled() {
		t.Fatal(err)
	}

	b, err := LoadAgent(saved)
	if err != nil {
		t.Fatal(err)
	}
	if !b.Enrolled() || b.HostID() != "host-1" {
		t.Fatal("restored agent is not enrolled")
	}
	if at, ok := b.ExpiresAt(); !ok || time.Until(at) < AgentCertLife-time.Hour {
		t.Fatal(at, ok)
	}
	if err := install(b); err != nil {
		t.Fatal("restored agent cannot renew:", err)
	}
}
