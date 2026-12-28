package tunnel

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/tun"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/icmp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/waiter"
)

const (
	mtu   = 1420 // as on the hosts
	queue = 1024 // packets. More are dropped, as by any router
)

// network is a small TCP/IP stack in place of a network interface. Packets
// between two hosts are passed on. WireGuard has checked their sender, and drops
// those for an address that is no host's.
type network struct {
	own    netip.Addr
	stack  *stack.Stack
	link   *channel.Endpoint
	relay  chan []byte
	ready  chan struct{} // there may be a packet to read
	events chan tun.Event
	closed chan struct{}
	once   sync.Once
}

func newNetwork(own netip.Addr) (*network, error) {
	n := &network{own: own, link: channel.New(queue, mtu, ""), relay: make(chan []byte, queue),
		ready: make(chan struct{}, 1), events: make(chan tun.Event, 1), closed: make(chan struct{}),
		stack: stack.New(stack.Options{NetworkProtocols: []stack.NetworkProtocolFactory{ipv4.NewProtocol},
			TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, icmp.NewProtocol4}})}
	sack := tcpip.TCPSACKEnabled(true)
	n.stack.SetTransportProtocolOption(tcp.ProtocolNumber, &sack)
	n.link.AddNotify(n)
	if err := n.stack.CreateNIC(1, n.link); err != nil {
		return nil, errors.New(err.String())
	}
	if err := n.stack.AddProtocolAddress(1, tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber,
		AddressWithPrefix: tcpip.AddrFromSlice(own.AsSlice()).WithPrefix()}, stack.AddressProperties{}); err != nil {
		return nil, errors.New(err.String())
	}
	n.stack.AddRoute(tcpip.Route{Destination: header.IPv4EmptySubnet, NIC: 1})
	n.events <- tun.EventUp
	return n, nil
}

// WriteNotify is called when the stack has a packet to send.
func (n *network) WriteNotify() {
	select {
	case n.ready <- struct{}{}:
	default:
	}
}

// Read gives WireGuard the next packet to encrypt.
func (n *network) Read(bufs [][]byte, sizes []int, offset int) (int, error) {
	for {
		select {
		case <-n.closed:
			return 0, os.ErrClosed
		case p := <-n.relay:
			sizes[0] = copy(bufs[0][offset:], p)
			return 1, nil
		default:
		}
		if p := n.link.Read(); p != nil {
			v := p.ToView()
			p.DecRef()
			sizes[0] = copy(bufs[0][offset:], v.AsSlice())
			v.Release()
			return 1, nil
		}
		select {
		case <-n.closed:
		case <-n.ready:
		}
	}
}

// Write takes packets that WireGuard has decrypted.
func (n *network) Write(bufs [][]byte, offset int) (int, error) {
	for _, b := range bufs {
		b = b[offset:]
		if len(b) < header.IPv4MinimumSize || b[0]>>4 != 4 {
			continue
		}
		if to := netip.AddrFrom4([4]byte(b[16:20])); to != n.own {
			select {
			case n.relay <- append([]byte(nil), b...):
				n.WriteNotify()
			default:
			}
			continue
		}
		p := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(b)})
		n.link.InjectInbound(header.IPv4ProtocolNumber, p)
		p.DecRef()
	}
	return len(bufs), nil
}

func (n *network) Close() error {
	n.once.Do(func() {
		close(n.closed)
		close(n.events)
		n.stack.Close()
		n.link.Close()
	})
	return nil
}

func (n *network) File() *os.File           { return nil }
func (n *network) Name() (string, error)    { return "craftmatrix", nil }
func (n *network) MTU() (int, error)        { return mtu, nil }
func (n *network) Events() <-chan tun.Event { return n.events }
func (n *network) BatchSize() int           { return 1 }

// dial does what gonet.DialContextTCP does, and also turns on keep-alive. A log
// stream would otherwise never notice that its host is gone.
func (n *network) dial(ctx context.Context, to netip.AddrPort) (net.Conn, error) {
	if !to.Addr().Is4() {
		return nil, errors.New("not an IPv4 address")
	}
	var wq waiter.Queue
	ep, terr := n.stack.NewEndpoint(tcp.ProtocolNumber, ipv4.ProtocolNumber, &wq)
	if terr != nil {
		return nil, errors.New(terr.String())
	}
	ep.SocketOptions().SetKeepAlive(true)
	idle, interval := tcpip.KeepaliveIdleOption(15*time.Second), tcpip.KeepaliveIntervalOption(15*time.Second)
	ep.SetSockOpt(&idle)
	ep.SetSockOpt(&interval)
	ep.SetSockOptInt(tcpip.KeepaliveCountOption, 9)

	entry, done := waiter.NewChannelEntry(waiter.WritableEvents)
	wq.EventRegister(&entry)
	defer wq.EventUnregister(&entry)
	terr = ep.Connect(tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFromSlice(to.Addr().AsSlice()), Port: to.Port()})
	if _, started := terr.(*tcpip.ErrConnectStarted); started {
		select {
		case <-ctx.Done():
			ep.Close()
			return nil, ctx.Err()
		case <-n.closed:
			ep.Close()
			return nil, net.ErrClosed
		case <-done:
			terr = ep.LastError()
		}
	}
	if terr != nil {
		ep.Close()
		return nil, errors.New(terr.String())
	}
	return gonet.NewTCPConn(&wq, ep), nil
}
