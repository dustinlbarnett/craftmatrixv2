package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/core/netd"
)

// newBinary lies beside the agent, where programs may run on every host.
const newBinary = binary + ".new"

// Update installs the program that the root helper has checked, by running its
// installer. If that fails, the version from before comes back. The running
// program is still the old one, which is known to work on this host.
func Update() error {
	if os.Geteuid() != 0 {
		return errors.New("an update needs root")
	}
	u, err := netd.ReadUpdate(netd.StateDir)
	if err != nil {
		return err
	}
	if u == nil || u.State != "running" {
		return errors.New("there is no update to install. The console starts them")
	}
	err = applyUpdate()
	os.Remove(newBinary)
	os.Remove(netd.StagedAgent(netd.StateDir))
	u.State = "succeeded"
	if err != nil {
		text := err.Error()
		text = strings.ToUpper(text[:1]) + text[1:] // the console shows it as a sentence
		u.State, u.Message = "failed", &text
	}
	return errors.Join(err, netd.WriteUpdate(netd.StateDir, *u))
}

func applyUpdate() error {
	c, err := core.LoadConfig(core.ConfigPath)
	if err != nil {
		return err
	}
	before, err := takeSnapshot(binary, core.ConfigPath, "/etc/systemd/system/"+agentUnit, "/etc/systemd/system/"+netUnit)
	if err != nil {
		return err
	}
	program, err := os.ReadFile(netd.StagedAgent(netd.StateDir))
	if err != nil {
		return err
	}
	if err := core.WriteFile(newBinary, program, 0o755); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), core.UpdateTime-3*time.Minute)
	defer cancel()
	run := exec.CommandContext(ctx, newBinary, "install", "--yes")
	run.Env = append(os.Environ(), "HOME=/root")
	run.WaitDelay = 5 * time.Second
	var out bytes.Buffer
	run.Stdout = io.MultiWriter(os.Stdout, &out)
	run.Stderr = run.Stdout
	failed := run.Run()
	if failed == nil {
		return nil
	}
	reason := whyFailed(out.String(), failed)
	changed, err := before.restore()
	if err != nil {
		return fmt.Errorf("the update failed, and the version from before could not be put back: %w. The update failed because: %s", err, reason)
	}
	if !changed {
		return fmt.Errorf("the update stopped before it changed the agent. %s", reason)
	}
	if err := restartOld(c); err != nil {
		return fmt.Errorf("the update failed, and version %s does not start again: %w. The update failed because: %s", core.Version, err, reason)
	}
	return fmt.Errorf("the update failed, so version %s runs again. %s", core.Version, reason)
}

func restartOld(c core.Config) error {
	u := newUI()
	if _, err := u.sh("systemctl", "daemon-reload"); err != nil {
		return err
	}
	if _, err := u.sh("systemctl", "restart", netUnit); err != nil {
		return err
	}
	if _, err := u.sh("systemctl", "restart", agentUnit); err != nil {
		return err
	}
	_, port, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return err
	}
	for range 60 {
		if answers(port) {
			return nil
		}
		time.Sleep(time.Second)
	}
	return errors.New(u.journal(agentUnit))
}

// whyFailed finds the installer's own explanation in what it printed.
func whyFailed(out string, err error) string {
	text := err.Error()
	if i := strings.LastIndex("\n"+out, "\nError: "); i >= 0 {
		text = out[i+len("Error: "):]
	}
	text, _, _ = strings.Cut(text, "\nFix the problem, then run") // the console has a button instead
	if r := []rune(strings.TrimSpace(text)); len(r) > 1000 {
		return string(r[:1000]) + "..."
	} else {
		return string(r)
	}
}

type snapshot []savedFile

type savedFile struct {
	path    string
	content []byte
	mode    fs.FileMode
}

func takeSnapshot(paths ...string) (s snapshot, err error) {
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		s = append(s, savedFile{p, b, info.Mode().Perm()})
	}
	return s, nil
}

// restore puts back what is different now.
func (s snapshot) restore() (changed bool, err error) {
	for _, f := range s {
		if now, err := os.ReadFile(f.path); err == nil && bytes.Equal(now, f.content) {
			continue
		}
		changed = true
		err = errors.Join(err, core.WriteFile(f.path, f.content, f.mode))
	}
	return changed, err
}
