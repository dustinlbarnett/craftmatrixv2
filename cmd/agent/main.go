// Command agent is the CraftMatrix host agent. One program holds the agent,
// its root helper, its installer and the tool that it runs inside volumes.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"craftmatrix"
	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/core/install"
	"craftmatrix/internal/agent/core/netd"
	"craftmatrix/internal/agent/observe"
	"craftmatrix/internal/agent/ops"
	"craftmatrix/internal/agent/ops/engine"
	"craftmatrix/internal/agent/ops/volume"
	"craftmatrix/internal/agent/unpack"
	"craftmatrix/internal/observe/logstore"
	"craftmatrix/licenses"
)

const usage = `Usage: craftmatrix-agent <command>

  install     Install, update or repair the agent on this host
  uninstall   Remove the agent. Servers and worlds stay unless asked otherwise
  run         Run the agent. The service craftmatrix-agent does this
  net-helper  Run the root helper. The service craftmatrix-net does this
  enroll      Read an enrollment token from standard input
  version     Show the version
  licenses    Show the license of CraftMatrix and of the software inside it
`

func main() {
	command := ""
	if len(os.Args) > 1 {
		command = os.Args[1]
	}
	var err error
	switch command {
	case volume.ToolCommand:
		err = volume.Tool()
	case "run":
		err = run(configPath())
	case "net-helper":
		err = helper(configPath())
	case "enroll":
		err = giveToken(configPath())
	case "install":
		err = install.Install(os.Args[2:])
	case "uninstall":
		err = install.Uninstall(os.Args[2:])
	case netd.UpdateCommand:
		err = install.Update()
	case install.RemoveCommand:
		err = removeServers(slices.Contains(os.Args[2:], "--delete-data"))
	case "version":
		fmt.Println(core.Version)
	case "licenses":
		fmt.Printf("CraftMatrix, https://github.com/dustinlbarnett/craftmatrixv2\n\n%s\n\nIt contains the software below.\n\n%s", craftmatrix.License, licenses.Go)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func configPath() string {
	if len(os.Args) > 2 {
		return os.Args[2]
	}
	return core.ConfigPath
}

func giveToken(config string) error {
	c, err := core.LoadConfig(config)
	if err != nil {
		return err
	}
	b, err := io.ReadAll(io.LimitReader(os.Stdin, 4096))
	if err != nil {
		return err
	}
	return core.SaveToken(c.StateDir, strings.TrimSpace(string(b)))
}

// removeServers is the uninstaller's part that needs the agent's user.
func removeServers(deleteData bool) error {
	c, err := core.LoadConfig(core.ConfigPath)
	if err != nil {
		return err
	}
	backend, err := ops.New(ops.Options{Engine: engine.New(c.EngineSocket), StateDir: c.StateDir})
	if err != nil {
		return err
	}
	left, err := backend.RemoveAll(context.Background(), deleteData)
	if len(left) > 0 {
		fmt.Printf("These volumes stay in %s: %s\n", c.EngineName, strings.Join(left, ", "))
	}
	return err
}

func run(config string) error {
	c, err := core.LoadConfig(config)
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ownLog := logstore.NewTee(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(slog.New(ownLog))

	opsDir, err := c.StatePath("operations")
	if err != nil {
		return err
	}
	// First of all, so that a restart during an operation is reported even if
	// the engine is down.
	operations, err := core.OpenOperations(opsDir)
	if err != nil {
		return err
	}
	network, err := core.OpenNetwork(c)
	if err != nil {
		return err
	}
	eng := engine.New(c.EngineSocket)
	// Podman does not answer this while it takes in files, so ask only once.
	var dataDir atomic.Value
	uploads, err := unpack.Open(unpack.Config{StateDir: c.StateDir, ImportDir: c.ImportDir, VolumeFree: func() (int64, error) {
		if dataDir.Load() == nil {
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			i, err := eng.Info(ctx)
			if err != nil {
				return 0, err
			}
			dataDir.Store(i.DataDir)
		}
		// Docker's own folder is closed to the agent, but it can still be measured
		// unless a folder above it is closed, too.
		_, free, err := core.DiskSpace(dataDir.Load().(string), c.StateDir)
		return free << 20, err
	}})
	if err != nil {
		return err
	}
	defer uploads.Close()
	var backend *ops.Ops
	monitoring, err := observe.New(observe.Options{Socket: c.EngineSocket, StateDir: c.StateDir,
		VolumeSizeMB: func(id string) (int64, bool) { return backend.VolumeSizeMB(id) },
		TPS:          func(id string) (float64, bool) { return backend.TPS(id) },
		EngineDir:    func(ctx context.Context) string { i, _ := backend.Engine(ctx); return i.DataDir }})
	if err != nil {
		return err
	}
	backend, err = ops.New(ops.Options{Engine: eng, StateDir: c.StateDir, Binary: self, PrivateAddress: network.PrivateAddress,
		Import: importer{uploads}, BeforeRemove: monitoring.BeforeRemove})
	if err != nil {
		return err
	}
	server, err := core.NewServer(ctx, core.Options{Config: c, Backend: backend, Operations: operations, Network: network,
		Routes: []func(*http.ServeMux){uploads.Register, monitoring.Routes}})
	if errors.Is(err, core.ErrNoIdentity) {
		slog.Info(err.Error())
		<-ctx.Done()
		return nil
	} else if err != nil {
		return err
	}
	l, err := net.Listen("tcp", c.Listen)
	if err != nil {
		return err
	}
	recorded := make(chan struct{})
	go func() {
		defer close(recorded)
		monitoring.Run(ctx, server.HostID(), ownLog)
	}()
	go func() {
		for ctx.Err() == nil {
			if i, err := backend.Engine(ctx); err == nil {
				dataDir.Store(i.DataDir)
				break
			} else {
				slog.Warn("waiting for the container engine", "error", err)
			}
			time.Sleep(3 * time.Second)
		}
		go backend.ShowOnLAN(ctx)
		go backend.AnnounceOnLAN(ctx)
		backend.Recover(ctx)
		backend.Watch(ctx)
	}()
	err = server.Serve(ctx, l)
	operations.Wait()
	asked := ctx.Err() != nil // before stop, which ends ctx in any case
	stop()
	<-recorded
	if asked && hostStops() {
		slog.Info("the host shuts down, so all servers are stopped cleanly")
		c, cancel := context.WithTimeout(context.Background(), install.ShutdownTime)
		defer cancel()
		backend.StopAll(c)
	}
	return err
}

// importer connects the uploads of module M6 to the import operation.
type importer struct{ *unpack.Store }

func (i importer) LevelName(properties string) string { return unpack.LevelName(properties) }

func (i importer) WriteTar(ctx context.Context, id string, world *string, s ops.Spec, folder string, w io.Writer) error {
	err := i.Store.WriteTar(ctx, unpack.Request{UploadID: id, World: world, Software: s.Software, Folder: folder}, w)
	if e := (*unpack.Error)(nil); errors.As(err, &e) {
		code := "archive_invalid" // the contract has no finer code for an operation
		if e.Code == "not_enough_disk" {
			code = e.Code
		}
		return core.Failf(code, "%s", e.Message)
	}
	return err
}

// hostStops reports whether systemd is shutting the host down, as opposed to
// restarting only the agent.
func hostStops() bool {
	b, _ := exec.Command("systemctl", "is-system-running").Output()
	return strings.TrimSpace(string(b)) == "stopping"
}

func helper(config string) error {
	c, err := core.LoadConfig(config)
	if err != nil {
		return err
	}
	u, err := user.Lookup(install.User)
	if err != nil {
		return err
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return err
	}
	gid, err := strconv.Atoi(u.Gid)
	if err != nil {
		return err
	}
	socket := c.HelperSocket
	if socket == "" {
		socket = core.HelperSocket
	}
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	if err := errors.Join(os.Chown(socket, 0, gid), os.Chmod(socket, 0o660)); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	h := &netd.Helper{Config: c, StateDir: netd.StateDir, AgentUID: uint32(uid)}
	return h.Run(ctx, l, notifyReady)
}

// notifyReady tells systemd that services which wait for this one can start.
func notifyReady() {
	addr := os.Getenv("NOTIFY_SOCKET")
	if addr == "" {
		return
	}
	if addr[0] == '@' {
		addr = "\x00" + addr[1:]
	}
	if c, err := net.Dial("unixgram", addr); err == nil {
		c.Write([]byte("READY=1"))
		c.Close()
	}
}
