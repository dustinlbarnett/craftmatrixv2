package install

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/core/netd"
)

const dockerSocket = "/run/docker.sock"

// decideEngine keeps the engine of an earlier run, or takes the one that is
// there, or offers to install one.
func (i *installer) decideEngine() error {
	docker, podman := hasDocker(), has("podman")
	was := ""
	if i.old != nil {
		was = i.old.EngineName
	}
	want := i.engine
	switch {
	case want != "" && want != "docker" && want != "podman":
		return fmt.Errorf("unknown container engine %q. Use docker or podman", want)
	case want != "" && was != "" && want != was && hasServers():
		return fmt.Errorf("the servers on this host run in %s, so the agent cannot change to %s. Remove them first", was, want)
	case want != "":
	case was != "":
		want = was
	case docker:
		want = "docker"
		if podman {
			i.say("  Docker and Podman are both installed. The agent will use Docker. Choose Podman with --engine podman")
		}
	case podman:
		want = "podman"
	default:
		choice := "docker"
		if i.rocky() {
			choice = "podman" // the only one in its package sources
		}
		if !i.yes {
			var err error
			if want, err = i.ask("This host has no container engine. Which one should be installed, docker or podman?", choice); err != nil {
				return err
			}
			if want != "docker" && want != "podman" {
				return errors.New("answer docker or podman")
			}
		} else {
			want = choice
		}
	}
	i.install = want == "docker" && !docker || want == "podman" && !podman
	if i.install && want == "docker" && i.rocky() {
		return errors.New("Rocky Linux has no Docker package. Use Podman, or install Docker yourself first as described on docs.docker.com")
	}
	if want == "podman" {
		if err := i.podmanVersion(); err != nil {
			return err
		}
	}
	i.c.EngineName = want
	i.c.EngineSocket = dockerSocket
	if want == "podman" {
		i.c.EngineSocket = "/run/user/0/podman/podman.sock" // corrected once the user exists
		if uid, _, err := userID(); err == nil {
			i.c.EngineSocket = podmanSocket(uid)
		}
	}
	return nil
}

func podmanSocket(uid int) string { return fmt.Sprintf("/run/user/%d/podman/podman.sock", uid) }

// podmanVersion refuses versions before 4, whose networks work differently.
func (i *installer) podmanVersion() error {
	v := ""
	if i.install {
		if i.release["ID"] == "ubuntu" && i.release["VERSION_ID"] == "22.04" {
			v = "3.4"
		}
	} else if out, err := i.sh("podman", "--version"); err != nil {
		return err
	} else {
		// Without --version, Podman would also open the storage of root.
		v = strings.TrimPrefix(strings.TrimSpace(out), "podman version ")
	}
	if n, err := strconv.Atoi(strings.SplitN(v, ".", 2)[0]); err == nil && n < 4 {
		return fmt.Errorf("Podman %s is too old, and the agent needs version 4 or newer. Use --engine docker on this host", v)
	}
	return nil
}

func (i *installer) rocky() bool { return i.release["ID"] == "rocky" }

func has(program string) bool {
	_, err := exec.LookPath(program)
	return err == nil
}

// hasDocker ignores the docker command that is only a name for Podman.
func hasDocker() bool {
	_, err := os.Stat("/usr/bin/dockerd")
	return err == nil || has("dockerd")
}

func hasServers() bool {
	l, _ := filepath.Glob(filepath.Join(stateDir, "ops", "instances", "*.json"))
	return len(l) > 0
}

func (i *installer) missingPackages() (out []string) {
	need := map[string]string{"nft": "nftables", "ip": "iproute2"}
	if i.rocky() {
		need["ip"] = "iproute"
	}
	if i.c.EngineName == "podman" {
		need["podman"] = "podman"
		need["newuidmap"] = "uidmap"
		need["slirp4netns"] = "slirp4netns"
		if i.rocky() {
			need["newuidmap"] = "shadow-utils"
			if selinux() {
				need["semanage"] = "policycoreutils-python-utils"
			}
		} else {
			need["dbus-daemon"] = "dbus-user-session"
			need["iptables"] = "iptables" // for the container networks of Podman 4
		}
	} else if i.install {
		need["dockerd"] = "docker.io"
	}
	for program, pkg := range need {
		if !has(program) {
			out = append(out, pkg)
		}
	}
	// Podman's name lookup between containers and the user's bus are separate
	// packages without a program in the search path.
	if i.c.EngineName == "podman" && !i.rocky() {
		for file, pkg := range map[string]string{"/usr/lib/podman/aardvark-dns": "aardvark-dns", "/usr/lib/podman/netavark": "netavark",
			"/usr/lib/systemd/user/dbus.socket": "dbus-user-session"} {
			if _, err := os.Stat(file); err != nil && !slices.Contains(out, pkg) {
				out = append(out, pkg)
			}
		}
	}
	slices.Sort(out)
	return out
}

