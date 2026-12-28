// Package tunnel is the control plane's end of the WireGuard connections with
// hosts behind a firewall. It only listens: the hosts connect to it, and it has
// no address of theirs to connect to. It runs inside the API without any rights
// on the machine, so it creates no network interface.
package tunnel

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"sync"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// Port is where the control plane listens. It is not WireGuard's usual port,
// because the control plane's machine can be a game host too.
const Port = 51821

// Tunnel is safe for concurrent use.
type Tunnel struct {
	key  wgtypes.Key
	port uint16

	mu    sync.Mutex
	own   netip.Addr
	dev   *device.Device // nil while there are no hosts
	stack *network
	hosts map[netip.Addr]wgtypes.Key
}

// New prepares a tunnel. It opens the port once there is a host for it.
func New(key [32]byte, port uint16) *Tunnel { return &Tunnel{key: key, port: port} }

// PublicKey is what the hosts know this control plane by.
func (t *Tunnel) PublicKey() string { return t.key.PublicKey().String() }

// Set makes the tunnel accept exactly these hosts, by address. Connections with
// hosts that stay are not interrupted. own is the control plane's address.
func (t *Tunnel) Set(own netip.Addr, hosts map[netip.Addr]string) error {
	want := map[netip.Addr]wgtypes.Key{}
	for a, k := range hosts {
		key, err := wgtypes.ParseKey(k)
		if err != nil {
			return fmt.Errorf("WireGuard key of %s: %w", a, err)
		}
		want[a] = key
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.dev != nil && (len(want) == 0 || own != t.own) {
		t.close()
	}
	if len(want) == 0 {
		return nil
	}
	var b strings.Builder
	if t.dev == nil {
		stack, err := newNetwork(own)
		if err != nil {
			return err
		}
		// Its messages are about packets that nobody waits for, such as those to
		// a host that is not connected.
		debug := func(f string, a ...any) { slog.Debug("WireGuard: " + fmt.Sprintf(f, a...)) }
		t.dev = device.NewDevice(stack, conn.NewDefaultBind(), &device.Logger{Verbosef: device.DiscardLogf, Errorf: debug})
		t.stack, t.own, t.hosts = stack, own, map[netip.Addr]wgtypes.Key{}
		fmt.Fprintf(&b, "private_key=%s\nlisten_port=%d\n", hex.EncodeToString(t.key[:]), t.port)
	}
	fresh := b.Len() > 0
	for a, k := range t.hosts {
		if want[a] != k {
			fmt.Fprintf(&b, "public_key=%s\nremove=true\n", hex.EncodeToString(k[:]))
		}
	}
	for a, k := range want {
		if t.hosts[a] != k {
			// The address is the only one that this host may use.
			fmt.Fprintf(&b, "public_key=%s\nreplace_allowed_ips=true\nallowed_ip=%s/32\n", hex.EncodeToString(k[:]), a)
		}
	}
	if b.Len() == 0 {
		return nil
	}
	err := t.dev.IpcSet(b.String())
	if err == nil && fresh {
		err = t.dev.Up()
	}
	if err != nil {
		t.close() // the next call starts again
		return fmt.Errorf("listening for hosts on UDP port %d: %w", t.port, err)
	}
	if fresh {
		slog.Info("listening for hosts behind a firewall", "udp_port", t.port, "address", own)
	}
	t.hosts = want
	return nil
}

func (t *Tunnel) close() {
	t.dev.Close()
	t.dev, t.stack, t.hosts = nil, nil, nil
}

// Close ends all connections.
func (t *Tunnel) Close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.dev != nil {
		t.close()
	}
}

// DialContext connects to a host's address in the WireGuard network. All its
// errors are those of a failed connection, like those of net.Dialer.
func (t *Tunnel) DialContext(ctx context.Context, _, addr string) (net.Conn, error) {
	to, err := netip.ParseAddrPort(addr)
	t.mu.Lock()
	stack := t.stack
	t.mu.Unlock()
	if err == nil && stack == nil {
		err = errors.New("no host behind a firewall is connected")
	}
	var c net.Conn
	if err == nil {
		c, err = stack.dial(ctx, to)
	}
	if err != nil {
		return nil, &net.OpError{Op: "dial", Net: "wireguard", Err: err}
	}
	return c, nil
}
