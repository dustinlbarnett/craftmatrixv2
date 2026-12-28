package hosts

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"craftmatrix/internal/hosts/hoststest"
	"craftmatrix/pkg/enroll"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// firewalled is a host that only opens connections. Its mock agent is reached
// through its end of the WireGuard connection and in no other way.
type firewalled struct {
	id, token, address string
	key                wgtypes.Key
	net                *netstack.Net
}

func freeUDP(t *testing.T) int {
	c, err := net.ListenPacket("udp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port
}

func (f *fixture) addFirewalled(t *testing.T, name string) *firewalled {
	t.Helper()
	out := f.Must(t, "POST", "/hosts", obj{"name": name, "network_mode": "wireguard", "behind_firewall": true})
	h := out["host"].(obj)
	key, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	return &firewalled{id: h["id"].(string), token: out["token"].(string), address: h["private_address"].(string), key: key}
}

func (h *firewalled) registration(t *testing.T) obj {
	token, err := enroll.ParseToken(h.token)
	if err != nil {
		t.Fatal(err)
	}
	key := h.key.PublicKey().String()
	return obj{"host_id": h.id, "public_key": key, "proof": enroll.WireGuardProof(token.Secret, h.id, key)}
}

// connect starts WireGuard and the agent on the host.
func (h *firewalled) connect(t *testing.T, f *fixture) {
	t.Helper()
	stack, n, err := netstack.CreateNetTUN([]netip.Addr{netip.MustParseAddr(h.address)}, nil, 1420)
	if err != nil {
		t.Fatal(err)
	}
	h.net = n
	panel, _ := base64.StdEncoding.DecodeString(f.tunnel.PublicKey())
	dev := device.NewDevice(stack, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	if err := dev.IpcSet(fmt.Sprintf("private_key=%s\npublic_key=%s\nendpoint=127.0.0.1:%d\npersistent_keepalive_interval=1\nallowed_ip=10.213.0.0/24\n",
		hex.EncodeToString(h.key[:]), hex.EncodeToString(panel), f.WireguardListen)); err != nil {
		t.Fatal(err)
	}
	if err := dev.Up(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dev.Down() })
	port := hoststest.FreePort(t)
	hoststest.Start(t, port, h.token)
	l, err := n.ListenTCP(&net.TCPAddr{Port: 9443})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			in, err := l.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port))
			if err != nil {
				in.Close()
				continue
			}
			go func() { io.Copy(out, in); out.Close() }()
			go func() { io.Copy(in, out); in.Close() }()
		}
	}()
}

