// Package install sets the agent up on a host, updates it and removes it.
// Every step can run again, so a run that stopped midway is repaired by the
// next one.
package install

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/core/netd"
	"craftmatrix/pkg/enroll"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// User runs the agent. ShutdownTime is how long servers get to stop when the
// host shuts down.
const (
	User         = "craftmatrix"
	ShutdownTime = 5 * time.Minute
)

const (
	home       = "/var/lib/craftmatrix"
	stateDir   = home + "/agent"
	importDir  = home + "/import"
	binary     = "/usr/local/bin/craftmatrix-agent"
	recordPath = "/etc/craftmatrix/installed.json"
	agentUnit  = "craftmatrix-agent.service"
	netUnit    = "craftmatrix-net.service"
	guidePort  = "9443"
)

type options struct {
	from, network, subnet, engine, address, port, backend, controlPlane, ca string
	panel, panelKey                                                         string
	yes, again                                                              bool
}

// record remembers what uninstall has to undo.
type record struct {
	UFW      []string `json:"ufw"`
	Firewall []string `json:"firewalld"`
}

type installer struct {
	options
	ui
	ctx     context.Context
	old     *core.Config // what an earlier run decided
	c       core.Config
	release map[string]string
	install bool               // the engine is missing
	record  record             // of earlier runs and this one
	waiting bool               // the agent has no certificate yet
	tunnel  *core.ControlPlane // set on a host behind a firewall
}

func Install(args []string) error {
	i := &installer{ui: newUI(), release: core.OSRelease()}
	f := flag.NewFlagSet("install", flag.ContinueOnError)
	f.StringVar(&i.from, "from", "", "address of the control plane")
	f.StringVar(&i.network, "network", "", "wireguard, or shared if the hosts already share a private network")
	f.StringVar(&i.subnet, "subnet", "", "range of the private network, such as 10.213.0.0/24")
	f.StringVar(&i.address, "address", "", "this host's address in the private network")
	f.StringVar(&i.engine, "engine", "", "docker or podman")
	f.StringVar(&i.port, "port", "", "port of the agent (default "+guidePort+")")
	f.StringVar(&i.backend, "backend-ports", "", "ports for servers behind a proxy on another host (default 25600-25699)")
	f.StringVar(&i.controlPlane, "control-plane", "", "only accept the agent port from these addresses, separated by commas, or any")
	f.StringVar(&i.ca, "control-plane-ca", "", "SHA-256 of the control plane's own certificate authority. Updates from the console need it")
	f.StringVar(&i.panel, "control-plane-wireguard", "", "for a host behind a firewall: address and UDP port of the control plane, which this host connects to")
	f.StringVar(&i.panelKey, "control-plane-wireguard-key", "", "with it: the control plane's WireGuard key")
	f.BoolVar(&i.yes, "yes", false, "do not ask for confirmation")
	f.BoolVar(&i.again, "enroll-again", false, "drop the certificate and ask for a new token")
	if err := f.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if f.NArg() > 0 {
		return fmt.Errorf("unknown argument %q", f.Arg(0))
	}
	if os.Geteuid() != 0 {
		return errors.New("the installer needs root. Run it with sudo")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	i.ctx, i.stop = ctx, ctx
	err := i.run()
	if ctx.Err() != nil {
		return errors.New("stopped. Run the same command again to continue")
	}
	return err
}

func (i *installer) run() error {
	if c, err := core.LoadConfig(core.ConfigPath); err == nil {
		i.old = &c
	}
	if err := core.ReadJSONFile(recordPath, &i.record); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	i.waiting = i.again || !core.Enrolled(stateDir)
	i.say("Checking this host")
	// Nothing else makes sense on a system that is not supported.
	for _, c := range []core.Check{core.CheckLinux(i.release), core.CheckSystemd()} {
		if c.Result == "fail" {
			return errors.New(*c.Message)
		}
	}
	if err := errors.Join(i.decideNetwork(), i.decideEngine()); err != nil {
		return err
	}
	if err := i.check(); err != nil {
		return err
	}
	i.say("\nThe installer will make these changes:")
	for _, s := range i.plan() {
		i.say("  - %s", s)
	}
	i.say("")
	if !i.yes {
		ok, err := i.confirm("Continue?")
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("nothing was changed")
		}
	}
	for _, s := range []struct {
		name string
		do   func() error
	}{{"Installing packages", i.packages}, {"Preparing the user " + User, i.user}, {"Preparing " + i.c.EngineName, i.startEngine},
		{"Installing the agent", i.files}, {"Opening the firewall", i.openPorts}, {"Starting the network helper", i.startHelper}} {
		i.say("%s", s.name)
		if err := s.do(); err != nil {
			return fmt.Errorf("%s: %w\nFix the problem, then run the same command again. It continues where it stopped", strings.ToLower(s.name[:1])+s.name[1:], err)
		}
	}
	return i.enroll()
}