func selinux() bool {
	_, err := os.Stat("/sys/fs/selinux/enforce")
	return err == nil
}

func (i *installer) packages() error {
	p := i.missingPackages()
	if len(p) == 0 {
		return nil
	}
	if i.rocky() {
		_, err := i.sh("dnf", append([]string{"install", "-y", "-q"}, p...)...)
		return err
	}
	// Another program, such as automatic updates, may hold the lock for a while.
	if _, err := i.sh("apt-get", "-q", "-o", "DPkg::Lock::Timeout=300", "update"); err != nil {
		return err
	}
	_, err := i.sh("apt-get", append([]string{"-q", "-y", "-o", "DPkg::Lock::Timeout=300", "install"}, p...)...)
	return err
}

func userID() (uid, gid int, err error) {
	u, err := user.Lookup(User)
	if err != nil {
		return 0, 0, err
	}
	uid, err1 := strconv.Atoi(u.Uid)
	gid, err2 := strconv.Atoi(u.Gid)
	return uid, gid, errors.Join(err1, err2)
}

func (i *installer) user() error {
	if _, _, err := userID(); err != nil {
		if _, err := i.sh("useradd", "--system", "--user-group", "--home-dir", home, "--shell", "/usr/sbin/nologin", "--comment", "CraftMatrix agent", User); err != nil {
			return err
		}
	}
	uid, gid, err := userID()
	if err != nil {
		return err
	}
	if uid == 0 {
		return fmt.Errorf("the user %s is root. Remove this entry first", User)
	}
	for _, d := range []string{home, stateDir, importDir} {
		if err := os.Mkdir(d, 0o750); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		if err := os.Lchown(d, uid, gid); err != nil {
			return err
		}
	}
	if i.c.EngineName != "podman" {
		return nil
	}
	for _, m := range []struct{ file, option string }{{"/etc/subuid", "--add-subuids"}, {"/etc/subgid", "--add-subgids"}} {
		b, err := os.ReadFile(m.file)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		first, need := freeRange(string(b), User, strconv.Itoa(uid))
		if !need {
			continue
		}
		if _, err := i.sh("usermod", m.option, fmt.Sprintf("%d-%d", first, first+65535), User); err != nil {
			return err
		}
	}
	return nil
}

// freeRange finds 65536 IDs that no other user has.
func freeRange(file string, names ...string) (first int, need bool) {
	first = 524288 // above the ranges that Linux gives to people
	for line := range strings.Lines(file) {
		f := strings.Split(strings.TrimSpace(line), ":")
		if len(f) != 3 {
			continue
		}
		start, _ := strconv.Atoi(f[1])
		count, _ := strconv.Atoi(f[2])
		if slices.Contains(names, f[0]) && count >= 65536 {
			return 0, false
		}
		first = max(first, start+count)
	}
	return first, true
}

