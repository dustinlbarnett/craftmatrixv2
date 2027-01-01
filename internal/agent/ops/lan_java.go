package ops

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/ipv4"
)

// The Java edition does not ask who is there. It listens for servers that
// announce themselves, and connects to the sender's address and the port in
// the message. That only works from the host itself, because a container has an
// address that players cannot reach.

// javaLAN is where every Java game listens while its server list is open.
var javaLAN = netip.MustParseAddrPort("224.0.2.60:4445")

const (
	announceEvery = 1500 * time.Millisecond // as the game itself does. An entry disappears without it
	announceTurns = 4                       // of these between two looks at which proxies run
)

// announced reports whether Java games in the network should list a proxy.
func (s Spec) announced() bool {
	return s.proxy() && s.Settings.LANVisible != nil && *s.Settings.LANVisible && s.Network.Bind == "public" && s.Network.HostPort != nil
}

// miniTag is a tag for colors and styles in the welcome message of Velocity.
var miniTag = regexp.MustCompile(`</?[#!a-z][^<>]*>`)

func (s Spec) announcement() string {
	name := ""
	if s.Settings.MOTD != nil {
		name = plain(miniTag.ReplaceAllString(colors.ReplaceAllString(*s.Settings.MOTD, ""), ""))
		name = strings.NewReplacer("[", "", "]", "").Replace(name) // they end the name
	}
	if name == "" {
		name = s.Name
	}
	return fmt.Sprintf("[MOTD]%s[/MOTD][AD]%d[/AD]", name, *s.Network.HostPort)
}

// lanSource is the address of the host in the private network of an
// interface, or nothing if there is none to announce servers in.
func lanSource(i net.Interface) netip.Addr {
	if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagMulticast == 0 || i.Flags&net.FlagLoopback != 0 {
		return netip.Addr{}
	}
	list, _ := i.Addrs()
	for _, a := range list {
		if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Is4() && p.Addr().IsPrivate() {
			return p.Addr()
		}
	}
	return netip.Addr{}
}

// announce sends messages into the network of one interface.
func announce(i net.Interface, from netip.Addr, messages []string) error {
	c, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(from, 0)))
	if err != nil {
		return err
	}
	defer c.Close()
	if err := ipv4.NewPacketConn(c).SetMulticastInterface(&i); err != nil {
		return err
	}
	for _, m := range messages {
		if _, err := c.WriteToUDPAddrPort([]byte(m), javaLAN); err != nil {
			return err
		}
	}
	return nil
}

// AnnounceOnLAN tells Java games in the networks of this host about the
// proxies that want it, until ctx ends.
func (o *Ops) AnnounceOnLAN(ctx context.Context) {
	t := time.NewTicker(announceEvery)
	defer t.Stop()
	var messages []string
	failing := map[string]bool{} // by interface, so that each is logged once
	for turn := 0; ; turn++ {
		if turn%announceTurns == 0 {
			messages = o.announcements(ctx)
		}
		if len(messages) > 0 {
			list, err := net.Interfaces()
			if err != nil {
				slog.Error("reading the networks of this host", "error", err)
			}
			for _, i := range list {
				from := lanSource(i)
				if !from.IsValid() {
					continue
				}
				err := announce(i, from, messages)
				if err != nil && !failing[i.Name] {
					slog.Warn("Java games in a local network cannot find the proxies of this host", "interface", i.Name, "error", err)
				}
				failing[i.Name] = err != nil
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// announcements returns a message for each proxy that wants it and runs now.
func (o *Ops) announcements(ctx context.Context) []string {
	var out []string
	for _, r := range o.store.all() {
		if !r.Spec.announced() {
			continue
		}
		if c, err := o.engine.Inspect(ctx, containerName(r.ID)); err == nil && c.State.Running {
			out = append(out, r.Spec.announcement())
		}
	}
	return out
}