func (i *installer) decideNetwork() error {
	c := core.Config{Listen: ":" + guidePort, StateDir: stateDir, ImportDir: importDir, BackendPortMin: 25600, BackendPortMax: 25699}
	if i.old != nil {
		c = *i.old
	}
	if i.port != "" {
		p, err := strconv.Atoi(i.port)
		if err != nil || p < 1 || p > 65535 {
			return fmt.Errorf("%q is not a port", i.port)
		}
		c.Listen = ":" + i.port
	}
	if i.backend != "" {
		if n, err := fmt.Sscanf(i.backend, "%d-%d", &c.BackendPortMin, &c.BackendPortMax); err != nil || n != 2 {
			return fmt.Errorf("%q is not a port range such as 25600-25699", i.backend)
		}
	}
	if i.controlPlane == "any" {
		c.ControlPlane = nil
	} else if i.controlPlane != "" {
		c.ControlPlane = strings.Split(i.controlPlane, ",")
	}
	if i.ca != "" {
		if b, err := hex.DecodeString(i.ca); err != nil || len(b) != sha256.Size {
			return fmt.Errorf("%q is not a SHA-256. Copy the whole command from the console again", i.ca)
		}
		c.ControlPlaneCA = strings.ToLower(i.ca)
	}
	if i.network != "" && i.network != c.Network {
		if c.Network != "" {
			i.warn("This host changes from the network mode %s to %s. Servers behind a proxy on another host need a restart afterwards", c.Network, i.network)
		}
		c.Network, c.Subnet, c.PrivateAddress, c.PublicKey = i.network, "", "", ""
	}
	if i.subnet != "" {
		c.Subnet = i.subnet
	}
	switch c.Network {
	case core.NetworkWireGuard:
		if c.Subnet == "" {
			c.Subnet = "10.213.0.0/24"
		}
		p, err := netip.ParsePrefix(c.Subnet)
		if err != nil || !p.Addr().Is4() || !p.Addr().IsPrivate() || p.Bits() < 16 || p != p.Masked() {
			return fmt.Errorf("%q is not a private IPv4 range such as 10.213.0.0/24", c.Subnet)
		}
		if err := i.behindFirewall(p); err != nil {
			return err
		}
	case core.NetworkShared:
		if i.panel != "" {
			return errors.New("a host behind a firewall needs --network wireguard")
		}
		if err := i.shared(&c); err != nil {
			return err
		}
	case "":
		return errors.New("say how the hosts reach each other: --network wireguard, or --network shared if they already share a private network. The command in the console contains this")
	default:
		return fmt.Errorf("unknown network mode %q. Use wireguard or shared", c.Network)
	}
	i.c = c
	return nil
}

// behindFirewall reads where this host connects to. Without the options, a host
// keeps what it has.
func (i *installer) behindFirewall(subnet netip.Prefix) error {
	if i.panel == "" {
		now, err := netd.StoredNetwork(netd.StateDir)
		if err == nil && now.Subnet == subnet.String() {
			i.tunnel = now.ControlPlane
		}
		return err
	}
	if i.address == "" || i.panelKey == "" {
		return errors.New("a host behind a firewall also needs --address and --control-plane-wireguard-key. Copy the whole command from the console again")
	}
	if i.waiting && i.from == "" {
		return errors.New("a host behind a firewall has to tell the control plane its WireGuard key. Add --from with the address of the console")
	}
	i.tunnel = &core.ControlPlane{PublicKey: i.panelKey, Endpoint: i.panel, Address: enroll.PanelAddress(subnet).String(), Relay: []string{}}
	if _, err := wgtypes.ParseKey(i.panelKey); err != nil {
		return errors.New("--control-plane-wireguard-key is not a WireGuard key. Copy the whole command from the console again")
	}
	return i.withPanel(core.NetworkConfig{}, subnet).Validate()
}

