// Package hoststest runs the mock agent for tests.
package hoststest

import (
	"bytes"
	"encoding/json"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

var build = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp("", "mock-agent-")
	if err != nil {
		return "", err
	}
	bin := filepath.Join(dir, "mock-agent")
	out, err := exec.Command("go", "build", "-o", bin, "craftmatrix/cmd/mock-agent").CombinedOutput()
	if err != nil {
		os.Stderr.Write(out)
	}
	return bin, err
})

// Agent is a running mock agent.
type Agent struct {
	Port    int
	control string
	cmd     *exec.Cmd
	stopped bool
}

// FreePort returns a port on 127.0.0.1 that nothing uses. Linux gives outgoing
// connections ports from 32768 on, so one from there could be taken again
// before the agent listens on it. Until the test ends, the UDP port with the
// same number is held, so that no other test gets this port, also not in
// another process.
func FreePort(t testing.TB) int {
	t.Helper()
	for range 100 {
		port := 20000 + rand.IntN(12000)
		addr := "127.0.0.1:" + strconv.Itoa(port)
		claim, err := net.ListenPacket("udp", addr)
		if err != nil {
			continue
		}
		if l, err := net.Listen("tcp", addr); err == nil {
			l.Close()
			t.Cleanup(func() { claim.Close() })
			return port
		}
		claim.Close()
	}
	t.Fatal("no free port")
	return 0
}

// Start runs an agent that waits for enrollment with a token. It stops with
// the test.
func Start(t testing.TB, port int, token string) *Agent {
	t.Helper()
	return StartWith(t, port, token, 20*time.Millisecond)
}

// StartWith is Start with another time for each step of a job. A test that must
// see a job while it runs needs a slow agent, or it can look too late.
func StartWith(t testing.TB, port int, token string, step time.Duration) *Agent {
	t.Helper()
	bin, err := build()
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Port: port, control: "127.0.0.1:" + strconv.Itoa(FreePort(t))}
	a.cmd = exec.Command(bin, "-listen", "127.0.0.1:"+strconv.Itoa(port), "-control", a.control, "-token", token, "-step", step.String())
	a.cmd.Stderr = os.Stderr // says why it ended, if it does
	if err := a.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Stop)
	for _, addr := range []string{a.control, "127.0.0.1:" + strconv.Itoa(port)} {
		for range 200 {
			var c net.Conn
			if c, err = net.Dial("tcp", addr); err == nil {
				c.Close()
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return a
}

// Stop ends the agent, which forgets everything.
func (a *Agent) Stop() {
	if !a.stopped {
		a.stopped = true
		a.cmd.Process.Kill()
		a.cmd.Wait()
	}
}

// Control uses one of the mock's /__mock controls, such as "offline".
func (a *Agent) Control(t testing.TB, name string, body any) {
	t.Helper()
	b, _ := json.Marshal(body)
	res, err := http.Post("http://"+a.control+"/__mock/"+name, "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("%s: %s", name, res.Status)
	}
}

// Files stands in for the installer.
func Files() fstest.MapFS {
	fs := fstest.MapFS{}
	for _, name := range []string{"install.sh", "craftmatrix-agent-linux-amd64", "craftmatrix-agent-linux-arm64", "craftmatrix-install-amd64.tar.gz", "craftmatrix-install-arm64.tar.gz"} {
		fs[name] = &fstest.MapFile{Data: []byte("test " + name)}
	}
	return fs
}

// Eventually waits until ok returns true.
func Eventually(t testing.TB, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("still waiting: %s", what)
}
