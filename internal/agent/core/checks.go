package core

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// Check is one result of looking at the host. The names are in HostCheck.
type Check struct {
	Name    string  `json:"name"`
	Result  string  `json:"result"` // pass, warn or fail
	Message *string `json:"message"`
}

func result(name, res, format string, a ...any) Check {
	msg := fmt.Sprintf(format, a...)
	if msg == "" {
		return Check{name, res, nil}
	}
	return Check{name, res, &msg}
}

func pass(name string) Check { return Check{name, "pass", nil} }

// OSRelease reads /etc/os-release.
func OSRelease() map[string]string {
	out := map[string]string{}
	b, _ := os.ReadFile("/etc/os-release")
	for line := range strings.Lines(string(b)) {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok {
			if s, err := strconv.Unquote(v); err == nil {
				v = s
			}
			out[k] = strings.Trim(v, "'")
		}
	}
	return out
}

func major(v string) int {
	n, _ := strconv.Atoi(strings.SplitN(v, ".", 2)[0])
	return n
}

// CheckLinux accepts Ubuntu LTS, Debian and Rocky Linux.
func CheckLinux(r map[string]string) Check {
	name, v := r["PRETTY_NAME"], major(r["VERSION_ID"])
	ok := false
	switch r["ID"] {
	case "ubuntu":
		ok = v >= 22 && v%2 == 0 && strings.HasSuffix(r["VERSION_ID"], ".04")
	case "debian":
		ok = v >= 12
	case "rocky":
		ok = v >= 9
	default:
		return result("linux_version", "fail", "%s is not supported. Use Ubuntu LTS 22.04 or newer, Debian 12 or newer, or Rocky Linux 9 or newer", name)
	}
	if !ok {
		return result("linux_version", "fail", "%s is not supported. Use an Ubuntu LTS release from 22.04, Debian 12 or newer, or Rocky Linux 9 or newer", name)
	}
	return pass("linux_version")
}

func CheckSystemd() Check {
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return result("systemd", "fail", "This host was not started with systemd, which the agent needs to run as a service")
	}
	return pass("systemd")
}

func CheckDisk(dirs ...string) Check {
	_, free, err := DiskSpace(dirs...)
	switch {
	case err != nil:
		return result("disk_space", "warn", "Free disk space cannot be measured: %v", err)
	case free < 2<<10:
		return result("disk_space", "fail", "Only %d MB of disk space is free. Free up at least 2 GB, better 10 GB", free)
	case free < 10<<10:
		return result("disk_space", "warn", "Only %.1f GB of disk space is free. A server and its world often need 10 GB", float64(free)/1024)
	}
	return pass("disk_space")
}

func CheckClock() Check {
	var t unix.Timex
	state, err := unix.Adjtimex(&t)
	if err == nil && (state == unix.TIME_ERROR || t.Status&unix.STA_UNSYNC != 0) {
		return result("clock", "warn", "The clock is not synchronized, and certificates need the right time. Turn on time synchronization with: timedatectl set-ntp true")
	}
	return pass("clock")
}

// sites are what the server images download from.
var sites = []string{"https://registry-1.docker.io/v2/", "https://fill.papermc.io/v3/projects/paper", "https://piston-meta.mojang.com/mc/game/version_manifest_v2.json"}

func CheckInternet(ctx context.Context) Check {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	bad := make([]string, len(sites))
	var wg sync.WaitGroup
	for i, u := range sites {
		wg.Go(func() {
			req, err := http.NewRequestWithContext(ctx, http.MethodHead, u, nil)
			if err != nil {
				return
			}
			req.Header.Set("User-Agent", "craftmatrix-agent/"+Version)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				bad[i] = req.URL.Host
				return
			}
			res.Body.Close() // any answer proves that the site is reachable
		})
	}
	wg.Wait()
	bad = slices.DeleteFunc(bad, func(s string) bool { return s == "" })
	if len(bad) > 0 {
		return result("internet", "warn", "No answer from %s. New servers cannot be downloaded until outgoing HTTPS to it works", strings.Join(bad, ", "))
	}
	return pass("internet")
}

