package ops

import (
	"fmt"
	"net"
	"reflect"
	"testing"

	"craftmatrix/internal/agent/ops/engine"
)

func portSpec(software, volume string, host int) Spec {
	s := Spec{Name: volume, Kind: "server", Software: software, VolumeName: volume, MinecraftVersion: new("1.26.71.1")}
	s.Network.Bind, s.Network.HostPort = "public", &host
	return s
}

func TestPublishedPorts(t *testing.T) {
	bind := func(s Spec) any {
		return s.container("id", "10.0.0.1", engine.Info{})["HostConfig"].(map[string]any)["PortBindings"]
	}
	want := map[string]any{"19132/tcp": []map[string]string{{"HostPort": "19140"}}, "19132/udp": []map[string]string{{"HostPort": "19140"}}}
	if got := bind(portSpec("bedrock", "a", 19140)); !reflect.DeepEqual(got, want) {
		t.Error(got)
	}
	java := portSpec("paper", "a", 25570)
	java.Network.Bind = "private"
	want = map[string]any{"25565/tcp": []map[string]string{{"HostPort": "25570", "HostIp": "10.0.0.1"}}}
	if got := bind(java); !reflect.DeepEqual(got, want) {
		t.Error(got)
	}
	java.Network.Bind = "none"
	if got := bind(java); got != nil {
		t.Error(got)
	}
}

func TestPortFree(t *testing.T) {
	// A port that is free for TCP, and then only taken for UDP.
	l, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	taken := l.Addr().(*net.TCPAddr).Port
	c, err := net.ListenPacket("udp", fmt.Sprintf(":%d", taken))
	l.Close()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	o := &Ops{store: &store{records: map[string]Record{"x": {ID: "x", Spec: portSpec("paper", "x", 19150)}}}}
	bedrock := portSpec("bedrock", "a", taken)
	if o.portFree(bedrock, nil, "") == nil {
		t.Error("another program has the UDP port")
	}
	if err := o.portFree(bedrock, &bedrock, ""); err != nil {
		t.Error("its own old container had it:", err)
	}
	if err := o.portFree(portSpec("paper", "a", taken), nil, ""); err != nil {
		t.Error("a Java server does not need UDP:", err)
	}
	if o.portFree(portSpec("bedrock", "a", 19150), nil, "") == nil {
		t.Error("a stopped server has this number")
	}
}
