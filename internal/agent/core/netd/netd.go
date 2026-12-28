// Package netd is the root helper. It keeps the firewall rule for backend
// ports in place, applies the list of hosts to the WireGuard interface
// craftmatrix0, and starts updates of the agent that the control plane signed.
// It touches nothing else, and takes requests only from the agent's user and
// root.
package netd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"craftmatrix/internal/agent/core"
	"craftmatrix/pkg/enroll"

	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/wgctrl"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

const (
	Interface  = "craftmatrix0"
	ListenPort = 51820
	StateDir   = "/var/lib/craftmatrix-net"
)

// NewKey creates the WireGuard key if there is none, and returns its public part.
func NewKey(stateDir string) (string, error) {
	k, err := loadKey(stateDir)
	if errors.Is(err, fs.ErrNotExist) {
		if k, err = wgtypes.GeneratePrivateKey(); err != nil {
			return "", err
		}
		err = core.WriteFile(filepath.Join(stateDir, "private.key"), []byte(k.String()+"\n"), 0o600)
	}
	if err != nil {
		return "", err
	}
	return k.PublicKey().String(), nil
}

func loadKey(stateDir string) (wgtypes.Key, error) {
	b, err := os.ReadFile(filepath.Join(stateDir, "private.key"))
	if err != nil {
		return wgtypes.Key{}, err
	}
	return wgtypes.ParseKey(strings.TrimSpace(string(b)))
}

// Helper is the running service.
type Helper struct {
	Config   core.Config
	StateDir string
	AgentUID uint32

	mu      sync.Mutex
	status  core.HelperStatus
	applied string // nft's own text of the rules
	panel   string // address of the control plane, if this host connects to it

	updates updates
}

// Run applies the stored state, answers on l and checks once a minute that
// nothing removed the firewall rule. ready is called after the first pass.
func (h *Helper) Run(ctx context.Context, l net.Listener, ready func()) error {
	h.refresh(ctx)
	ready()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		status := h.status
		h.mu.Unlock()
		status.Updates, status.Update = h.Config.ControlPlaneCA != "", h.lastUpdate()
		core.WriteJSON(w, 200, status)
	})
	mux.HandleFunc("PUT /update", h.update)
	mux.HandleFunc("PUT /network", h.put)
	go h.watchPanel(ctx)
	srv := &http.Server{Handler: mux, ReadTimeout: 10 * time.Second}
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				srv.Close()
				return
			case <-t.C:
				h.refresh(ctx)
			}
		}
	}()
	if err := srv.Serve(&guarded{l, h.AgentUID}); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// guarded drops connections from any user but the agent's and root.
type guarded struct {
	net.Listener
	uid uint32
}

func (g *guarded) Accept() (net.Conn, error) {
	for {
		c, err := g.Listener.Accept()
		if err != nil {
			return nil, err
		}
		uid, err := peerUID(c)
		if err == nil && (uid == 0 || uid == g.uid) {
			return c, nil
		}
		slog.Warn("refused a connection", "uid", uid, "error", err)
		c.Close()
	}
}

func peerUID(c net.Conn) (uint32, error) {
	u, ok := c.(*net.UnixConn)
	if !ok {
		return 0, errors.New("not a unix socket")
	}
	raw, err := u.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *unix.Ucred
	var cerr error
	if err := raw.Control(func(fd uintptr) { cred, cerr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) }); err != nil {
		return 0, err
	}
	if cerr != nil {
		return 0, cerr
	}
	return cred.Uid, nil
}

