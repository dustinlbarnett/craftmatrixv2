package ops

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"slices"
	"strconv"
	"time"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/ops/engine"
)

func putVarint(b []byte, v uint32) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

func readVarint(r io.ByteReader) (uint32, error) {
	var v uint32
	for i := range 5 {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		v |= uint32(b&0x7f) << (7 * i)
		if b&0x80 == 0 {
			return v, nil
		}
	}
	return 0, errors.New("number too long")
}

// answer is what a server says to a status ping.
type answer struct {
	version string
	players core.Players
}

// status asks a running instance for its players over the network, which costs
// much less than the process that ping starts in the container.
func (o *Ops) status(ctx context.Context, r Record, c engine.Container) (core.Players, error) {
	if address := o.address(ctx, r, c); address != "" {
		ask := pingAddress
		if r.Spec.bedrock() {
			ask = pingBedrock
		}
		if a, err := ask(ctx, address, time.Second); err == nil {
			return a.players, nil
		}
	}
	return o.ping(ctx, r)
}

// address is where the agent can reach an instance, or empty. The networks of
// a rootless engine are out of its reach, but published ports are not.
func (o *Ops) address(ctx context.Context, r Record, c engine.Container) string {
	i, err := o.engineInfo(ctx)
	if err != nil {
		return ""
	}
	if ip := containerIP(c); !i.Rootless {
		if ip == "" {
			return ""
		}
		return net.JoinHostPort(ip, strconv.Itoa(r.Spec.listens()))
	}
	n := r.Spec.Network
	if n.HostPort == nil {
		return ""
	}
	host := "127.0.0.1"
	switch n.Bind {
	case "public":
	case "private":
		if host, err = o.PrivateAddress(); err != nil {
			return ""
		}
	default:
		return ""
	}
	return net.JoinHostPort(host, strconv.Itoa(*n.HostPort))
}

// containerIP is the address in the network of a rootful engine.
func containerIP(c engine.Container) string {
	for _, name := range slices.Sorted(maps.Keys(c.NetworkSettings.Networks)) {
		if ip := c.NetworkSettings.Networks[name].IPAddress; ip != "" {
			return ip
		}
	}
	return ""
}

// geyserTimeout is how long Geyser may need after the proxy answers.
const geyserTimeout = time.Minute

// waitGeyser returns once Geyser takes Bedrock players. They ask for a
// connection with HTTP. An open port says nothing, because the engine opens it.
func (o *Ops) waitGeyser(ctx context.Context, r Record) error {
	name := containerName(r.ID)
	i, err := o.engineInfo(ctx)
	if err != nil {
		return engineError(err)
	}
	c, err := o.engine.Inspect(ctx, name)
	if err != nil {
		return engineError(err)
	}
	ip := "127.0.0.1"
	if !i.Rootless {
		ip = containerIP(c)
	}
	address := "http://" + net.JoinHostPort(ip, strconv.Itoa(r.Spec.Network.Bedrock.Port)) + "/v1/join"
	client := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	for end := time.Now().Add(geyserTimeout); time.Now().Before(end); {
		req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
		if err != nil {
			return err
		}
		if res, err := client.Do(req); err == nil {
			res.Body.Close()
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(o.Poll):
		}
	}
	return o.withLog(name, core.Failf("health_check_failed", "Geyser did not start, so Bedrock players could not join. The log says why"))
}

// pingAddress asks a Minecraft server for its status.
func pingAddress(ctx context.Context, address string, connect time.Duration) (answer, error) {
	d := net.Dialer{Timeout: connect}
	c, err := d.DialContext(ctx, "tcp", address)
	if err != nil {
		return answer{}, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	host, _, _ := net.SplitHostPort(address)
	hello := putVarint(nil, 0)
	hello = putVarint(hello, 0xffffffff) // protocol -1: only a status
	hello = putVarint(hello, uint32(len(host)))
	hello = append(hello, host...)
	hello = append(hello, 0x63, 0xdd, 1)
	msg := append(putVarint(nil, uint32(len(hello))), hello...)
	if _, err = c.Write(append(msg, 1, 0)); err != nil {
		return answer{}, err
	}
	r := bufio.NewReader(c)
	var head [3]uint32 // packet size, packet id, text size
	for i := range head {
		if head[i], err = readVarint(r); err != nil {
			return answer{}, err
		}
	}
	if head[1] != 0 || head[2] > 1<<20 {
		return answer{}, errors.New("unexpected status answer")
	}
	b := make([]byte, head[2])
	if _, err = io.ReadFull(r, b); err != nil {
		return answer{}, err
	}
	var out struct {
		Version struct{ Name string }
		Players struct{ Online, Max int }
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return answer{}, err
	}
	name := []rune(plain(colors.ReplaceAllString(out.Version.Name, "")))
	return answer{string(name[:min(len(name), 100)]), core.Players{Online: out.Players.Online, Max: out.Players.Max}}, nil
}
