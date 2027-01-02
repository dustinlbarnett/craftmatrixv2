package main

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"crypto/md5"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// login joins as a player without an account, up to the point where the
// proxy or server accepts or refuses. It returns the reason of a refusal.
func login(port int, name string) (refused string, err error) {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 5*time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(20 * time.Second))
	compressed := false
	text := func(s string) []byte { return append(binary.AppendUvarint(nil, uint64(len(s))), s...) }
	send := func(id byte, body ...[]byte) {
		p := append([]byte{id}, bytes.Join(body, nil)...)
		if compressed {
			p = append([]byte{0}, p...) // too short to be worth it
		}
		c.Write(append(binary.AppendUvarint(nil, uint64(len(p))), p...))
	}
	const protocol = 774 // 1.21.11
	send(0, binary.AppendUvarint(nil, protocol), text("localhost"), binary.BigEndian.AppendUint16(nil, uint16(port)), []byte{2})
	send(0, text(name), make([]byte, 16))
	r := bufio.NewReader(c)
	for {
		n, err := binary.ReadUvarint(r)
		if err != nil {
			return "", err
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(r, b); err != nil {
			return "", err
		}
		p := bytes.NewBuffer(b)
		if compressed {
			if size, _ := binary.ReadUvarint(p); size > 0 {
				z, err := zlib.NewReader(p)
				if err != nil {
					return "", err
				}
				b, _ := io.ReadAll(z)
				p = bytes.NewBuffer(b)
			}
		}
		id, _ := binary.ReadUvarint(p)
		switch id {
		case 0: // refused
			return p.String(), nil
		case 1:
			return "", errors.New("it asks for a Mojang account")
		case 2: // welcome. Stay until the proxy has connected to the server
			send(3)
			c.SetDeadline(time.Now().Add(8 * time.Second))
			io.Copy(io.Discard, r)
			return "", nil
		case 3:
			compressed = true
		case 4: // a question for proxies. Players do not understand it
			question, _ := binary.ReadUvarint(p)
			send(2, binary.AppendUvarint(nil, question), []byte{0})
		}
	}
}

// uuidOf is what the proxy gives players without a Mojang account. It only gets
// into the server's log when the server believes the proxy.
func uuidOf(name string) string {
	b := md5.Sum([]byte("OfflinePlayer:" + name))
	b[6], b[8] = b[6]&0x0f|0x30, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// TestRealForwarding puts the real Paper behind the real Velocity.
func TestRealForwarding(t *testing.T) { realForwarding(t, "paper") }

// TestRealFabric does the same with the real Fabric, Fabric API and FabricProxy-Lite.
func TestRealFabric(t *testing.T) { realForwarding(t, "fabric") }

// TestRealNeoForge does the same with the real NeoForge and Proxy Compatible Forge.
func TestRealNeoForge(t *testing.T) { realForwarding(t, "neoforge") }

func realForwarding(t *testing.T, software string) {
	image := "localhost/cm-test-" + software
	a := start(t)
	proxy, server := newID(61), newID(62)
	wipe(t, proxy, server)
	engineCall(t, "DELETE", "/networks/cm-test-net2", nil)
	t.Cleanup(func() { engineCall(t, "DELETE", "/networks/cm-test-net2", nil) })
	if engineCall(t, "GET", "/images/"+image+"/json", nil) != 200 {
		t.Skip("the image " + image + " was not built")
	}
	a.ok(deploy(server, with(spec(server, 25600), func(o obj) {
		o["software"], o["image"], o["memory_mb"], o["forwarding_secret"] = software, image, 2048, secret
		o["network"] = obj{"bind": "private", "host_port": a.port + 2, "proxy_network": "cm-test-net2"}
		o["settings"].(obj)["whitelist_enabled"] = false
	})))
	a.ok(deploy(proxy, obj{"name": "proxy", "kind": "proxy", "software": "velocity", "minecraft_version": nil, "image": "localhost/cm-test-proxy", "memory_mb": 512,
		"cpu_limit": nil, "stop_timeout_seconds": 30, "volume_name": "cm-test-" + proxy, "forwarding_secret": secret,
		"settings": obj{"motd": "Hi", "max_players": 77}, "network": obj{"bind": "public", "host_port": a.port + 1, "proxy_network": "cm-test-net2"}}))
	a.ok(obj{"action": "configure_proxy", "instance_id": proxy, "revision": 1, "forwarding_secret": secret, "forced_hosts": []obj{},
		"backends": []obj{{"alias": "lobby", "address": "cm-" + server, "port": 25565, "default_order": 1}}})

	if reason, err := login(a.port+1, "Alice"); err == nil || !strings.Contains(err.Error(), "Mojang") {
		t.Errorf("the proxy does not check accounts: %q %v", reason, err)
	}
	reason, err := login(a.port+2, "Alice")
	if err != nil || !strings.Contains(reason, "Velocity") {
		t.Errorf("the server takes players who do not come from the proxy: %q %v", reason, err)
	}

	// There is no Mojang account to test with, so turn the check of the proxy
	// off behind the agent's back.
	a.changeProxy(proxy, withoutAccounts)
	a.joined(server, "Bob", uuidOf("Bob"))
	a.changeProxy(proxy, `echo wrong > /server/forwarding.secret`)
	a.joined(server, "Carol", "Carol")
	if strings.Contains(a.logs(server), uuidOf("Carol")) {
		t.Error("the server accepts a proxy with the wrong secret")
	}
	a.ok(obj{"action": "stop", "instance_id": server, "warning_seconds": 0})
	want(t, "log", a.logs(server), "All dimensions are saved")
}

const withoutAccounts = `sed -i 's/online-mode = true/online-mode = false/' /server/velocity.toml && grep -q 'online-mode = false' /server/velocity.toml`

// changeProxy changes a file of a proxy behind the agent's back, and restarts it.
func (a *agent) changeProxy(proxy, change string) {
	a.exec(proxy, "sh", "-c", change)
	engineCall(a.t, "POST", "/containers/cm-"+proxy+"/restart?t=20", nil)
	eventually(a.t, time.Minute, func() error {
		if a.instance(proxy)["state"] != "running" || a.instance(proxy)["players"] == nil {
			return errors.New("the proxy does not run")
		}
		c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", a.port+1), time.Second)
		if err == nil {
			c.Close()
		}
		return err
	})
	time.Sleep(5 * time.Second) // rootless Podman accepts before the proxy does
}

// joined waits for a line about a player in the log of a server behind the proxy.
func (a *agent) joined(server, name, line string) {
	a.t.Helper()
	eventually(a.t, time.Minute, func() error {
		reason, err := login(a.port+1, name) // the proxy may still be starting
		if log := a.logs(server); !strings.Contains(log, line) {
			return fmt.Errorf("the server's log has no %q. The player got %q %v. Log:\n%s", line, reason, err, log[max(0, len(log)-1500):])
		}
		return nil
	})
}
