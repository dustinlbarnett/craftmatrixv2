package observe

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"craftmatrix/internal/observe/logstore"
)

// socketEnv names the API sockets of real engines, separated by commas, such
// as /var/run/docker.sock,/run/user/1000/podman/podman.sock. They need the
// image busybox. The tests create and remove their own containers only.
const socketEnv = "CRAFTMATRIX_TEST_ENGINES"

type realEngine struct {
	hc     http.Client
	socket string
}

func (e *realEngine) call(t *testing.T, method, path, body string) {
	t.Helper()
	req, _ := http.NewRequest(method, "http://e/v1.44"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res, err := e.hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if b, _ := io.ReadAll(res.Body); res.StatusCode >= 400 && method != "DELETE" {
		t.Fatalf("%s %s: %s %s", method, path, res.Status, b)
	}
}

// run starts a shell script as an instance's container.
func (e *realEngine) run(t *testing.T, name, instance, logSize, script string) {
	t.Helper()
	remove := func() { e.call(t, "DELETE", "/containers/"+name+"?force=true", "") }
	remove()
	t.Cleanup(remove)
	e.call(t, "POST", "/containers/create?name="+name, fmt.Sprintf(`{"Image":"docker.io/library/busybox:latest","Cmd":["sh","-c",%q],"Labels":{%q:%q},"StopTimeout":1,
		"HostConfig":{"NetworkMode":"none","Binds":["%s-data:/data"],"LogConfig":{"Type":"json-file","Config":{"max-size":%q,"max-file":"3"}}}}`,
		script, instanceLabel, instance, instance, logSize))
	e.call(t, "POST", "/containers/"+name+"/start", "")
}

func realEngines(t *testing.T, f func(t *testing.T, e *realEngine)) {
	sockets := os.Getenv(socketEnv)
	if sockets == "" {
		t.Skip(socketEnv + " is not set")
	}
	t.Parallel()
	for s := range strings.SplitSeq(sockets, ",") {
		t.Run(strings.ReplaceAll(s, "/", "_"), func(t *testing.T) {
			t.Parallel()
			e := &realEngine{socket: s}
			e.hc.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", s)
			}}
			t.Cleanup(func() { e.call(t, "DELETE", "/volumes/"+server+"-data?force=true", "") })
			f(t, e)
		})
	}
}

func (e *realEngine) wait(t *testing.T, a *agent, what string, ok func([]string) bool) []string {
	t.Helper()
	for end := time.Now().Add(40 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if got := a.texts(t); ok(got) {
			return got
		}
	}
	got := a.texts(t)
	t.Fatalf("still waiting for %s. %d lines, the last are %q", what, len(got), got[max(0, len(got)-5):])
	return nil
}

func last(want string) func([]string) bool {
	return func(got []string) bool { return len(got) > 0 && got[len(got)-1] == want }
}

func count(from, to int) (out []string) {
	for i := from; i <= to; i++ {
		out = append(out, fmt.Sprintf("n %d", i))
	}
	return out
}

// Every line must be there exactly once: while the agent restarts, after a
// crash of the server, and after its container is recreated and removed.
func TestRealEngineCapture(t *testing.T) {
	realEngines(t, func(t *testing.T, e *realEngine) {
		e.run(t, "cm-test-1", server, "20m", `i=0; while [ $i -lt 3000 ]; do i=$((i+1)); echo "n $i"; [ $((i%50)) = 0 ] && sleep 0.1; done
			mkdir -p /data/crash-reports; echo "it broke" >/data/crash-reports/crash-1.txt; exit 1`)
		a := start(t, t.TempDir(), e.socket)
		for range 4 {
			time.Sleep(700 * time.Millisecond)
			a.stop()
			time.Sleep(300 * time.Millisecond)
			a.start(t)
		}
		want := append(count(1, 3000), "Crash report crash-1.txt", "it broke")
		e.wait(t, a, "the crash report", last("it broke"))
		a.has(t, want)

		long := strings.Repeat("x", 40_000)
		e.run(t, "cm-test-2", server, "20m", `echo new; head -c 40000 /dev/zero | tr '\0' x; echo; echo error >&2; sleep 1; echo last`)
		a.BeforeRemove(context.Background(), server, "cm-test-1")
		e.call(t, "DELETE", "/containers/cm-test-1?force=true", "")
		e.call(t, "POST", "/containers/cm-test-2/wait", "")
		a.BeforeRemove(context.Background(), server, "cm-test-2")
		e.call(t, "DELETE", "/containers/cm-test-2?force=true", "")
		got := a.texts(t)
		rest := got[len(want):]
		slices.Sort(rest) // the engine does not keep the order of two streams
		if !slices.Equal(rest, []string{"error", "last", "new", long}) {
			t.Errorf("got %d lines: %.300q", len(rest), rest)
		}
		a.stop()
		a.start(t)
		if again := a.texts(t); len(again) != len(got) {
			t.Errorf("%d lines after the removal, %d before", len(again), len(got))
		}
		if g := a.page(t).Gaps; len(g) != 0 {
			t.Errorf("got %v", g)
		}
	})
}