func (i *installer) startEngine() error {
	if i.c.EngineName == "docker" {
		if _, err := i.sh("systemctl", "enable", "--now", "docker.service"); err != nil {
			return fmt.Errorf("%w\n%s", err, i.journal("docker.service"))
		}
		return i.waitSocket(dockerSocket)
	}
	uid, gid, err := userID()
	if err != nil {
		return err
	}
	i.c.EngineSocket = podmanSocket(uid)
	// Podman 4 hides the closest existing folder of this path while it sets up
	// networks. Without the folder that is /var/lib, and with it our own data.
	if err := os.MkdirAll("/var/lib/cni", 0o755); err != nil {
		return err
	}
	drop := fmt.Sprintf("/etc/systemd/system/user@%d.service.d", uid)
	if err := os.MkdirAll(drop, 0o755); err != nil {
		return err
	}
	if err := core.WriteFile(drop+"/craftmatrix.conf", []byte("# Lets rootless Podman enforce the limits of each server\n[Service]\nDelegate=cpu cpuset io memory pids\n"), 0o644); err != nil {
		return err
	}
	if selinux() {
		// The storage is outside /home, so SELinux does not know what it is.
		storage := home + "/.local/share/containers/storage"
		if out, _ := i.sh("semanage", "fcontext", "-l", "-C"); !strings.Contains(out, storage) {
			if _, err := i.sh("semanage", "fcontext", "-a", "-e", "/var/lib/containers/storage", storage); err != nil {
				return err
			}
		}
	}
	if _, err := i.sh("systemctl", "daemon-reload"); err != nil {
		return err
	}
	if _, err := i.sh("loginctl", "enable-linger", User); err != nil {
		return err
	}
	if _, err := i.sh("systemctl", "start", fmt.Sprintf("user@%d.service", uid)); err != nil {
		return err
	}
	as := []string{"-u", User, "--", "env", "HOME=" + home, fmt.Sprintf("XDG_RUNTIME_DIR=/run/user/%d", uid), "systemctl", "--user"}
	// By default, Podman keeps two processes for five minutes after each command
	// that the agent runs in a container, such as every status ping.
	conf := "# Written by the CraftMatrix installer\n[engine]\nexit_command_delay = 10\n"
	if _, err := i.shIn(conf, "runuser", "-u", User, "--", "sh", "-c", "mkdir -p "+home+"/.config/containers/containers.conf.d && cat > "+home+"/.config/containers/containers.conf.d/craftmatrix.conf"); err != nil {
		return err
	}
	if _, err := i.sh("runuser", append(as, "enable", "--now", "podman.socket")...); err != nil {
		return err
	}
	if selinux() {
		os.MkdirAll(home+"/.local", 0o700)
		os.Lchown(home+"/.local", uid, gid)
		i.sh("restorecon", "-R", home)
	}
	return i.waitSocket(i.c.EngineSocket)
}

// waitSocket makes sure that the engine takes connections.
func (i *installer) waitSocket(path string) error {
	var err error
	for range 30 {
		var c net.Conn
		if c, err = net.DialTimeout("unix", path, time.Second); err == nil {
			c.Close()
			return nil
		}
		select {
		case <-i.ctx.Done():
			return i.ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return fmt.Errorf("%s does not answer: %w", i.c.EngineName, err)
}

// firewallName returns the firewall program that is active, if any.
func (i *installer) firewallName() string {
	if has("ufw") {
		if out, err := i.sh("ufw", "status"); err == nil && strings.Contains(out, "Status: active") {
			return "ufw"
		}
	}
	if out, _ := i.sh("systemctl", "is-active", "firewalld.service"); strings.TrimSpace(out) == "active" {
		return "firewalld"
	}
	return ""
}

func (i *installer) wantedPorts() []string {
	_, port, _ := net.SplitHostPort(i.c.Listen)
	ports := []string{port + "/tcp", "7551/udp"} // the second is for games that look for Bedrock servers in their network
	if i.c.Network == core.NetworkWireGuard {
		ports = append(ports, strconv.Itoa(netd.ListenPort)+"/udp")
	}
	if i.c.EngineName == "podman" { // Docker opens the ports of its containers by itself
		ports = append(ports, "25565-25599/tcp", "19132-19199/tcp", "19132-19199/udp", fmt.Sprintf("%d-%d/tcp", i.c.BackendPortMin, i.c.BackendPortMax))
	}
	return ports
}

func (i *installer) openPorts() error {
	name := i.firewallName()
	var err error
	for _, p := range i.wantedPorts() {
		switch name {
		case "ufw":
			if !slices.Contains(i.record.UFW, p) {
				i.record.UFW = append(i.record.UFW, p)
			}
			_, err = i.sh("ufw", "allow", strings.Replace(p, "-", ":", 1), "comment", "CraftMatrix")
		case "firewalld":
			if !slices.Contains(i.record.Firewall, p) {
				i.record.Firewall = append(i.record.Firewall, p)
			}
			if _, err = i.sh("firewall-cmd", "--permanent", "--add-port="+p); err == nil {
				_, err = i.sh("firewall-cmd", "--add-port="+p)
			}
		}
		if err != nil {
			return err
		}
	}
	return core.WriteJSONFile(recordPath, i.record)
}
