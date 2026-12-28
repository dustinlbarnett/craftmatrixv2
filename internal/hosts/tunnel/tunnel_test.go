package tunnel

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// TestStream sends and receives in turns and in both directions, as HTTP does.
func TestStream(t *testing.T) {
	panel, _ := wgtypes.GeneratePrivateKey()
	host, _ := wgtypes.GeneratePrivateKey()
	udp, err := net.ListenPacket("udp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	port := udp.LocalAddr().(*net.UDPAddr).Port
	udp.Close()
	own, at := netip.MustParseAddr("10.213.0.254"), netip.MustParseAddr("10.213.0.1")
	tun := New(panel, uint16(port))
	defer tun.Close()
	if err := tun.Set(own, map[netip.Addr]string{at: host.PublicKey().String()}); err != nil {
		t.Fatal(err)
	}
	stack, n, err := netstack.CreateNetTUN([]netip.Addr{at}, nil, mtu)
	if err != nil {
		t.Fatal(err)
	}
	dev := device.NewDevice(stack, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	defer dev.Down()
	key := panel.PublicKey()
	if err := dev.IpcSet(fmt.Sprintf("private_key=%s\npublic_key=%s\nendpoint=127.0.0.1:%d\npersistent_keepalive_interval=1\nallowed_ip=%s/32\n",
		hex.EncodeToString(host[:]), hex.EncodeToString(key[:]), port, own)); err != nil {
		t.Fatal(err)
	}
	if err := dev.Up(); err != nil {
		t.Fatal(err)
	}
	l, err := n.ListenTCP(&net.TCPAddr{Port: 9443})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		c, err := l.Accept()
		if err == nil {
			io.Copy(c, c)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := tun.DialContext(ctx, "tcp", at.String()+":9443")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(20 * time.Second))
	for _, size := range []int{1, 500, 1380, 1381, 5000, 100, 300_000, 7} {
		sent, got := bytes.Repeat([]byte{byte(size)}, size), make([]byte, size)
		go c.Write(sent)
		if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, sent) {
			t.Fatalf("%d bytes: %v", size, err)
		}
	}
}
