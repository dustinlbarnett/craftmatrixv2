package ops

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"craftmatrix/internal/agent/ops/engine"
)

// Games look for servers in their own network with a broadcast to one fixed
// UDP port. A broadcast does not reach the network of a container, and only one
// program on a host can have the port. So the agent has it, and passes what it
// gets on to every server that wants to be found. Each of them answers for
// itself. The packets also carry the first messages of a player who joins.
// Playing then goes through the server's own port.

const (
	lanPort     = 7551
	lanIdle     = 2 * time.Minute // a game asks every few seconds while its list is open
	lanMaxPaths = 512             // each path has a socket
)

func (s Spec) lan() bool {
	return s.bedrock() && s.Settings.LANVisible != nil && *s.Settings.LANVisible
}

type lanKey struct {
	game   netip.AddrPort
	server string // the address of its port 7551
}

// lanRelay passes packets between games and servers.
type lanRelay struct {
	games *net.UDPConn
	// near reports whether an address is in a network of this host.
	near func(netip.Addr) bool

	mu      sync.Mutex
	servers []string
	paths   map[lanKey]*net.UDPConn
	wg      sync.WaitGroup
}

func newLANRelay(address string, near func(netip.Addr) bool) (*lanRelay, error) {
	// Only IPv4 has broadcasts.
	a, err := net.ResolveUDPAddr("udp4", address)
	if err != nil {
		return nil, err
	}
	c, err := net.ListenUDP("udp4", a)
	if err != nil {
		return nil, err
	}
	r := &lanRelay{games: c, near: near, paths: map[lanKey]*net.UDPConn{}}
	r.wg.Go(r.read)
	return r, nil
}

func (r *lanRelay) set(servers []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.servers = servers
}

func (r *lanRelay) read() {
	b := make([]byte, 1<<16)
	for {
		n, from, err := r.games.ReadFromUDPAddrPort(b)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		// Anyone could write a false sender into a packet, and the answer is
		// longer than the question. So nobody outside gets one.
		if err != nil || !r.near(from.Addr()) {
			continue
		}
		r.mu.Lock()
		servers := r.servers
		r.mu.Unlock()
		for _, s := range servers {
			if c := r.path(lanKey{from, s}); c != nil {
				_ = c.SetReadDeadline(time.Now().Add(lanIdle))
				_, _ = c.Write(b[:n])
			}
		}
	}
}

// path returns the socket with which one server sees one game.
func (r *lanRelay) path(k lanKey) *net.UDPConn {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c := r.paths[k]; c != nil {
		return c
	}
	if len(r.paths) >= lanMaxPaths {
		return nil
	}
	a, err := net.ResolveUDPAddr("udp4", k.server)
	if err != nil {
		return nil
	}
	c, err := net.DialUDP("udp4", nil, a)
	if err != nil {
		return nil
	}
	r.paths[k] = c
	r.wg.Go(func() { r.answer(k, c) })
	return c
}

// answer passes on what a server says to a game, until both are silent.
func (r *lanRelay) answer(k lanKey, c *net.UDPConn) {
	defer func() {
		r.mu.Lock()
		delete(r.paths, k)
		r.mu.Unlock()
		c.Close()
	}()
	b := make([]byte, 1<<16)
	for {
		n, err := c.Read(b)
		if err != nil {
			return // idle, closed, or the server is gone. The next packet makes a new path
		}
		_, _ = r.games.WriteToUDPAddrPort(b[:n], k.game)
	}
}

func (r *lanRelay) close() {
	r.games.Close()
	for {
		r.mu.Lock()
		for _, c := range r.paths {
			c.Close()
		}
		left := len(r.paths)
		r.mu.Unlock()
		if left == 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	r.wg.Wait()
}

// inOwnNetwork reports whether an address is in a network that this host is
// connected to directly.
func inOwnNetwork(a netip.Addr) bool {
	list, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, x := range list {
		if n, ok := x.(*net.IPNet); ok && n.Contains(a.AsSlice()) {
			return true
		}
	}
	return false
}

// lanAddress is where the agent reaches the discovery port of a server, or empty.
func lanAddress(c engine.Container, rootless bool) string {
	if !c.State.Running {
		return ""
	}
	if !rootless {
		if ip := containerIP(c); ip != "" {
			return net.JoinHostPort(ip, strconv.Itoa(lanPort))
		}
		return ""
	}
	for _, b := range c.NetworkSettings.Ports[strconv.Itoa(lanPort)+"/udp"] {
		if b.HostPort != "" {
			return net.JoinHostPort("127.0.0.1", b.HostPort)
		}
	}
	return ""
}

// ShowOnLAN lets games find the servers that want it, until ctx ends. It has
// the port only while there is such a server.
func (o *Ops) ShowOnLAN(ctx context.Context) {
	o.showOnLAN(ctx, net.JoinHostPort("", strconv.Itoa(lanPort)), 5*time.Second)
}

func (o *Ops) showOnLAN(ctx context.Context, address string, every time.Duration) {
	var relay *lanRelay
	defer func() {
		if relay != nil {
			relay.close()
		}
	}()
	failed := false
	for {
		wanted, servers := o.lanServers(ctx)
		if !wanted && relay != nil {
			relay.close()
			relay = nil
		}
		if wanted && relay == nil {
			var err error
			if relay, err = newLANRelay(address, inOwnNetwork); err != nil {
				relay = nil
				if !failed {
					slog.Error("games in the local network cannot find the servers of this host", "error", err)
				}
			}
			failed = err != nil
		}
		if relay != nil {
			relay.set(servers)
		}
		o.lanOpen.Store(relay != nil)
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// lanServers returns whether any server wants to be found, and where those are
// that run now.
func (o *Ops) lanServers(ctx context.Context) (wanted bool, out []string) {
	for _, r := range o.store.all() {
		if !r.Spec.lan() {
			continue
		}
		wanted = true
		i, err := o.engineInfo(ctx)
		if err != nil {
			continue
		}
		c, err := o.engine.Inspect(ctx, containerName(r.ID))
		if err != nil {
			continue
		}
		if a := lanAddress(c, i.Rootless); a != "" {
			out = append(out, a)
		}
	}
	return wanted, out
}
