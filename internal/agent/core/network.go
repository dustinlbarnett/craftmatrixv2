package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"sync"
	"time"
)

// NetworkConfig is the complete list of hosts in the WireGuard network.
type NetworkConfig struct {
	Revision   string `json:"revision"`
	OwnAddress string `json:"own_address"`
	Subnet     string `json:"subnet"`
	Peers      []Peer `json:"peers"`
	// ControlPlane is set on a host behind a firewall, which has to open the
	// connection with the control plane.
	ControlPlane *ControlPlane `json:"control_plane,omitempty"`
}

type Peer struct {
	HostID    string  `json:"host_id"`
	PublicKey string  `json:"public_key"`
	Endpoint  *string `json:"endpoint"` // nil if only the other host can connect
	Address   string  `json:"address"`
}

// ControlPlane is where a host behind a firewall connects to.
type ControlPlane struct {
	PublicKey string   `json:"public_key"`
	Endpoint  string   `json:"endpoint"`
	Address   string   `json:"address"`
	Relay     []string `json:"relay"` // addresses of hosts that are reached through it
}

// HelperStatus is what the root helper reports.
type HelperStatus struct {
	FirewallError string `json:"firewall_error"`
	NetworkError  string `json:"network_error"`
	Revision      string `json:"revision"` // applied to craftmatrix0, empty if none

	Updates bool    `json:"updates"` // whether it installs updates of the agent
	Update  *Update `json:"update"`  // the last one
}

// Network talks to the root helper, the only part with network rights.
type Network struct {
	cfg    Config
	path   string
	client *http.Client

	mu    sync.Mutex
	saved struct {
		Revision   string `json:"revision"`
		OwnAddress string `json:"own_address"`
	}
}

func OpenNetwork(c Config) (*Network, error) {
	n := &Network{cfg: c, path: filepath.Join(c.StateDir, "network.json")}
	socket := c.HelperSocket
	if socket == "" {
		socket = HelperSocket
	}
	n.client = &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		}}}
	if err := ReadJSONFile(n.path, &n.saved); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", n.path, err)
	}
	return n, nil
}

// PrivateAddress is where servers for proxies on other hosts listen.
func (n *Network) PrivateAddress() (string, error) {
	if n.cfg.Network == NetworkShared {
		return n.cfg.PrivateAddress, nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.saved.OwnAddress == "" {
		return "", errors.New("this host has no private address yet, because the control plane has not sent the list of hosts")
	}
	return n.saved.OwnAddress, nil
}

// Revision is the last applied list, or nil.
func (n *Network) Revision() *string {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.saved.Revision == "" {
		return nil
	}
	r := n.saved.Revision
	return &r
}

// Apply passes the list to the helper and remembers it once it is in use.
func (n *Network) Apply(ctx context.Context, in NetworkConfig) error {
	if n.cfg.Network != NetworkWireGuard {
		return Refusef(409, "wrong_network_mode", "This host uses a shared private network, so it takes no list of hosts")
	}
	if err := in.Validate(); err != nil {
		return Refusef(400, "invalid_request", "%v", err)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	b, _ := json.Marshal(in)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, "http://helper/network", bytes.NewReader(b))
	if err != nil {
		return err
	}
	res, err := n.client.Do(req)
	if err != nil {
		return Refusef(502, "network_failed", "The network helper does not answer. Check the service craftmatrix-net: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		var e struct{ Message string }
		json.NewDecoder(res.Body).Decode(&e)
		return Refusef(502, "network_failed", "The network helper could not apply the list: %s", e.Message)
	}
	n.saved.Revision, n.saved.OwnAddress = in.Revision, in.OwnAddress
	return WriteJSONFile(n.path, n.saved)
}

// Validate checks every key and address. The helper runs it again, because it
// does not trust the agent.
func (c NetworkConfig) Validate() error {
	subnet, err := netip.ParsePrefix(c.Subnet)
	if err != nil || !subnet.Addr().Is4() || !subnet.Addr().IsPrivate() || subnet.Bits() < 16 || subnet != subnet.Masked() {
		return fmt.Errorf("subnet %q is not a private IPv4 range", c.Subnet)
	}
	if c.Revision == "" {
		return errors.New("the list has no revision")
	}
	seen, keys := map[netip.Addr]bool{}, map[string]bool{}
	inside := func(s string) error {
		a, err := netip.ParseAddr(s)
		if err != nil || !subnet.Contains(a) || a == subnet.Addr() {
			return fmt.Errorf("address %q is not a host address in %s", s, c.Subnet)
		}
		if seen[a] {
			return fmt.Errorf("address %s is used twice", a)
		}
		seen[a] = true
		return nil
	}
	if err := inside(c.OwnAddress); err != nil {
		return err
	}
	for _, p := range c.Peers {
		if p.Address == c.OwnAddress {
			continue // the complete list can include this host. The helper checks its key
		}
		if err := inside(p.Address); err != nil {
			return err
		}
		if keys[p.PublicKey] {
			return fmt.Errorf("the key of host %s is used twice", p.HostID)
		}
		keys[p.PublicKey] = true
		if p.Endpoint == nil {
			continue
		}
		if _, _, err := net.SplitHostPort(*p.Endpoint); err != nil {
			return fmt.Errorf("endpoint of host %s: %w", p.HostID, err)
		}
	}
	if p := c.ControlPlane; p != nil {
		if keys[p.PublicKey] {
			return errors.New("the key of the control plane is also that of a host")
		}
		if _, _, err := net.SplitHostPort(p.Endpoint); err != nil {
			return fmt.Errorf("endpoint of the control plane: %w", err)
		}
		for _, a := range append([]string{p.Address}, p.Relay...) {
			if err := inside(a); err != nil {
				return err
			}
		}
	}
	return nil
}

// Helper asks the root helper how firewall and WireGuard are.
func (n *Network) Helper(ctx context.Context) (s HelperStatus, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://helper/status", nil)
	if err != nil {
		return s, err
	}
	res, err := n.client.Do(req)
	if err != nil {
		return s, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return s, fmt.Errorf("the network helper answered %s", res.Status)
	}
	return s, json.NewDecoder(res.Body).Decode(&s)
}