// withPanel is the list with only the control plane, until that sends the real
// one. If there is one already, only the control plane changes in it.
func (i *installer) withPanel(now core.NetworkConfig, subnet netip.Prefix) core.NetworkConfig {
	if now.Subnet != subnet.String() || now.OwnAddress != i.address {
		now = core.NetworkConfig{Revision: "installer", OwnAddress: i.address, Subnet: subnet.String(), Peers: []core.Peer{}}
	}
	to := *i.tunnel
	if now.ControlPlane != nil {
		to.Relay = now.ControlPlane.Relay
	}
	now.ControlPlane = &to
	return now
}

// shared finds the private network that the hosts already have.
func (i *installer) shared(c *core.Config) error {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return err
	}
	var own []netip.Prefix
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil && !p.Addr().IsLoopback() && !p.Addr().IsLinkLocalUnicast() {
			own = append(own, p)
		}
	}
	if c.Subnet == "" {
		guess := ""
		for _, p := range own {
			if p.Addr().IsPrivate() && p.Bits() < p.Addr().BitLen() {
				if guess == "" {
					guess = p.Masked().String()
				}
				i.say("  This host is in the private network %s with the address %s", p.Masked(), p.Addr())
			}
		}
		if i.yes {
			return errors.New("add --subnet with the range of the private network that the hosts share")
		}
		if c.Subnet, err = i.ask("Range of the private network that the hosts share", guess); err != nil {
			return err
		}
	}
	p, err := netip.ParsePrefix(c.Subnet)
	if err != nil {
		return fmt.Errorf("%q is not a network range such as 10.0.0.0/24", c.Subnet)
	}
	if p.Bits() == 0 {
		return errors.New("the range contains every address, so it would protect nothing")
	}
	c.Subnet = p.Masked().String()
	if i.address != "" {
		c.PrivateAddress = i.address
	}
	var inside []string
	for _, o := range own {
		if p.Contains(o.Addr()) {
			inside = append(inside, o.Addr().String())
		}
	}
	switch {
	case len(inside) == 0:
		return fmt.Errorf("this host has no address in %s. Connect it to the private network first, or use WireGuard", c.Subnet)
	case slices.Contains(inside, c.PrivateAddress):
	case c.PrivateAddress != "" && i.address != "":
		return fmt.Errorf("this host does not have the address %s in %s. It has %s", c.PrivateAddress, c.Subnet, strings.Join(inside, ", "))
	case len(inside) > 1:
		return fmt.Errorf("this host has several addresses in %s: %s. Choose one with --address", c.Subnet, strings.Join(inside, ", "))
	default:
		c.PrivateAddress = inside[0]
	}
	return nil
}

// check looks for problems before anything is changed.
func (i *installer) check() error {
	var own []int
	if i.old != nil {
		_, p, _ := net.SplitHostPort(i.old.Listen)
		n, _ := strconv.Atoi(p)
		own = append(own, n)
	}
	checks := []core.Check{core.CheckDisk(home, "/var/lib"), core.CheckClock(), core.CheckInternet(i.ctx)}
	if i.old == nil {
		checks = append(checks, core.CheckBackendPorts(i.c.BackendPortMin, i.c.BackendPortMax, nil))
	}
	var bad []error
	for _, c := range checks {
		switch c.Result {
		case "warn":
			i.warn("%s", *c.Message)
		case "fail":
			bad = append(bad, errors.New(*c.Message))
		}
	}
	if err := i.c.Validate(); err != nil {
		bad = append(bad, err)
	}
	if _, err := netd.Rules(i.c); err != nil {
		bad = append(bad, err)
	}
	_, p, _ := net.SplitHostPort(i.c.Listen)
	port, _ := strconv.Atoi(p)
	if !slices.Contains(own, port) && slices.ContainsFunc(core.Listeners(), func(l core.Listener) bool { return l.Port == port }) {
		bad = append(bad, fmt.Errorf("another program uses the agent port %d. Stop it, or choose another port with --port and enter the same port in the console", port))
	}
	if i.c.Network == core.NetworkWireGuard {
		if err := subnetFree(netip.MustParsePrefix(i.c.Subnet)); err != nil {
			bad = append(bad, err)
		}
		if err := i.wireguardWorks(); err != nil {
			bad = append(bad, err)
		}
		if i.old == nil || i.old.Network != core.NetworkWireGuard {
			if c, err := net.ListenUDP("udp", &net.UDPAddr{Port: netd.ListenPort}); err != nil {
				bad = append(bad, fmt.Errorf("another program uses the UDP port %d, which the hosts need for WireGuard: %v", netd.ListenPort, err))
			} else {
				c.Close()
			}
		}
	}
	if i.c.EngineName == "podman" && !delegatable() {
		i.warn("This host does not use cgroups v2 with the memory controller, so rootless Podman cannot enforce memory limits. Servers will still run")
	}
	return errors.Join(bad...)
}