// The engine deletes old output while the agent follows, and while it is off.
func TestRealEngineRotation(t *testing.T) {
	realEngines(t, func(t *testing.T, e *realEngine) {
		other := "00000000-0000-4000-8000-000000000002"
		t.Cleanup(func() { e.call(t, "DELETE", "/volumes/"+other+"-data?force=true", "") })
		a := start(t, t.TempDir(), e.socket)
		e.run(t, "cm-test-3", other, "20k", `sleep 2; i=0; while [ $i -lt 4000 ]; do i=$((i+1)); echo "n $i"; [ $((i%20)) = 0 ] && sleep 0.02; done
			while [ ! -e /data/go ]; do sleep 0.1; done; while [ $i -lt 20000 ]; do i=$((i+1)); echo "n $i"; done; echo end; sleep 60`)
		read := func() logstore.Page {
			if l, ok := a.store.Find(other); ok {
				p, _ := l.Read(context.Background(), logstore.Query{Limit: 100_000})
				return p
			}
			return logstore.Page{}
		}
		until := func(text string) logstore.Page {
			for end := time.Now().Add(40 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
				if p := read(); len(p.Items) > 0 && p.Items[len(p.Items)-1].Text == text {
					return p
				}
			}
			p := read()
			t.Fatalf("still waiting for %q, with %d lines, gaps %v", text, len(p.Items), p.Gaps)
			return p
		}
		p := until("n 4000")
		if len(p.Items) != 4000 || len(p.Gaps) != 0 {
			t.Errorf("following lost lines: got %d, gaps %v", len(p.Items), p.Gaps)
		}
		a.stop()
		time.Sleep(1100 * time.Millisecond) // Podman has whole seconds only
		e.run(t, "cm-test-4", other, "20k", `touch /data/go`)
		time.Sleep(3 * time.Second)
		a.start(t)
		p = until("end")
		if len(p.Items) >= 20000 || len(p.Gaps) != 1 || p.Gaps[0].Reason != logstore.AgentStopped {
			t.Errorf("got %d lines, gaps %v", len(p.Items), p.Gaps)
		}
	})
}

func TestRealEngineUsage(t *testing.T) {
	realEngines(t, func(t *testing.T, e *realEngine) {
		third := "00000000-0000-4000-8000-000000000003"
		t.Cleanup(func() { e.call(t, "DELETE", "/volumes/"+third+"-data?force=true", "") })
		e.run(t, "cm-test-5", third, "20k", `x=$(head -c 30000000 /dev/zero | tr '\0' x); while :; do :; done`)
		time.Sleep(2 * time.Second)
		s, err := newSampler(Options{Socket: e.socket, StateDir: t.TempDir()}, newEngine(e.socket))
		if err != nil {
			t.Fatal(err)
		}
		s.measure(context.Background(), time.Now(), true)
		time.Sleep(3 * time.Second)
		if cpu, _, err := s.engine.usage(context.Background(), "cm-test-5"); err == nil && cpu == 0 {
			t.Skip("this engine reports no use, as rootless Podman without cgroups v2")
		}
		for _, x := range s.measure(context.Background(), time.Now(), false) {
			if x.Instance != nil && *x.Instance == third {
				t.Logf("%.2f cores, %d MB", x.CPU, x.Memory)
				if x.CPU < 0.3 || x.CPU > 1.1 || x.Memory < 25 || x.Memory > 200 {
					t.Error("one busy core and about 60 MB were expected")
				}
				return
			}
		}
		t.Error("the container was not measured")
	})
}
