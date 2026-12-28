package ops

import (
	"bufio"
	"context"
	"io"
	"net"
	"testing"
	"time"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/ops/engine"
)

func TestPingAddress(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			r := bufio.NewReader(c)
			n, _ := readVarint(r)
			io.CopyN(io.Discard, r, int64(n)+2) // the handshake, and the request
			text := `{"version":{"name":"Paper 26.3"},"players":{"max":20,"online":3}}`
			body := append(putVarint([]byte{0}, uint32(len(text))), text...)
			c.Write(append(putVarint(nil, uint32(len(body))), body...))
			c.Close()
		}
	}()
	got, err := pingAddress(context.Background(), l.Addr().String(), time.Second)
	if want := (answer{"Paper 26.3", core.Players{Online: 3, Max: 20}}); err != nil || got != want {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestAddress(t *testing.T) {
	port := 25570
	for _, x := range []struct {
		rootless bool
		bind     string
		want     string
	}{
		{false, "none", "172.18.0.5:25565"},
		{false, "public", "172.18.0.5:25565"},
		{true, "none", ""},
		{true, "public", "127.0.0.1:25570"},
		{true, "private", "10.0.0.7:25570"},
	} {
		o := &Ops{Options: Options{PrivateAddress: func() (string, error) { return "10.0.0.7", nil }}}
		o.info.Info, o.info.at = engine.Info{Rootless: x.rootless}, time.Now()
		var r Record
		if r.Spec.Network.Bind = x.bind; x.bind != "none" {
			r.Spec.Network.HostPort = &port
		}
		var c engine.Container
		c.NetworkSettings.Networks = map[string]struct{ IPAddress string }{"a": {}, "b": {"172.18.0.5"}}
		if got := o.address(context.Background(), r, c); got != x.want {
			t.Errorf("rootless %v, %s: got %q, want %q", x.rootless, x.bind, got, x.want)
		}
	}
}