func (h *Helper) put(w http.ResponseWriter, r *http.Request) {
	var in core.NetworkConfig
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	err := dec.Decode(&in)
	if err == nil && h.Config.Network != core.NetworkWireGuard {
		err = errors.New("this host does not use WireGuard")
	}
	if err == nil && in.Subnet != h.Config.Subnet {
		err = fmt.Errorf("the list is for the range %s, but this host was installed for %s. Run the installer again with the new range", in.Subnet, h.Config.Subnet)
	}
	if err == nil {
		err = in.Validate()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err == nil {
		err = h.wireguard(r.Context(), in)
	}
	if err == nil {
		err = core.WriteJSONFile(filepath.Join(h.StateDir, "network.json"), in)
	}
	if err != nil {
		slog.Error("the list of hosts was not applied", "error", err)
		core.WriteJSON(w, 422, map[string]string{"message": err.Error()})
		return
	}
	h.status.Revision, h.status.NetworkError = in.Revision, ""
	slog.Info("applied the list of hosts", "revision", in.Revision, "hosts", len(in.Peers))
	w.WriteHeader(204)
}

// refresh repairs what is missing, for example after another program cleared
// all firewall rules, or a name that could not be looked up at boot.
func (h *Helper) refresh(ctx context.Context) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.status.FirewallError = text(h.firewall(ctx))
	if h.Config.Network != core.NetworkWireGuard {
		return
	}
	var in core.NetworkConfig
	err := core.ReadJSONFile(filepath.Join(h.StateDir, "network.json"), &in)
	if errors.Is(err, fs.ErrNotExist) {
		return // no list yet
	}
	if err == nil {
		err = in.Validate()
	}
	if err == nil && (h.status.NetworkError != "" || h.status.Revision == "" || !interfaceUp(in.OwnAddress)) {
		if err = h.wireguard(ctx, in); err == nil {
			h.status.Revision = in.Revision
		}
	}
	h.status.NetworkError = text(err)
}

// The control plane cannot open the connection again, for example after its own
// restart. This host only notices that it is gone by sending something, and
// WireGuard then connects again after 15 seconds without an answer. If that
// does not help, the name may lead to another address by now.
const (
	panelEvery = 5 * time.Second
	panelLost  = 2 * time.Minute
)

func (h *Helper) watchPanel(ctx context.Context) {
	t := time.NewTicker(panelEvery)
	defer t.Stop()
	seen := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		h.mu.Lock()
		panel := h.panel
		h.mu.Unlock()
		if panel == "" || PanelAnswers(ctx, panel) {
			seen = time.Now()
		} else if time.Since(seen) > panelLost {
			seen = time.Now()
			slog.Warn("the control plane does not answer through WireGuard, so its address is looked up again")
			h.mu.Lock()
			h.status.Revision = "" // makes refresh apply the list
			h.mu.Unlock()
			h.refresh(ctx)
		}
	}
}

// PanelAnswers reports whether packets reach the control plane's end of the
// connection and come back. Nothing listens there, and a refusal is an answer.
func PanelAnswers(ctx context.Context, address string) bool {
	d := net.Dialer{Timeout: panelEvery}
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(address, "9"))
	if err == nil {
		c.Close()
	}
	return err == nil || errors.Is(err, unix.ECONNREFUSED)
}

// StoredNetwork is the last list that was applied, or an empty one.
func StoredNetwork(stateDir string) (c core.NetworkConfig, err error) {
	err = core.ReadJSONFile(filepath.Join(stateDir, "network.json"), &c)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	return c, err
}

func text(err error) string {
	if err == nil {
		return ""
	}
	slog.Error("network", "error", err)
	return err.Error()
}

func interfaceUp(own string) bool {
	i, err := net.InterfaceByName(Interface)
	if err != nil || i.Flags&net.FlagUp == 0 {
		return false
	}
	addrs, _ := i.Addrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.String() == own {
			return true
		}
	}
	return false
}

func run(ctx context.Context, stdin string, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, name, args...)
	c.Stdin = strings.NewReader(stdin)
	c.Env = append(os.Environ(), "PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C")
	var out, errs bytes.Buffer
	c.Stdout, c.Stderr = &out, &errs
	if err := c.Run(); err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(errs.String()))
	}
	return out.String(), nil
}

const Table = "craftmatrix"