// CheckBackendPorts warns about other programs in the backend range. own are
// the ports that the platform's servers use.
func CheckBackendPorts(minPort, maxPort int, own []int) Check {
	var taken []string
	for _, l := range Listeners() {
		if l.Port >= minPort && l.Port <= maxPort && !slices.Contains(own, l.Port) {
			taken = append(taken, strconv.Itoa(l.Port))
		}
	}
	if len(taken) > 0 {
		slices.Sort(taken)
		return result("ports", "warn", "Other programs use these ports of the backend range %d-%d: %s", minPort, maxPort, strings.Join(slices.Compact(taken), ", "))
	}
	return pass("ports")
}

type checkState struct {
	sync.Mutex
	list []Check
}

// results adds the engine check, which is fresh in every status.
func (c *checkState) results(engineErr error) []Check {
	c.Lock()
	defer c.Unlock()
	out := append([]Check{}, c.list...)
	if engineErr != nil {
		return append(out, result("engine", "fail", "The container engine does not answer: %v", engineErr))
	}
	return append(out, pass("engine"))
}

// runChecks repeats the checks once a day, or hourly while something is wrong.
func (s *Server) runChecks(ctx context.Context) {
	for {
		list := s.checkHost(ctx)
		s.checks.Lock()
		s.checks.list = list
		s.checks.Unlock()
		wait := 24 * time.Hour
		if slices.ContainsFunc(list, func(c Check) bool { return c.Result != "pass" }) {
			wait = time.Hour
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (s *Server) checkHost(ctx context.Context) []Check {
	engine, engineErr := s.engineInfo(ctx)
	memory := pass("memory_limits")
	if engineErr == nil && !engine.MemoryLimits {
		fix := "Turn on the memory controller of the kernel"
		if engine.Rootless {
			fix = "Rootless Podman needs cgroups v2 with the memory controller. Run the installer again to give it access"
		}
		memory = result("memory_limits", "warn", "The container engine cannot enforce memory limits here, so a server can use more than its share. %s", fix)
	}
	firewall, network := pass("firewall"), pass("private_network")
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	h, err := s.Network.Helper(c)
	cancel()
	switch {
	case err != nil:
		firewall = result("firewall", "fail", "The network helper does not answer, so the firewall rule for backend ports cannot be confirmed. Check the service craftmatrix-net: %v", err)
	case h.FirewallError != "":
		firewall = result("firewall", "fail", "The firewall rule for backend ports is missing: %s", h.FirewallError)
	}
	switch rev := s.Network.Revision(); {
	case s.Config.Network == NetworkShared:
		if !hasAddress(s.Config.PrivateAddress) {
			network = result("private_network", "fail", "This host no longer has the private address %s. Run the installer again", s.Config.PrivateAddress)
		}
	case err != nil:
		network = result("private_network", "fail", "The network helper does not answer")
	case h.NetworkError != "":
		network = result("private_network", "fail", "WireGuard has a problem: %s", h.NetworkError)
	case rev != nil && h.Revision != *rev:
		network = result("private_network", "fail", "WireGuard does not use the current list of hosts")
	}
	return []Check{CheckLinux(OSRelease()), CheckSystemd(), CheckDisk(engine.DataDir, s.Config.StateDir),
		CheckBackendPorts(s.Config.BackendPortMin, s.Config.BackendPortMax, s.Backend.UsedPorts()),
		CheckClock(), CheckInternet(ctx), memory, firewall, network}
}

func hasAddress(a string) bool {
	addrs, err := net.InterfaceAddrs()
	return err != nil || slices.ContainsFunc(addrs, func(x net.Addr) bool {
		n, ok := x.(*net.IPNet)
		return ok && n.IP.String() == a
	})
}