// subnetFree refuses a range that this host already uses.
func subnetFree(want netip.Prefix) error {
	b, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return err
	}
	for line := range strings.Lines(string(b)) {
		p, dev, ok := parseRoute(line)
		if ok && p.Bits() > 0 && dev != netd.Interface && p.Overlaps(want) {
			return fmt.Errorf("this host already uses %s on %s, which overlaps with the range %s for WireGuard. Choose another range in the console under network settings, then copy the command again", p, dev, want)
		}
	}
	return nil
}

func parseRoute(line string) (netip.Prefix, string, bool) {
	f := strings.Fields(line)
	if len(f) < 8 {
		return netip.Prefix{}, "", false
	}
	addr := func(s string) (a [4]byte, ok bool) {
		n, err := strconv.ParseUint(s, 16, 32)
		return [4]byte{byte(n), byte(n >> 8), byte(n >> 16), byte(n >> 24)}, err == nil
	}
	dest, ok1 := addr(f[1])
	mask, ok2 := addr(f[7])
	bits, _ := net.IPMask(mask[:]).Size()
	return netip.PrefixFrom(netip.AddrFrom4(dest), bits), f[0], ok1 && ok2
}

func (i *installer) wireguardWorks() error {
	if _, err := os.Stat("/sys/module/wireguard"); err == nil {
		return nil
	}
	if _, err := i.sh("modprobe", "--dry-run", "wireguard"); err != nil {
		return errors.New("this kernel has no WireGuard. Use the kernel of the distribution, or a private network that the hosts already share")
	}
	return nil
}

func delegatable() bool {
	b, _ := os.ReadFile("/sys/fs/cgroup/cgroup.controllers")
	return slices.Contains(strings.Fields(string(b)), "memory")
}

func (i *installer) plan() (out []string) {
	add := func(f string, a ...any) { out = append(out, fmt.Sprintf(f, a...)) }
	if p := i.missingPackages(); len(p) > 0 {
		add("Install these packages from the system's own sources: %s", strings.Join(p, " "))
	}
	if i.c.EngineName == "docker" {
		add("Create the user %s, which may use Docker. On any Linux system, that is as powerful as root", User)
	} else {
		add("Create the user %s with its own ID range, and keep its rootless Podman running without a login", User)
	}
	add("Install %s and the services craftmatrix-agent and craftmatrix-net", binary)
	add("Write the settings to /etc/craftmatrix, and keep data in %s", home)
	_, port, _ := net.SplitHostPort(i.c.Listen)
	from := "from anywhere. Certificates keep everyone but the control plane out"
	if len(i.c.ControlPlane) > 0 {
		from = "only from " + strings.Join(i.c.ControlPlane, ", ")
	}
	add("Accept the agent port %s %s", port, from)
	if i.c.ControlPlaneCA != "" {
		add("Let the control plane update the agent, which runs an installer like this one as root")
	}
	if i.c.Network == core.NetworkWireGuard {
		add("Create a WireGuard key and the connection %s on UDP port %d, in the range %s", netd.Interface, netd.ListenPort, i.c.Subnet)
		if i.tunnel != nil {
			add("Keep a WireGuard connection open to the control plane at UDP %s. The firewall in front of this host can stay closed", i.tunnel.Endpoint)
		}
		add("Block the ports %d-%d for everything outside that connection", i.c.BackendPortMin, i.c.BackendPortMax)
	} else {
		add("Use the address %s for servers behind a proxy on another host", i.c.PrivateAddress)
		add("Block the ports %d-%d for everything outside %s", i.c.BackendPortMin, i.c.BackendPortMax, i.c.Subnet)
	}
	if fw := i.firewallName(); fw != "" {
		add("Open these ports in %s: %s", fw, strings.Join(i.wantedPorts(), ", "))
	}
	if i.waiting {
		add("Ask for the one-time token from the console, and wait for the control plane")
	} else {
		add("Keep the certificate and all servers. Servers keep running during an update")
	}
	return out
}