// Rules is the platform's own nftables table. The chain runs before address
// translation, so it also covers ports that Docker publishes, which bypass
// ufw and firewalld.
func Rules(c core.Config) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "table inet %s {\n\tchain backend {\n\t\ttype filter hook prerouting priority -300; policy accept;\n\t\tiifname \"lo\" accept\n", Table)
	ports := fmt.Sprintf("%d-%d", c.BackendPortMin, c.BackendPortMax)
	if c.Network == core.NetworkWireGuard {
		fmt.Fprintf(&b, "\t\ttcp dport %s iifname != \"%s\" drop\n", ports, Interface)
	} else {
		p, err := netip.ParsePrefix(c.Subnet)
		if err != nil {
			return "", fmt.Errorf("subnet: %w", err)
		}
		family, other := "ip", "ipv6"
		if p.Addr().Is6() {
			family, other = "ip6", "ipv4"
		}
		fmt.Fprintf(&b, "\t\ttcp dport %s meta nfproto %s drop\n\t\ttcp dport %s %s saddr != %s drop\n", ports, other, ports, family, p.Masked())
	}
	_, agentPort, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return "", err
	}
	var v4, v6 []string
	for _, a := range c.ControlPlane {
		p, err := netip.ParsePrefix(a)
		if err != nil {
			ip, err2 := netip.ParseAddr(a)
			if err2 != nil {
				return "", fmt.Errorf("control plane address %q: %w", a, err)
			}
			p = netip.PrefixFrom(ip, ip.BitLen())
		}
		if p.Addr().Is4() {
			v4 = append(v4, p.Masked().String())
		} else {
			v6 = append(v6, p.Masked().String())
		}
	}
	if len(c.ControlPlane) > 0 {
		if c.Network == core.NetworkWireGuard {
			p, err := netip.ParsePrefix(c.Subnet)
			if err != nil || !p.Addr().Is4() {
				return "", fmt.Errorf("subnet %q is not an IPv4 range", c.Subnet)
			}
			// Behind a firewall, the control plane comes through the tunnel.
			fmt.Fprintf(&b, "\t\ttcp dport %s iifname \"%s\" ip saddr %s accept\n", agentPort, Interface, enroll.PanelAddress(p))
		}
		for _, f := range []struct {
			proto, saddr string
			list         []string
		}{{"ipv4", "ip", v4}, {"ipv6", "ip6", v6}} {
			if len(f.list) == 0 {
				fmt.Fprintf(&b, "\t\ttcp dport %s meta nfproto %s drop\n", agentPort, f.proto)
			} else {
				fmt.Fprintf(&b, "\t\ttcp dport %s %s saddr != { %s } drop\n", agentPort, f.saddr, strings.Join(f.list, ", "))
			}
		}
	}
	b.WriteString("\t}\n}\n")
	return b.String(), nil
}

func (h *Helper) firewall(ctx context.Context) error {
	if h.applied != "" {
		if now, err := run(ctx, "", "nft", "list", "table", "inet", Table); err == nil && now == h.applied {
			return nil
		}
		slog.Warn("the firewall rule was changed or removed, so it is set again")
	}
	rules, err := Rules(h.Config)
	if err != nil {
		return err
	}
	// One transaction, so there is no moment without the rule.
	if _, err := run(ctx, fmt.Sprintf("table inet %s {}\ndelete table inet %s\n%s", Table, Table, rules), "nft", "-f", "-"); err != nil {
		return err
	}
	h.applied, err = run(ctx, "", "nft", "list", "table", "inet", Table)
	return err
}

