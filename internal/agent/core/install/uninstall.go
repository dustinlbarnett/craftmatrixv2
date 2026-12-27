package install

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/core/netd"
)

// RemoveCommand is the hidden command that stops and removes all servers. The
// uninstaller runs it as the agent's user, because rootless containers belong
// to that user.
const RemoveCommand = "remove-servers"

// Uninstall removes the agent. Without --delete-data, every volume stays.
func Uninstall(args []string) error {
	i := &installer{ui: newUI(), release: core.OSRelease()}
	f := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	yes := f.Bool("yes", false, "do not ask for confirmation")
	data := f.Bool("delete-data", false, "also delete all worlds, backups, logs and settings of the servers. This cannot be undone")
	if err := f.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if os.Geteuid() != 0 {
		return errors.New("the uninstaller needs root. Run it with sudo")
	}
	c, err := core.LoadConfig(core.ConfigPath)
	if errors.Is(err, fs.ErrNotExist) {
		return errors.New("the agent is not installed on this host")
	} else if err != nil {
		return err
	}
	if err := core.ReadJSONFile(recordPath, &i.record); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	uid, _, err := userID()
	if err != nil {
		return err
	}

	i.say("The uninstaller will:\n" +
		"  - Stop all servers and proxies of the platform on this host, and remove their containers\n" +
		"  - Remove the agent, its services, its certificate, its firewall rule and its WireGuard connection\n" +
		"  - Close the firewall ports that the installer opened")
	if *data {
		i.say("  - DELETE all worlds, backups, logs and settings of these servers. This cannot be undone")
	} else {
		i.say("  - Keep all worlds, logs and settings in their %s volumes, and all backups in %s/backups", c.EngineName, stateDir)
	}
	i.say("  - Keep %s and other installed packages\n", c.EngineName)
	if !*yes {
		if *data {
			s, err := i.ask("Type DELETE to confirm that all worlds on this host are deleted", "")
			if err != nil {
				return err
			}
			if s != "DELETE" {
				return errors.New("nothing was changed")
			}
		} else if ok, err := i.confirm("Continue?"); err != nil {
			return err
		} else if !ok {
			return errors.New("nothing was changed")
		}
	}

	i.say("Stopping all servers cleanly. This can take some minutes")
	if _, err := i.sh("systemctl", "disable", "--now", agentUnit); err != nil && !strings.Contains(err.Error(), "does not exist") {
		return err
	}
	remove := []string{"-u", User}
	if c.EngineName == "docker" {
		remove = append(remove, "-G", "docker")
	}
	remove = append(remove, "--", "env", "HOME="+home, fmt.Sprintf("XDG_RUNTIME_DIR=/run/user/%d", uid), binary, RemoveCommand)
	if *data {
		remove = append(remove, "--delete-data")
	}
	out, err := i.sh("runuser", remove...)
	if err != nil {
		return fmt.Errorf("the servers could not all be stopped and removed, so the agent stays installed: %w\nTo start the agent again, run: systemctl enable --now %s", err, agentUnit)
	}
	if out = strings.TrimSpace(out); out != "" {
		i.say("%s", out)
	}

	i.say("Removing the agent")
	i.sh("systemctl", "disable", "--now", netUnit)
	if has("nft") {
		i.sh("nft", "delete", "table", "inet", netd.Table)
	}
	i.sh("ip", "link", "delete", netd.Interface)
	for _, p := range i.record.UFW {
		i.sh("ufw", "delete", "allow", strings.Replace(p, "-", ":", 1))
	}
	for _, p := range i.record.Firewall {
		i.sh("firewall-cmd", "--permanent", "--remove-port="+p)
		i.sh("firewall-cmd", "--remove-port="+p)
	}
	gone := []string{"/etc/systemd/system/" + agentUnit, "/etc/systemd/system/" + netUnit, filepath.Dir(core.ConfigPath), netd.StateDir, binary}
	if *data {
		if c.EngineName == "podman" {
			i.sh("loginctl", "disable-linger", User)
			i.sh("systemctl", "stop", fmt.Sprintf("user@%d.service", uid))
			gone = append(gone, fmt.Sprintf("/etc/systemd/system/user@%d.service.d", uid))
		}
		gone = append(gone, home)
	} else {
		state, _ := filepath.Glob(stateDir + "/*")
		for _, p := range state {
			if n := filepath.Base(p); n != "logs" && n != "backups" { // of the servers
				gone = append(gone, p)
			}
		}
	}
	var errs []error
	for _, p := range gone {
		if err := os.RemoveAll(p); p != home || !errors.Is(err, syscall.EBUSY) { // a disk of its own can be mounted there
			errs = append(errs, err)
		}
	}
	i.sh("systemctl", "daemon-reload")
	if *data {
		_, err := i.sh("userdel", User)
		errs = append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	i.say("\nThe agent is removed. Now remove this host in the console")
	if !*data && c.EngineName == "podman" {
		i.say("The volumes belong to the user %s, so this user stays", User)
	}
	return nil
}
