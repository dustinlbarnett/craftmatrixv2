package ops

import (
	"maps"
	"net"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"craftmatrix/internal/agent/ops/engine"
)

// lanServer answers each packet with its name in front.
func lanServer(t *testing.T, name string) string {
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	go func() {
		b := make([]byte, 100)
		for {
			n, from, err := c.ReadFrom(b)
			if err != nil {
				return
			}
			c.WriteTo([]byte(name+" "+string(b[:n])), from)
		}
	}()
	return c.LocalAddr().String()
}

// lanAsk returns what comes back for a packet, in order.
func lanAsk(t *testing.T, r *lanRelay, game net.Conn, text string, answers int) []string {
	t.Helper()
	if _, err := game.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	var out []string
	b := make([]byte, 100)
	for range answers {
		game.SetReadDeadline(time.Now().Add(5 * time.Second))
		n, err := game.Read(b)
		if err != nil {
			t.Fatalf("after %q: %v", out, err)
		}
		out = append(out, string(b[:n]))
	}
	game.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	if n, err := game.Read(b); err == nil {
		t.Errorf("also got %q", b[:n])
	}
	slices.Sort(out)
	return out
}

func TestLANRelay(t *testing.T) {
	near := true
	r, err := newLANRelay("127.0.0.1:0", func(netip.Addr) bool { return near })
	if err != nil {
		t.Fatal(err)
	}
	game := func() net.Conn {
		c, err := net.Dial("udp4", r.games.LocalAddr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	one, two := game(), game()
	a, b := lanServer(t, "a"), lanServer(t, "b")
	lanAsk(t, r, one, "nobody", 0)
	r.set([]string{a, b})
	for i, want := range map[string][]string{"1": {"a 1", "b 1"}, "2": {"a 2", "b 2"}} {
		if got := lanAsk(t, r, one, i, 2); !slices.Equal(got, want) {
			t.Errorf("got %q", got)
		}
	}
	if got := lanAsk(t, r, two, "x", 2); !slices.Equal(got, []string{"a x", "b x"}) {
		t.Errorf("another game got %q", got)
	}
	r.mu.Lock()
	if len(r.paths) != 4 {
		t.Errorf("%d paths", len(r.paths))
	}
	r.mu.Unlock()
	r.set([]string{b})
	if got := lanAsk(t, r, one, "3", 1); !slices.Equal(got, []string{"b 3"}) {
		t.Errorf("without a: %q", got)
	}
	r.close()
	if n := len(slices.Collect(maps.Keys(r.paths))); n != 0 {
		t.Errorf("%d paths are left", n)
	}
}

func TestLANRelayIgnoresOutside(t *testing.T) {
	r, err := newLANRelay("127.0.0.1:0", func(netip.Addr) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	defer r.close()
	r.set([]string{lanServer(t, "a")})
	c, err := net.Dial("udp4", r.games.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	lanAsk(t, r, c, "hello", 0)
	if !inOwnNetwork(netip.MustParseAddr("127.0.0.1")) || inOwnNetwork(netip.MustParseAddr("198.51.100.7")) {
		t.Error("inOwnNetwork is wrong")
	}
}

func TestLANSpec(t *testing.T) {
	s := bedrockSpec()
	ports := func(e engine.Info) map[string]any {
		return s.container("id", "", e)["HostConfig"].(map[string]any)["PortBindings"].(map[string]any)
	}
	// The server itself always answers, because its status is empty otherwise.
	if !slices.Contains(s.env(), "ENABLE_LAN_VISIBILITY=true") || ports(engine.Info{Rootless: true})["7551/udp"] != nil {
		t.Error("it is on without being asked for")
	}
	s.Settings.LANVisible = new(true)
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(s.env(), "ENABLE_LAN_VISIBILITY=true") || ports(engine.Info{})["7551/udp"] != nil {
		t.Error("wrong with a normal engine")
	}
	// Only this host may reach it.
	if got := ports(engine.Info{Rootless: true})["7551/udp"]; !reflect.DeepEqual(got, []map[string]string{{"HostIp": "127.0.0.1", "HostPort": ""}}) {
		t.Errorf("got %v", got)
	}
	java := portSpec("paper", "a", 25570)
	java.Image, java.Settings.LANVisible = "x", new(true)
	if err := java.validate(); err == nil || !strings.Contains(err.Error(), "lan_visible") {
		t.Errorf("a Java server: %v", err)
	}
}

func TestLANAnnouncement(t *testing.T) {
	proxy := portSpec("velocity", "main-proxy", 25570)
	proxy.Kind, proxy.Image, proxy.Settings.LANVisible = "proxy", "x", new(true)
	if err := proxy.validate(); err != nil {
		t.Fatal(err)
	}
	if proxy.lan() || !proxy.announced() {
		t.Error("a proxy is announced, and does not answer on the port for Bedrock")
	}
	for motd, want := range map[string]string{
		"":                               "[MOTD]main-proxy[/MOTD][AD]25570[/AD]",
		"<#09add3>Our <b>island</b>":     "[MOTD]Our island[/MOTD][AD]25570[/AD]",
		"§aGreen[/MOTD][AD]1[/AD]\nhere": "[MOTD]Green/MOTDAD1/AD here[/MOTD][AD]25570[/AD]",
	} {
		if proxy.Settings.MOTD = new(motd); motd == "" {
			proxy.Settings.MOTD = nil
		}
		if got := proxy.announcement(); got != want {
			t.Errorf("%q: got %q", motd, got)
		}
	}

	// The game listens to this group and takes the sender as the address.
	list, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range list {
		from := lanSource(i)
		if !from.IsValid() {
			continue
		}
		game, err := net.ListenMulticastUDP("udp4", &i, net.UDPAddrFromAddrPort(javaLAN))
		if err != nil {
			t.Fatal(err)
		}
		defer game.Close()
		if err := announce(i, from, []string{"hello"}); err != nil {
			t.Fatal(err)
		}
		b := make([]byte, 100)
		game.SetReadDeadline(time.Now().Add(5 * time.Second))
		n, sender, err := game.ReadFromUDPAddrPort(b)
		if err != nil || string(b[:n]) != "hello" || sender.Addr().Unmap() != from {
			t.Errorf("got %q from %v and not %v: %v", b[:n], sender, from, err)
		}
		return
	}
	t.Skip("this machine is in no private network")
}