// wireguard makes craftmatrix0 match the list. Hosts missing from it lose
// access. Connections of the others go on, because this request may come through
// one of them, and because some hosts cannot be connected to again from here.
func (h *Helper) wireguard(ctx context.Context, in core.NetworkConfig) error {
	key, err := loadKey(h.StateDir)
	if err != nil {
		return fmt.Errorf("WireGuard key: %w", err)
	}
	port, keepalive := ListenPort, 25*time.Second
	cfg := wgtypes.Config{PrivateKey: &key, ListenPort: &port}
	var late []error
	for _, p := range in.Peers {
		pub, err := wgtypes.ParseKey(p.PublicKey)
		if err != nil {
			return fmt.Errorf("key of host %s: %w", p.HostID, err)
		}
		if pub == key.PublicKey() {
			continue // this host
		}
		if p.Address == in.OwnAddress {
			return fmt.Errorf("host %s has the address of this host but another key", p.HostID)
		}
		peer := wgtypes.PeerConfig{PublicKey: pub, ReplaceAllowedIPs: true, PersistentKeepaliveInterval: &keepalive,
			AllowedIPs: []net.IPNet{single(p.Address)}}
		if p.Endpoint != nil {
			if peer.Endpoint, err = net.ResolveUDPAddr("udp", *p.Endpoint); err != nil {
				// The others must still work. This host can still connect to us.
				late = append(late, fmt.Errorf("address of host %s: %w", p.HostID, err))
				peer.Endpoint = nil
			}
		}
		cfg.Peers = append(cfg.Peers, peer)
	}
	if p := in.ControlPlane; p != nil {
		pub, err := wgtypes.ParseKey(p.PublicKey)
		if err != nil {
			return fmt.Errorf("key of the control plane: %w", err)
		}
		peer := wgtypes.PeerConfig{PublicKey: pub, ReplaceAllowedIPs: true, PersistentKeepaliveInterval: &keepalive}
		for _, a := range append([]string{p.Address}, p.Relay...) {
			peer.AllowedIPs = append(peer.AllowedIPs, single(a))
		}
		if peer.Endpoint, err = net.ResolveUDPAddr("udp", p.Endpoint); err != nil {
			late = append(late, fmt.Errorf("address of the control plane: %w", err))
			peer.Endpoint = nil
		}
		cfg.Peers = append(cfg.Peers, peer)
	}
	if _, err := net.InterfaceByName(Interface); err != nil {
		if _, err := run(ctx, "", "ip", "link", "add", Interface, "type", "wireguard"); err != nil {
			return fmt.Errorf("this kernel cannot create a WireGuard interface: %w", err)
		}
	}
	c, err := wgctrl.New()
	if err != nil {
		return err
	}
	defer c.Close()
	now, err := c.Device(Interface)
	if err != nil {
		return fmt.Errorf("read %s: %w", Interface, err)
	}
	var gone []wgtypes.PeerConfig
	for _, p := range now.Peers {
		if !slices.ContainsFunc(cfg.Peers, func(w wgtypes.PeerConfig) bool { return w.PublicKey == p.PublicKey }) {
			gone = append(gone, wgtypes.PeerConfig{PublicKey: p.PublicKey, Remove: true})
		}
	}
	cfg.Peers = append(gone, cfg.Peers...)
	if err := c.ConfigureDevice(Interface, cfg); err != nil {
		return fmt.Errorf("configure %s: %w", Interface, err)
	}
	subnet := netip.MustParsePrefix(in.Subnet) // checked by Validate
	own := fmt.Sprintf("%s/%d", in.OwnAddress, subnet.Bits())
	if i, err := net.InterfaceByName(Interface); err == nil {
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && a.String() != own {
				if _, err := run(ctx, "", "ip", "address", "del", a.String(), "dev", Interface); err != nil {
					return err
				}
			}
		}
	}
	if _, err := run(ctx, "", "ip", "address", "replace", own, "dev", Interface); err != nil {
		return err
	}
	if _, err := run(ctx, "", "ip", "link", "set", Interface, "mtu", "1420", "up"); err != nil {
		return err
	}
	h.panel = ""
	if in.ControlPlane != nil {
		h.panel = in.ControlPlane.Address
	}
	return errors.Join(late...)
}

// single is the range of one IPv4 address, which Validate has checked.
func single(address string) net.IPNet {
	return net.IPNet{IP: net.ParseIP(address).To4(), Mask: net.CIDRMask(32, 32)}
}