func (i *installer) files() error {
	self, err := os.Open("/proc/self/exe")
	if err != nil {
		return err
	}
	defer self.Close()
	b, err := io.ReadAll(self)
	if err != nil {
		return err
	}
	if err := core.WriteFile(binary, b, 0o755); err != nil {
		return err
	}
	if i.c.Network == core.NetworkWireGuard {
		if err := os.MkdirAll(netd.StateDir, 0o700); err != nil {
			return err
		}
		if i.c.PublicKey, err = netd.NewKey(netd.StateDir); err != nil {
			return err
		}
		if i.old != nil && i.old.Subnet != i.c.Subnet {
			// The old list is for another range. The control plane sends a new one.
			os.Remove(filepath.Join(netd.StateDir, "network.json"))
		}
		if i.panel != "" {
			now, err := netd.StoredNetwork(netd.StateDir)
			if err != nil {
				return err
			}
			if err := core.WriteJSONFile(filepath.Join(netd.StateDir, "network.json"), i.withPanel(now, netip.MustParsePrefix(i.c.Subnet))); err != nil {
				return err
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(core.ConfigPath), 0o755); err != nil {
		return err
	}
	if err := core.WriteJSONFile(core.ConfigPath, i.c); err != nil {
		return err
	}
	if err := os.Chmod(core.ConfigPath, 0o644); err != nil {
		return err
	}
	uid, _, err := userID()
	if err != nil {
		return err
	}
	for name, text := range units(i.c.EngineName, uid) {
		if err := core.WriteFile("/etc/systemd/system/"+name, []byte(text), 0o644); err != nil {
			return err
		}
	}
	_, err = i.sh("systemctl", "daemon-reload")
	return err
}

func units(engine string, uid int) map[string]string {
	after, more := "docker.service docker.socket", "SupplementaryGroups=docker\n"
	if engine == "podman" {
		after, more = fmt.Sprintf("user@%d.service", uid), fmt.Sprintf("Environment=XDG_RUNTIME_DIR=/run/user/%d\n", uid)
	}
	return map[string]string{
		netUnit: `# Written by the CraftMatrix installer
[Unit]
Description=CraftMatrix network helper (firewall rule and WireGuard)
# Restarting nftables clears all rules, so set ours again right away.
After=network-pre.target nftables.service ufw.service firewalld.service
PartOf=nftables.service
Before=` + agentUnit + `

[Service]
Type=notify
ExecStart=` + binary + ` net-helper
Restart=always
RestartSec=3
RuntimeDirectory=craftmatrix-net
StateDirectory=craftmatrix-net
StateDirectoryMode=0700
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes

[Install]
WantedBy=multi-user.target
`,
		agentUnit: `# Written by the CraftMatrix installer
[Unit]
Description=CraftMatrix host agent
Wants=network-online.target ` + netUnit + `
# At shutdown, the order is reversed: the agent stops all servers cleanly
# before the container engine goes away.
After=network-online.target ` + netUnit + ` ` + after + `

[Service]
User=` + User + `
` + more + `ExecStart=` + binary + ` run
Restart=always
RestartSec=3
KillMode=mixed
TimeoutStopSec=` + strconv.Itoa(int((ShutdownTime + time.Minute).Seconds())) + `
NoNewPrivileges=yes
ProtectSystem=strict
ReadWritePaths=` + home + `
PrivateTmp=yes

[Install]
WantedBy=multi-user.target
`}
}

func (i *installer) startHelper() error {
	// A restart applies new settings and never leaves a gap in the firewall
	// rule, because the kernel keeps it.
	if _, err := i.sh("systemctl", "enable", netUnit, agentUnit); err != nil {
		return err
	}
	if _, err := i.sh("systemctl", "restart", netUnit); err != nil {
		return fmt.Errorf("%w\n%s", err, i.journal(netUnit))
	}
	return nil
}

// enroll starts the agent and waits until the control plane has connected.
func (i *installer) enroll() error {
	if i.waiting {
		if i.again {
			if _, err := i.sh("systemctl", "stop", agentUnit); err != nil {
				return err
			}
			if err := core.DropIdentity(stateDir); err != nil {
				return err
			}
		}
		if err := i.token(); err != nil {
			return err
		}
	}
	i.say("Starting the agent")
	if _, err := i.sh("systemctl", "restart", agentUnit); err != nil {
		return fmt.Errorf("%w\n%s", err, i.journal(agentUnit))
	}
	_, port, _ := net.SplitHostPort(i.c.Listen)
	begin, hinted := time.Now(), false
	if i.waiting && i.tunnel != nil {
		i.say("Connecting to the control plane at %s", i.tunnel.Endpoint)
	} else if i.waiting {
		i.say("Waiting for the control plane to connect to port %s", port)
	}
	for up := 0; ; {
		// Three looks in a row, so that an agent that ends at once is noticed.
		if out, _ := i.sh("systemctl", "is-active", agentUnit); strings.TrimSpace(out) != "active" || !answers(port) {
			up = 0
			if time.Since(begin) > 30*time.Second && !i.waiting || time.Since(begin) > time.Minute && !core.Enrolled(stateDir) && !answers(port) {
				return fmt.Errorf("the agent does not run. Its last messages:\n%s", i.journal(agentUnit))
			}
		} else if up++; up >= 3 && core.Enrolled(stateDir) {
			break
		}
		if i.waiting && !hinted && time.Since(begin) > time.Minute {
			hinted = true
			if i.tunnel != nil {
				i.say("%s", i.tunnelHint())
				continue
			}
			i.say("The control plane has not connected yet. Check that:\n"+
				"  - the address in the console is one of this host, and its agent port is %s\n"+
				"  - no firewall in front of this host blocks TCP port %s, for example at the hosting provider\n"+
				"  - the token is the newest one from the console\n"+
				"This keeps waiting. You can also press Ctrl+C, because the agent waits on its own", port, port)
		}
		if time.Since(begin) > time.Hour {
			return errors.New("the control plane did not connect within an hour, so the token has expired. Get a new one in the console and run the same command again")
		}
		select {
		case <-i.ctx.Done():
			return i.ctx.Err()
		case <-time.After(time.Second):
		}
	}
	if i.waiting {
		i.say("\nConnected. This host is ready, and the console now shows its state")
	} else {
		if i.panel != "" && !netd.PanelAnswers(i.ctx, i.tunnel.Address) && !netd.PanelAnswers(i.ctx, i.tunnel.Address) {
			i.warn("%s", i.tunnelHint())
		}
		i.say("\nThe agent is up to date and runs version %s", core.Version)
	}
	return nil
}

func (i *installer) tunnelHint() string {
	if netd.PanelAnswers(i.ctx, i.tunnel.Address) {
		return "WireGuard is connected, but the control plane has not reached the agent yet. The console says why. This keeps trying on its own"
	}
	return fmt.Sprintf("The control plane does not answer at UDP %s yet. Check that:\n"+
		"  - this address leads to the control plane itself. Cloudflare's proxy does not pass it on. The console has it under Settings\n"+
		"  - that UDP port is open at the control plane, for example at its router or hosting provider\n"+
		"  - the firewall in front of this host allows outgoing UDP to it\n"+
		"The agent keeps trying on its own, so you can also press Ctrl+C", i.tunnel.Endpoint)
}

// register tells the control plane the WireGuard key of this host. It accepts
// no connection with an unknown key, and cannot ask for it either.
func (i *installer) register(t enroll.Token) error {
	i.say("Telling the control plane the WireGuard key of this host")
	b, _ := json.Marshal(map[string]any{"host_id": t.HostID, "public_key": i.c.PublicKey, "proof": enroll.WireGuardProof(t.Secret, t.HostID, i.c.PublicKey)})
	c := http.Client{Timeout: 20 * time.Second}
	res, err := c.Post(strings.TrimSuffix(i.from, "/")+"/api/v1/install/wireguard-key", "application/json", bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("the control plane does not answer: %w\nRun the same command again", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		var e struct{ Message string }
		json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&e)
		return fmt.Errorf("the control plane refused the WireGuard key (%s): %s", res.Status, e.Message)
	}
	return nil
}

func answers(port string) bool {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+port, 2*time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func (i *installer) token() error {
	for tries := 0; ; tries++ {
		text, err := i.secret("Paste the one-time token from the console (it stays invisible): ")
		if err != nil {
			return err
		}
		var t enroll.Token
		if t, err = enroll.ParseToken(text); err == nil {
			if ca := i.c.ControlPlaneCA; ca != "" && ca != hex.EncodeToString(t.CASHA256) {
				return errors.New("the token is from another control plane than this host was installed for. Copy the whole command from the console that shows the token, and run it again")
			}
			// The agent's own user writes the file, so root never follows a
			// link in a folder that belongs to someone else.
			if _, err = i.shIn(text, "runuser", "-u", User, "--", binary, "enroll"); err != nil || i.panel == "" {
				return err
			}
			return i.register(t)
		}
		if tries == 2 || !i.terminal {
			return fmt.Errorf("the token is not valid: %w", err)
		}
		i.say("That is not a complete token: %v. Try again", err)
	}
}