func TestHostsBehindAFirewall(t *testing.T) {
	f := setup(t, func(c *Config) { c.WireguardListen = freeUDP(t); c.OfflineAfter = 5 * time.Second })
	open, _ := f.online(t, "open", "wireguard")
	a, b := f.addFirewalled(t, "alpha"), f.addFirewalled(t, "beta")

	h := f.host(t, a.id)
	if n := h["network"].(obj); h["agent_address"] != a.address || n["behind_firewall"] != true || n["endpoint"] != nil {
		t.Errorf("got %v", h)
	}
	command := f.Must(t, "GET", "/hosts/"+a.id+"/install-command", nil)["command"].(string)
	if want := " --subnet 10.213.0.0/24 --address " + a.address + " --control-plane-wireguard panel.example:51821 --control-plane-wireguard-key " + f.tunnel.PublicKey(); !strings.HasSuffix(command, want) {
		t.Errorf("got %s\nwant the end %s", command, want)
	}

	// Only the host with the token can name its key.
	wrong := a.registration(t)
	wrong["public_key"] = b.key.PublicKey().String()
	f.Fails(t, "enrollment_failed", "POST", "/install/wireguard-key", wrong)
	for _, x := range []*firewalled{a, b} {
		f.Must(t, "POST", "/install/wireguard-key", x.registration(t))
		x.connect(t, f)
	}
	f.wait(t, a.id, "online")
	f.wait(t, b.id, "online")
	f.Fails(t, "enrollment_failed", "POST", "/install/wireguard-key", a.registration(t)) // the token is used

	lists := func() map[string]networkConfig {
		n, err := f.networks(context.Background(), f.Pool)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	current := func(id string) bool { return f.host(t, id)["network"].(obj)["up_to_date"] == true }
	hoststest.Eventually(t, "everybody to have the list", func() bool { return current(open) && current(a.id) && current(b.id) })
	n := lists()
	if p := n[a.id]; p.Panel == nil || fmt.Sprint(p.Panel.Relay) != "["+b.address+"]" || p.Panel.Address != "10.213.0.254" || len(p.Peers) != 1 || p.Peers[0].HostID != open || p.Peers[0].Endpoint == nil {
		t.Errorf("got %+v", p)
	}
	if p := n[open]; p.Panel != nil || len(p.Peers) != 2 || p.Peers[0].Endpoint != nil {
		t.Errorf("got %+v", p)
	}
	// An agent from before would refuse hosts without an endpoint, and then
	// also miss every other change.
	old := networksFor(t, f, open)
	if b, _ := json.Marshal(old); len(old.Peers) != 0 || bytes.Contains(b, []byte("control_plane")) {
		t.Errorf("got %s", b)
	}

	// The control plane passes packets on between the two.
	l, err := b.net.ListenTCP(&net.TCPAddr{Port: 25600})
	if err != nil {
		t.Fatal(err)
	}
	sent := bytes.Repeat([]byte("craftmatrix"), 200_000)
	go func() {
		c, err := l.Accept()
		if err == nil {
			c.Write(sent)
			c.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, err := a.net.DialContext(ctx, "tcp", b.address+":25600")
	if err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(20 * time.Second))
	if got, err := io.ReadAll(c); err != nil || !bytes.Equal(got, sent) {
		t.Errorf("got %d of %d bytes: %v", len(got), len(sent), err)
	}

	// Another address reaches the hosts without a new installation.
	f.Fails(t, "invalid_request", "PUT", "/wireguard-settings", obj{"panel_endpoint": "panel.example:99999"})
	f.Must(t, "PUT", "/wireguard-settings", obj{"panel_endpoint": "direct.example:4000", "subnet": "10.213.0.0/24"})
	hoststest.Eventually(t, "the new endpoint", func() bool { return lists()[a.id].Panel.Endpoint == "direct.example:4000" && current(a.id) })
	if s := f.Must(t, "PUT", "/wireguard-settings", obj{"panel_endpoint": nil}); s["panel_endpoint"] != "panel.example:51821" {
		t.Errorf("got %v", s)
	}

	// A removed host cannot connect any more.
	f.Must(t, "DELETE", "/hosts/"+b.id, nil)
	hoststest.Eventually(t, "the smaller list", func() bool { return len(lists()[a.id].Panel.Relay) == 0 && current(a.id) })
	short, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	if c, err := f.tunnel.DialContext(short, "tcp", b.address+":9443"); err == nil {
		c.Close()
		t.Error("a removed host is still connected")
	}
}

// networksFor is the list of a host whose agent is from before this feature.
func networksFor(t *testing.T, f *fixture, id string) networkConfig {
	t.Helper()
	tx, err := f.Pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(context.Background(), `UPDATE hosts SET passive_peers = false WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	n, err := f.networks(context.Background(), tx)
	if err != nil {
		t.Fatal(err)
	}
	return n[id]
}

func TestFirewallSettingOfAHost(t *testing.T) {
	f := setup(t, nil)
	f.Fails(t, "invalid_request", "POST", "/hosts", obj{"name": "x", "network_mode": "wireguard"})
	f.Fails(t, "invalid_request", "POST", "/hosts", obj{"name": "x", "network_mode": "shared", "behind_firewall": true})
	f.Fails(t, "invalid_request", "POST", "/hosts", obj{"name": "x", "network_mode": "wireguard", "behind_firewall": true, "wireguard_endpoint": "a:1"})
	h := f.addFirewalled(t, "alpha")
	at := "/hosts/" + h.id
	f.Must(t, "PUT", "/wireguard-settings", obj{"subnet": "10.99.0.0/24"})
	if got := f.host(t, h.id); got["agent_address"] != "10.99.0.1" || got["private_address"] != "10.99.0.1" {
		t.Errorf("got %v", got)
	}
	f.Fails(t, "invalid_request", "PATCH", at, obj{"behind_firewall": false}) // where would it be?
	f.Must(t, "PATCH", at, obj{"behind_firewall": false, "agent_address": "192.0.2.7"})
	f.Fails(t, "enrollment_failed", "POST", "/install/wireguard-key", h.registration(t))
	if n := f.Must(t, "PATCH", at, obj{"wireguard_endpoint": "192.0.2.7:4000"})["network"].(obj); n["endpoint"] != "192.0.2.7:4000" {
		t.Errorf("got %v", n)
	}
	if n := f.Must(t, "PATCH", at, obj{"behind_firewall": true})["network"].(obj); n["endpoint"] != nil || n["behind_firewall"] != true {
		t.Errorf("got %v", n)
	}
}
