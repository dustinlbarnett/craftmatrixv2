package ops

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"time"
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

// pingAddress asks a Minecraft server elsewhere for its status and returns
// its version.
func pingAddress(ctx context.Context, address string) (string, error) {
	d := net.Dialer{Timeout: 5 * time.Second}
	c, err := d.DialContext(ctx, "tcp", address)
	if err != nil {
		return "", err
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
		return "", err
	}
	r := bufio.NewReader(c)
	var head [3]uint32 // packet size, packet id, text size
	for i := range head {
		if head[i], err = readVarint(r); err != nil {
			return "", err
		}
	}
	if head[1] != 0 || head[2] > 1<<20 {
		return "", errors.New("unexpected status answer")
	}
	b := make([]byte, head[2])
	if _, err = io.ReadFull(r, b); err != nil {
		return "", err
	}
	var out struct{ Version struct{ Name string } }
	if err := json.Unmarshal(b, &out); err != nil {
		return "", err
	}
	name := []rune(plain(colors.ReplaceAllString(out.Version.Name, "")))
	return string(name[:min(len(name), 100)]), nil
}
