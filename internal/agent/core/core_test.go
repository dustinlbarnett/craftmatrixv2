package core

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	opOne = "00000000-0000-4000-8000-000000000001"
	opTwo = "00000000-0000-4000-8000-000000000002"
)

func plan(instance string, run func(context.Context, *Progress) (map[string]any, error)) func() (*Plan, error) {
	return func() (*Plan, error) {
		return &Plan{InstanceID: instance, Action: "stop", Steps: []string{"a", "b"}, Run: run}, nil
	}
}

func code(t *testing.T, err error, want string) {
	t.Helper()
	var r *RequestError
	if !errors.As(err, &r) || r.Code != want {
		t.Errorf("got %v, want %s", err, want)
	}
}

func TestOperations(t *testing.T) {
	dir, ctx := t.TempDir(), context.Background()
	s, err := OpenOperations(dir)
	if err != nil {
		t.Fatal(err)
	}
	go1 := make(chan bool)
	slow := plan("i", func(ctx context.Context, p *Progress) (map[string]any, error) {
		return nil, p.Step("a", func() (string, error) { <-go1; return "", Failf("stop_timeout", "too slow") })
	})
	if _, created, err := s.Start(ctx, opOne, []byte(`{"instance_id":"i","b":2}`), slow); !created || err != nil {
		t.Fatal(created, err)
	}
	// The same request again, written differently, is not a second operation.
	if o, created, err := s.Start(ctx, opOne, []byte(`{ "b":2, "instance_id":"i" }`), slow); created || err != nil || o.ID != opOne {
		t.Error("repeated request:", o, created, err)
	}
	_, _, err = s.Start(ctx, opOne, []byte(`{"a":2}`), slow)
	code(t, err, "operation_mismatch")
	_, _, err = s.Start(ctx, opTwo, []byte(`{"instance_id":"i"}`), slow)
	code(t, err, "instance_busy")
	code(t, s.Hold(), "operation_running")
	if err := s.Acknowledge(opOne); err == nil {
		t.Error("a running operation was deleted")
	}

	// What an agent finds after it was killed at this point.
	again, err := OpenOperations(dir)
	if err != nil {
		t.Fatal(err)
	}
	if o, err := again.Get(ctx, opOne, 0, 0); err != nil || o.State != "failed" || o.Error == nil || o.Error.Code != "agent_restarted" {
		t.Error("after a restart:", o, err)
	}

	now, _ := s.Get(ctx, opOne, 0, 0)
	go func() { time.Sleep(50 * time.Millisecond); close(go1) }()
	o, err := s.Get(ctx, opOne, now.Revision, 5*time.Second)
	if err != nil || o.Revision <= now.Revision {
		t.Error("waiting for news:", o, err)
	}
	s.Wait()
	if err := s.Hold(); err != nil {
		t.Error(err)
	}
	_, _, err = s.Start(ctx, opTwo, []byte(`{"instance_id":"x"}`), slow)
	code(t, err, "instance_busy")
	s.Release()
	o, _ = s.Get(ctx, opOne, 0, 0)
	if o.State != "failed" || o.Error.Code != "stop_timeout" || o.Steps[0].State != "failed" || o.Steps[1].State != "skipped" {
		t.Error("the end:", o)
	}
	if err := s.Acknowledge(opOne); err != nil {
		t.Error(err)
	}
	_, err = s.Get(ctx, opOne, 0, 0)
	code(t, err, "not_found")
}

func TestCheckLinux(t *testing.T) {
	for v, want := range map[string]string{"ubuntu 22.04": "pass", "ubuntu 24.04": "pass", "ubuntu 26.04": "pass", "ubuntu 25.10": "fail", "ubuntu 25.04": "fail",
		"ubuntu 20.04": "fail", "debian 12": "pass", "debian 13": "pass", "debian 11": "fail", "rocky 9.6": "pass", "rocky 10.1": "pass", "rocky 8.10": "fail", "arch ": "fail"} {
		id, version, _ := strings.Cut(v, " ")
		if c := CheckLinux(map[string]string{"ID": id, "VERSION_ID": version, "PRETTY_NAME": v}); c.Result != want {
			t.Errorf("%s: %s", v, c.Result)
		}
	}
}

func TestParseListeners(t *testing.T) {
	got := parseListeners([]byte(`  sl  local_address rem_address   st
   0: 0100007F:1F90 00000000:0000 0A 0
   1: 00000000:24E3 00000000:0000 0A 0
   2: 0200000A:0016 0100000A:C350 01 0
   3: 00000000000000000000000001000000:0050 00000000000000000000000000000000:0000 0A 0
   4: 00000000000000000000000000000000:0051 00000000000000000000000000000000:0000 0A 0
`), "0A")
	if want := []Listener{{8080, true}, {9443, false}, {80, true}, {81, false}}; !slices.Equal(got, want) {
		t.Error(got)
	}
}

func TestNetworkConfig(t *testing.T) {
	at := func(s string) *string { return &s }
	good := func() NetworkConfig {
		return NetworkConfig{"r", "10.213.0.1", "10.213.0.0/24", []Peer{{"b", "k2", at("b.example:51820"), "10.213.0.2"}, {"c", "k3", at("[fd00::1]:51820"), "10.213.0.3"}, {"d", "k4", nil, "10.213.0.4"}},
			&ControlPlane{"k5", "panel.example:51821", "10.213.0.254", []string{"10.213.0.5"}}}
	}
	if err := good().Validate(); err != nil {
		t.Error(err)
	}
	for name, change := range map[string]func(*NetworkConfig){
		"a public range":            func(c *NetworkConfig) { c.Subnet = "8.8.8.0/24" },
		"a huge range":              func(c *NetworkConfig) { c.Subnet = "10.0.0.0/8" },
		"an own address away":       func(c *NetworkConfig) { c.OwnAddress = "10.0.0.1" },
		"a peer away":               func(c *NetworkConfig) { c.Peers[0].Address = "192.168.0.1" },
		"a peer with a range":       func(c *NetworkConfig) { c.Peers[0].Address = "10.213.0.0/25" },
		"an address twice":          func(c *NetworkConfig) { c.Peers[1].Address = "10.213.0.2" },
		"a key twice":               func(c *NetworkConfig) { c.Peers[1].PublicKey = "k2" },
		"an endpoint, no port":      func(c *NetworkConfig) { c.Peers[0].Endpoint = at("b.example") },
		"a control plane, no port":  func(c *NetworkConfig) { c.ControlPlane.Endpoint = "panel.example" },
		"a control plane as a host": func(c *NetworkConfig) { c.ControlPlane.PublicKey = "k2" },
		"a relayed host twice":      func(c *NetworkConfig) { c.ControlPlane.Relay[0] = "10.213.0.4" },
		"a relayed host away":       func(c *NetworkConfig) { c.ControlPlane.Relay[0] = "10.0.0.1" },
		"no revision":               func(c *NetworkConfig) { c.Revision = "" },
	} {
		c := good()
		change(&c)
		if c.Validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
