package core

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

type host struct {
	cpus                int
	memTotal, memFree   int64 // MB
	diskTotal, diskFree int64 // MB
}

// readHost measures the host. Disk space is that of the first folder that can
// be read, because the engine's own folder is often closed to the agent.
func readHost(dirs ...string) (h host, err error) {
	h.cpus = runtime.NumCPU()
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return h, err
	}
	for line := range strings.Lines(string(b)) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		kb, _ := strconv.ParseInt(f[1], 10, 64)
		switch f[0] {
		case "MemTotal:":
			h.memTotal = kb >> 10
		case "MemAvailable:":
			h.memFree = kb >> 10
		}
	}
	h.diskTotal, h.diskFree, err = DiskSpace(dirs...)
	return h, err
}

// DiskSpace returns the size and the free space in MB of the first folder
// that can be measured.
func DiskSpace(dirs ...string) (total, free int64, err error) {
	err = errors.New("no folder to measure")
	for _, d := range dirs {
		if d == "" {
			continue
		}
		var st syscall.Statfs_t
		if err = syscall.Statfs(d, &st); err == nil {
			return int64(st.Blocks) * st.Bsize >> 20, int64(st.Bavail) * st.Bsize >> 20, nil
		}
	}
	return 0, 0, fmt.Errorf("free disk space: %w", err)
}

// Listener is an open TCP port of this host.
type Listener struct {
	Port     int
	Loopback bool
}

// Listeners reads the open TCP ports from the kernel.
func Listeners() []Listener {
	var out []Listener
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		b, err := os.ReadFile(f)
		if err != nil {
			continue // no IPv6
		}
		out = append(out, parseListeners(b, "0A")...) // LISTEN
	}
	return out
}

// parseListeners returns the sockets in a state, as the kernel writes it.
func parseListeners(b []byte, state string) (out []Listener) {
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 4 || f[3] != state {
			continue
		}
		addr, port, _ := strings.Cut(f[1], ":")
		p, err := strconv.ParseUint(port, 16, 16)
		raw, err2 := hex.DecodeString(addr)
		if err != nil || err2 != nil {
			continue
		}
		// Each group of four bytes is little endian.
		loop := len(raw) == 4 && raw[3] == 127 || len(raw) == 16 && addr == "00000000000000000000000001000000"
		out = append(out, Listener{int(p), loop})
	}
	return out
}

// firstEphemeral is where Linux starts to pick ports for outgoing traffic. UDP
// has no state that tells such a socket from a server.
const firstEphemeral = 32768

// udpPorts returns the UDP ports that programs of this host wait on.
func udpPorts() (out []int) {
	for _, f := range []string{"/proc/net/udp", "/proc/net/udp6"} {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, l := range parseListeners(b, "07") { // not connected to anybody
			if l.Port < firstEphemeral {
				out = append(out, l.Port)
			}
		}
	}
	return out
}

// usedPorts returns numbers without their protocol, because an instance can
// need both.
func usedPorts(more []int) []int {
	ports := append(slices.Clone(more), udpPorts()...)
	for _, l := range Listeners() {
		ports = append(ports, l.Port)
	}
	slices.Sort(ports)
	return append([]int{}, slices.Compact(ports)...)
}
