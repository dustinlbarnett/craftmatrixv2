package ops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/ops/engine"
	"craftmatrix/internal/agent/ops/volume"
)

// Options are what the agent program passes in.
type Options struct {
	Engine   *engine.Engine
	StateDir string
	// Binary is the agent program itself, mounted into the volume tool.
	Binary string
	// PrivateAddress is where servers for proxies on other hosts listen.
	PrivateAddress func() (string, error)

	// Import reads uploads. Module M6 provides it. Without it, the agent
	// refuses `import`.
	Import Importer
	// BeforeRemove is called with a stopped container that is about to be
	// removed, so that module M10 can read its last output.
	BeforeRemove func(ctx context.Context, instanceID, container string)

	HealthTimeout time.Duration // default 15 minutes: a first start downloads and unpacks a lot
	Poll          time.Duration // default 1 second
}

// Importer turns an upload into the files of a new volume.
type Importer interface {
	// WriteTar writes a checked tar stream with paths relative to the volume.
	// With a folder, it writes only the world, to that place. An error can be a
	// *core.OpError, such as archive_invalid.
	WriteTar(ctx context.Context, uploadID string, world *string, s Spec, folder string, w io.Writer) error
	// LevelName returns the folder of the world that a server.properties names.
	LevelName(properties string) string
	// Delete is called once the files are in use.
	Delete(uploadID string) error
}

// Ops is the agent's side of every server operation.
type Ops struct {
	Options
	engine *engine.Engine
	files  *volume.Client
	store  *store
	seen   monitor
	// volumes guards against two operations on one volume, which the check for
	// busy instances does not cover.
	volumes sync.Map
	// receiving guards against two writers of one backup from another host.
	receiving sync.Map
	// recovering holds the instances that Recover has not looked at yet.
	recovering sync.Map
	// indexing is held while the list of what is in a backup is made.
	indexing sync.Mutex
	begin    time.Time
	lanOpen  atomic.Bool // ShowOnLAN has its port
	info     struct {
		sync.Mutex
		engine.Info
		at time.Time
	}
}

func New(o Options) (*Ops, error) {
	if o.HealthTimeout == 0 {
		o.HealthTimeout = 15 * time.Minute
	}
	if o.Poll == 0 {
		o.Poll = time.Second
	}
	s, err := openStore(filepath.Join(o.StateDir, "ops"))
	if err != nil {
		return nil, err
	}
	ops := &Ops{Options: o, engine: o.Engine, store: s, files: &volume.Client{Engine: o.Engine, Binary: o.Binary, Owner: o.StateDir}, begin: time.Now(),
		seen: monitor{live: map[string]live{}, outside: map[string][]core.OutsideServer{}, sizes: map[string]int64{}, busy: map[string]string{}, speeds: map[string]*speed{}}}
	if err := errors.Join(ops.openBackups(), ops.dropUploads()); err != nil {
		return nil, err
	}
	for _, r := range s.all() {
		ops.recovering.Store(r.ID, true)
	}
	return ops, nil
}

func (o *Ops) engineInfo(ctx context.Context) (engine.Info, error) {
	o.info.Lock()
	defer o.info.Unlock()
	if time.Since(o.info.at) < 5*time.Second {
		return o.info.Info, nil
	}
	i, err := o.engine.Info(ctx)
	if err == nil {
		o.info.Info, o.info.at = i, time.Now()
	}
	return i, err
}

func (o *Ops) Engine(ctx context.Context) (core.EngineInfo, error) {
	i, err := o.engineInfo(ctx)
	return core.EngineInfo{Name: i.Name, Version: i.Version, Rootless: i.Rootless, DataDir: i.DataDir, MemoryLimits: i.MemoryLimit}, err
}

// UsedPorts returns the host ports of all instances, also stopped ones.
func (o *Ops) UsedPorts() (out []int) {
	for _, r := range o.store.all() {
		for _, p := range r.Spec.ports() {
			out = append(out, p.Host)
		}
	}
	return out
}

// VolumeSizeMB is the size of an instance's volume when it was last measured,
// for other modules.
func (o *Ops) VolumeSizeMB(instanceID string) (int64, bool) {
	o.seen.mu.Lock()
	defer o.seen.mu.Unlock()
	size, ok := o.seen.sizes[instanceID]
	return size, ok
}

// Volume returns the data volume of an instance, for other modules.
func (o *Ops) Volume(instanceID string) (volume.Volume, bool) {
	r, ok := o.store.get(instanceID)
	return volume.Volume{Name: r.Spec.VolumeName, Image: r.Spec.Image}, ok
}

func (r Record) volume() volume.Volume {
	return volume.Volume{Name: r.Spec.VolumeName, Image: r.Spec.Image}
}

// request holds the fields of all OperationRequest variants.
type request struct {
	Action           string          `json:"action"`
	InstanceID       string          `json:"instance_id"`
	Spec             *Spec           `json:"spec"`
	Volume           *volumeSource   `json:"volume"`
	UploadID         string          `json:"upload_id"`
	World            *string         `json:"world"`
	Plugins          []PluginFile    `json:"plugins"`
	InitialWhitelist []string        `json:"initial_whitelist"`
	InitialOperators []string        `json:"initial_operators"`
	EULA             bool            `json:"eula_accepted"`
	PackFiles        string          `json:"pack_files"`
	OldPackFiles     string          `json:"old_pack_files"`
	Addons           []addonUpload   `json:"addons"`
	BetaAPIs         bool            `json:"beta_apis"`
	Warning          int             `json:"warning_seconds"`
	Message          *string         `json:"message"`
	Start            *bool           `json:"start"`
	Backup           *deployedBackup `json:"backup"`
	Restart          bool            `json:"restart"`
	Revision         int             `json:"revision"`
	VolumeName       string          `json:"volume_name"`
	Changes          []playerChange  `json:"changes"`
	BackupID         string          `json:"backup_id"`
	Download         *download       `json:"download"`
	Files            []volume.Take   `json:"files"`
	FilesBytes       int64           `json:"files_bytes"`
	Player           string          `json:"player"`
	PartBytes        int64           `json:"part_bytes"`
	URLs             []string        `json:"urls"`
	LimitMbit        *int            `json:"limit_mbit"`
	ProxyConfig
}

// starts is true unless the request says no.
func (r request) starts() bool { return r.Start == nil || *r.Start }

type volumeSource struct {
	Create bool `json:"create"`
}

// Plan checks a request that already matches the contract and decides its steps.
func (o *Ops) Plan(ctx context.Context, raw []byte) (*core.Plan, error) {
	in, err := decode[request](raw)
	if err != nil {
		return nil, err
	}
	in.ProxyConfig.Revision = in.Revision
	if in.Action == "delete_volume" {
		return o.planDeleteVolume(in)
	}
	if in.Action == "upload_backup" {
		return o.planUpload(in)
	}
	if !core.ValidID(in.InstanceID) {
		return nil, core.Refusef(400, "invalid_request", "instance_id must be a lower case UUID")
	}
	r, known := o.store.get(in.InstanceID)
	if in.Action == "deploy" || in.Action == "import" {
		if known {
			return nil, core.Refusef(409, "instance_busy", "The instance already exists on this host")
		}
		return o.planDeploy(in)
	}
	if !known {
		return nil, core.Refusef(404, "not_found", "This agent does not manage that instance")
	}
	if _, yes := o.recovering.Load(r.ID); yes {
		return nil, core.Refusef(409, "instance_busy", "The agent has just started and is still checking this instance. Try again in a moment")
	}
	c, err := o.engine.Inspect(ctx, containerName(r.ID))
	if err != nil && !engine.IsNotFound(err) {
		return nil, err
	}
	running := err == nil && (c.Up() || c.State.Status == "restarting")

	plan := &core.Plan{InstanceID: r.ID, Action: in.Action}
	work := func(f func(context.Context, *core.Progress) (map[string]any, error)) (*core.Plan, error) {
		plan.Run = func(ctx context.Context, p *core.Progress) (map[string]any, error) {
			defer o.seen.setBusy(r.ID, "")
			return f(ctx, p)
		}
		return plan, nil
	}
	if slices.Contains([]string{"backup", "restore_backup", "restore_files"}, in.Action) && !core.ValidID(in.BackupID) {
		return nil, core.Refusef(400, "invalid_request", "backup_id must be a lower case UUID")
	}
	switch in.Action {
	case "backup":
		plan.Steps = []string{"pause_saving", "copy_files", "resume_saving"}
		if r.Spec.proxy() || !running {
			plan.Skip = []string{"pause_saving", "resume_saving"}
		}
		return work(func(ctx context.Context, p *core.Progress) (map[string]any, error) {
			return o.backup(ctx, p, r, in.BackupID)
		})
	case "manage_players":
		if r.Spec.proxy() {
			return nil, core.Refusef(400, "invalid_request", "A proxy has no player lists")
		}
		for _, c := range in.Changes {
			if err := r.Spec.checkName(c.Name); err != nil {
				return nil, err
			}
		}
		plan.Steps = []string{"run_commands"}
		return work(func(ctx context.Context, p *core.Progress) (map[string]any, error) {
			return nil, o.managePlayers(ctx, p, r, in.Changes)
		})
	case "kill":
		plan.Steps = []string{"kill"}
		return work(func(ctx context.Context, p *core.Progress) (map[string]any, error) {
			return nil, p.Step("kill", func() (string, error) { return o.kill(ctx, r) })
		})
	case "stop", "remove":
		plan.Steps = []string{"warn_players", "save_world", "stop"}
		plan.Skip = skipStop(r.Spec, running)
		if in.Action == "remove" {
			plan.Steps = append(plan.Steps, "remove_container")
		}
		return work(func(ctx context.Context, p *core.Progress) (map[string]any, error) {
			r.Desired = "stopped" // also if the server needs longer than the timeout
			if err := o.store.put(r); err != nil {
				return nil, err
			}
			if err := o.stopSteps(ctx, p, r, in, "Server is shutting down"); err != nil || in.Action == "stop" {
				return nil, err
			}
			return nil, p.Step("remove_container", func() (string, error) { return "", o.remove(ctx, r) })
		})
	}

	// Everything else can end with a start, and can be undone.
	c2 := change{in: in}
	end := []string{"start", "health_check"}
	stopSteps := []string{"warn_players", "save_world", "stop"}
	goal := running
	switch in.Action {
	case "start":
		plan.Steps, goal = end, true
	case "restart":
		plan.Steps, goal = append(stopSteps, end...), true
	case "configure_instance":
		if err := in.Spec.validate(); err != nil {
			return nil, err
		}
		if err := in.Spec.validateChange(r.Spec); err != nil {
			return nil, err
		}
		c2.spec = in.Spec
		plan.Steps = slices.Concat(stopSteps, []string{"write_config", "create_container"}, end)
		if in.PackFiles != "" {
			if r.Spec.proxy() || r.Spec.bedrock() {
				return nil, core.Refusef(400, "invalid_request", "Only a server with mods has a modpack")
			}
			plan.Steps = slices.Insert(plan.Steps, len(stopSteps), "update_files")
		}
		goal = running || in.starts()
	case "configure_proxy":
		if !r.Spec.proxy() {
			return nil, core.Refusef(400, "invalid_request", "This instance is not a proxy")
		}
		if err := checkProxyConfig(in.ProxyConfig); err != nil {
			return nil, core.Refusef(400, "invalid_request", "%v", err)
		}
		c2.proxy = &in.ProxyConfig
		plan.Steps = append([]string{"write_config", "stop"}, end...)
	case "sync_plugins":
		if r.Spec.bedrock() {
			return nil, errNoPlugins
		}
		if err := checkPluginList(r.Spec, in.Plugins); err != nil {
			return nil, err
		}
		plan.Steps = []string{"check_files"}
		switch {
		case !running:
			plan.Steps, goal = append(plan.Steps, "write_plugins"), false
		case in.Restart:
			plan.Steps = slices.Concat(plan.Steps, stopSteps, []string{"write_plugins"}, end)
		}
	case "restore_backup":
		plan.Steps = slices.Concat([]string{"unpack_backup"}, stopSteps, []string{"restore_files", "write_config"}, end)
		if in.Download != nil {
			plan.Steps = append([]string{"fetch_backup"}, plan.Steps...)
		}
		// A server that crashed should run, so it gets another try.
		goal = running || r.Desired == "running"
	case "restore_files":
		if err := o.planParts(r, in); err != nil {
			return nil, err
		}
		plan.Steps, goal = []string{"unpack_backup", "restore_files"}, false
		if in.Restart {
			plan.Steps = slices.Concat([]string{"unpack_backup"}, stopSteps, []string{"restore_files"}, end)
			goal = running || r.Desired == "running"
		}
		if in.Download != nil {
			plan.Steps = append([]string{"fetch_backup"}, plan.Steps...)
		}
	case "replace_world":
		if r.Spec.proxy() {
			return nil, core.Refusef(400, "invalid_request", "A proxy has no world")
		}
		if o.Import == nil || !core.ValidID(in.UploadID) {
			return nil, core.Refusef(400, "invalid_request", "upload_id must be a lower case UUID")
		}
		plan.Steps = slices.Concat([]string{"unpack"}, stopSteps, []string{"replace_world"}, end)
		goal = running || r.Desired == "running"
	default:
		return nil, core.Refusef(400, "invalid_request", "Unknown action %q", in.Action)
	}
	c2.goal = goal
	if at := slices.Index(plan.Steps, "start"); at >= 0 && goal && in.Action != "restore_backup" {
		if r.Staged != nil && !slices.Contains(plan.Steps, "write_plugins") {
			plan.Steps = slices.Insert(plan.Steps, at, "write_plugins")
			at++
		}
		kept, err := o.store.texts(r.ID)
		if err != nil {
			return nil, err
		}
		for _, t := range kept {
			if t.Waiting != nil {
				plan.Steps = slices.Insert(plan.Steps, at, "write_files")
				break
			}
		}
	}
	plan.Skip = skipStop(r.Spec, running)
	if !goal {
		plan.Skip = append(plan.Skip, end...)
	}
	return work(func(ctx context.Context, p *core.Progress) (map[string]any, error) {
		return o.change(ctx, p, r, plan.Steps, c2)
	})
}

func skipStop(s Spec, running bool) (out []string) {
	if s.proxy() || !running {
		out = append(out, "warn_players", "save_world")
	} else if s.bedrock() {
		out = append(out, "save_world") // it has no command for that, and saves when it stops
	}
	if !running {
		out = append(out, "stop")
	}
	return out
}

// stopSteps runs the steps before a server ends. message is the default warning.
func (o *Ops) stopSteps(ctx context.Context, p *core.Progress, r Record, in request, message string) error {
	for _, s := range []string{"warn_players", "save_world", "stop"} {
		if err := p.Step(s, o.stopStep(ctx, s, r, in, message)); err != nil {
			return err
		}
	}
	return nil
}

func (o *Ops) stopStep(ctx context.Context, step string, r Record, in request, message string) func() (string, error) {
	name := containerName(r.ID)
	if in.Message != nil && plain(*in.Message) != "" {
		message = plain(*in.Message)
	}
	return func() (string, error) {
		switch step {
		case "warn_players":
			return o.warn(ctx, r, in.Warning, message)
		case "save_world":
			if _, err := o.rcon(ctx, name, "save-all flush"); err != nil {
				// The server saves again when it stops, so this is not fatal.
				return "The server takes no commands now. It saves when it stops", ctx.Err()
			}
			return "", nil
		default:
			o.seen.setBusy(r.ID, "stopping")
			defer o.seen.setBusy(r.ID, "")
			return o.stop(ctx, r, time.Duration(r.Spec.StopTimeout)*time.Second)
		}
	}
}

func (o *Ops) managePlayers(ctx context.Context, p *core.Progress, r Record, changes []playerChange) error {
	return p.Step("run_commands", func() (string, error) {
		name := containerName(r.ID)
		if c, err := o.engine.Inspect(ctx, name); err != nil {
			return "", engineError(err)
		} else if !c.State.Running {
			return "", core.Failf("not_running", "The server is not running. Start it to change its players")
		}
		if err := o.changePlayers(ctx, r, changes); err != nil {
			return "", core.Failf("command_failed", "%v", err)
		}
		return "", nil
	})
}

// changePlayers applies every change and reports all that failed.
func (o *Ops) changePlayers(ctx context.Context, r Record, changes []playerChange) error {
	if r.Spec.bedrock() {
		return o.changeBedrockPlayers(ctx, r, changes)
	}
	var errs []error
	for _, c := range changes {
		if err := o.changePlayer(ctx, containerName(r.ID), c); err != nil {
			errs = append(errs, errors.New(c.Name+": "+err.Error()))
		}
	}
	return errors.Join(errs...)
}

func (o *Ops) kill(ctx context.Context, r Record) (string, error) {
	r.Desired = "stopped"
	if err := o.store.put(r); err != nil {
		return "", err
	}
	name := containerName(r.ID)
	c, err := o.engine.Inspect(ctx, name)
	if err != nil {
		return "", engineError(err)
	}
	if !c.Up() && c.State.Status != "restarting" {
		return "The server was not running", nil
	}
	return "", o.killAndWait(ctx, name)
}

func (o *Ops) killAndWait(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for {
		sigErr := o.engine.Signal(ctx, name, "SIGKILL")
		time.Sleep(o.Poll / 2)
		// Look twice, because the restart policy could bring it back.
		c, err := o.engine.Inspect(ctx, name)
		if err == nil && !c.Up() && c.State.Status != "restarting" {
			return nil
		}
		if err != nil {
			return engineError(errors.Join(err, sigErr))
		}
		if ctx.Err() != nil {
			return engineError(errors.Join(errors.New("the server could not be killed"), sigErr))
		}
	}
}

func (o *Ops) remove(ctx context.Context, r Record) error {
	if err := errors.Join(o.discard(ctx, r.ID, containerName(r.ID)), o.discard(ctx, r.ID, oldName(r.ID))); err != nil {
		return engineError(err)
	}
	if err := o.store.remove(r.ID); err != nil {
		return err
	}
	o.dropNetwork(ctx, r.Spec)
	o.seen.forget(r.ID)
	return nil
}

// discard removes a stopped container, after its last output was read.
func (o *Ops) discard(ctx context.Context, id, name string) error {
	if o.BeforeRemove != nil {
		if _, err := o.engine.Inspect(ctx, name); engine.IsNotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		o.BeforeRemove(ctx, id, name)
	}
	return o.engine.Remove(ctx, name)
}

// dropNetwork removes a proxy network once nothing uses it. The engine
// refuses while something does.
func (o *Ops) dropNetwork(ctx context.Context, s Spec) {
	if s.Network.ProxyNetwork == nil {
		return
	}
	if l, err := o.engine.NetworkLabels(ctx, *s.Network.ProxyNetwork); err == nil && l[ownedLabel] != "" {
		_ = o.engine.RemoveNetwork(ctx, *s.Network.ProxyNetwork)
	}
}

func (o *Ops) planDeleteVolume(in request) (*core.Plan, error) {
	if !volumeRE.MatchString(in.VolumeName) {
		return nil, core.Refusef(400, "invalid_request", "volume_name is not a volume name")
	}
	return &core.Plan{Action: "delete_volume", Steps: []string{"delete_volume"}, Run: func(ctx context.Context, p *core.Progress) (map[string]any, error) {
		return nil, p.Step("delete_volume", func() (string, error) {
			if _, taken := o.volumes.LoadOrStore(in.VolumeName, true); taken {
				return "", core.Failf("volume_in_use", "Another operation uses this volume")
			}
			defer o.volumes.Delete(in.VolumeName)
			ok, err := o.engine.VolumeExists(ctx, in.VolumeName)
			if err != nil {
				return "", engineError(err)
			}
			if !ok {
				o.store.forgetVolume(in.VolumeName)
				return "", core.Failf("volume_missing", "There is no volume named %s on this host", in.VolumeName)
			}
			if err := o.unused(ctx, in.VolumeName); err != nil {
				return "", err
			}
			if err := o.engine.RemoveVolume(ctx, in.VolumeName); err != nil {
				return "", engineError(err)
			}
			o.store.forgetVolume(in.VolumeName)
			return "", nil
		})
	}}, nil
}

// unused fails if an instance or any other container has the volume.
func (o *Ops) unused(ctx context.Context, name string) error {
	for _, r := range o.store.all() {
		if r.Spec.VolumeName == name {
			return core.Failf("volume_in_use", "The volume %s belongs to the instance %s", name, r.Spec.Name)
		}
	}
	list, err := o.engine.List(ctx, nil)
	if err != nil {
		return engineError(err)
	}
	for _, c := range list {
		for _, m := range c.Mounts {
			if m.Name == name && c.Labels[volume.ToolLabel] == "" {
				return core.Failf("volume_in_use", "The container %s uses the volume %s", c.Names, name)
			}
		}
	}
	return nil
}

// portFree tries to listen on the ports, as the container is about to do.
func (o *Ops) portFree(s Spec, own *Spec, address string) error {
	if s.Network.Bind == "public" {
		address = ""
	}
	for _, p := range s.ports() {
		for _, r := range o.store.all() {
			if (own == nil || r.Spec.VolumeName != own.VolumeName) && slices.ContainsFunc(r.Spec.ports(), func(x port) bool { return x.Host == p.Host }) {
				return core.Failf("port_unavailable", "Port %d belongs to %s on this host", p.Host, r.Spec.Name)
			}
		}
		if own != nil && slices.ContainsFunc(own.ports(), func(x port) bool { return x.Host == p.Host }) {
			continue // the old container, which is stopped, had it
		}
		for _, protocol := range p.protocols() {
			if err := listen(protocol, net.JoinHostPort(address, strconv.Itoa(p.Host))); errors.Is(err, os.ErrPermission) {
				return core.Failf("port_unavailable", "This host does not let the agent use port %d. Choose a port above 1023", p.Host)
			} else if err != nil {
				return core.Failf("port_unavailable", "Port %d cannot be used on this host: %v", p.Host, err)
			}
		}
	}
	if s.lan() && !o.lanOpen.Load() {
		if err := listen("udp", net.JoinHostPort("", strconv.Itoa(lanPort))); err != nil && !o.lanOpen.Load() {
			return core.Failf("port_unavailable", "Showing the server in the local network needs UDP port %d, which cannot be used on this host: %v", lanPort, err)
		}
	}
	return nil
}

func listen(protocol, address string) error {
	if protocol == "udp" {
		c, err := net.ListenPacket("udp", address)
		if err != nil {
			return err
		}
		return c.Close()
	}
	l, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	return l.Close()
}

// createContainer pulls the image if needed and creates the container.
func (o *Ops) createContainer(ctx context.Context, id string, s Spec, own *Spec) (string, error) {
	e, err := o.engineInfo(ctx)
	if err != nil {
		return "", engineError(err)
	}
	address := ""
	if s.Network.Bind == "private" {
		if address, err = o.PrivateAddress(); err != nil {
			return "", core.Failf("engine_error", "%v", err)
		}
	}
	if err := o.portFree(s, own, address); err != nil {
		return "", err
	}
	if err := o.pull(ctx, s.Image, func(string) {}); err != nil {
		return "", err
	}
	network, options := plainNetwork, map[string]string{}
	if s.Network.ProxyNetwork != nil {
		network = *s.Network.ProxyNetwork
	} else if e.Name == "docker" {
		// Servers without a proxy have no reason to reach each other.
		options["com.docker.network.bridge.enable_icc"] = "false"
	}
	if err := o.engine.EnsureNetwork(ctx, network, map[string]string{ownedLabel: "1"}, options); err != nil {
		return "", engineError(err)
	}
	if err := o.engine.Create(ctx, containerName(id), s.container(id, address, e)); err != nil {
		return "", engineError(err)
	}
	if !e.MemoryLimit && s.bedrock() {
		return "The engine cannot limit memory on this host", nil
	}
	if !e.MemoryLimit {
		return "The engine cannot limit memory on this host. Only the Java heap is limited", nil
	}
	if s.CPULimit != nil && !e.CPULimit {
		return "The engine cannot limit the CPU on this host", nil
	}
	return "", nil
}

func (o *Ops) pull(ctx context.Context, image string, progress func(string)) error {
	_, err := o.engine.ImageDigest(ctx, image)
	if err == nil {
		return nil
	}
	if !engine.IsNotFound(err) {
		return engineError(err)
	}
	if err := o.engine.Pull(ctx, image, progress); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return core.Failf("image_pull_failed", "The image %s could not be downloaded: %v", image, err)
	}
	return nil
}

// startContainer turns the engine's port errors into their own code.
func (o *Ops) startContainer(ctx context.Context, id string) error {
	err := o.engine.Start(ctx, containerName(id))
	if err == nil {
		return nil
	}
	if engine.IsNotFound(err) {
		return engineError(err)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if portError.MatchString(err.Error()) {
		return core.Failf("port_unavailable", "%v", err)
	}
	return core.Failf("start_failed", "%v", err)
}

// Recover brings every instance into a known state after the agent was
// stopped, and starts servers after a reboot.
func (o *Ops) Recover(ctx context.Context) {
	if err := o.files.RemoveLeftovers(ctx, o.begin); err != nil {
		slog.Warn("old tool containers could not be removed", "error", err)
	}
	boot := bootID()
	path := filepath.Join(o.store.dir, "boot-id")
	last, _ := os.ReadFile(path)
	rebooted := string(last) != boot
	o.reconcile(ctx, rebooted)
	if err := core.WriteFile(path, []byte(boot), 0o600); err != nil {
		slog.Error("the boot id could not be saved", "error", err)
	}
}

func bootID() string {
	b, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return string(b)
}

// reconcile undoes interrupted changes. With startAll, it also starts every
// instance that should run. Without it, an instance that is down stays down,
// because someone may have typed `stop` in the game.
func (o *Ops) reconcile(ctx context.Context, startAll bool) {
	var wg sync.WaitGroup
	for _, r := range o.store.all() {
		if _, old := o.recovering.Load(r.ID); !old {
			continue // deployed since the agent started, so an operation takes care of it
		}
		wg.Go(func() {
			defer o.recovering.Delete(r.ID)
			log := slog.With("instance", r.ID, "name", r.Spec.Name)
			if r.Deploying {
				log.Warn("removing a deployment that was interrupted")
				if err := o.undoDeploy(ctx, r); err != nil {
					log.Error("the interrupted deployment could not be removed", "error", err)
				}
				return
			}
			if r.Replaced && r.Trial == nil {
				var err error
				if r, err = o.dropReplaced(ctx, r); err != nil {
					log.Error("the record could not be saved", "error", err)
				}
			}
			start := startAll
			if t := r.Trial; t != nil {
				log.Warn("undoing a change that was interrupted")
				start = start || t.Start
				if t.Start && t.Stopping && !t.Stopped {
					// It was asked to stop and may still be saving. Starting it
					// is only possible after that.
					o.waitDown(ctx, r)
				}
				var err error
				if r, err = o.undo(ctx, r); err != nil {
					log.Error("the change could not be undone. The next start tries again", "error", err)
					return
				}
			}
			if !start || r.Desired != "running" {
				return
			}
			c, err := o.engine.Inspect(ctx, containerName(r.ID))
			if err == nil && !c.Up() {
				log.Info("starting a server that should run")
				err = o.startWithRetry(ctx, r.ID)
			}
			if err != nil {
				log.Error("the server could not be started", "error", err)
			}
		})
	}
	wg.Wait()
}

// waitDown gives a server that was asked to stop the time to do so.
func (o *Ops) waitDown(ctx context.Context, r Record) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(r.Spec.StopTimeout)*time.Second)
	defer cancel()
	for {
		c, err := o.engine.Inspect(ctx, containerName(r.ID))
		if err != nil || !c.Up() {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(o.Poll):
		}
	}
}

// startWithRetry waits for what can be late at boot, such as the private address.
func (o *Ops) startWithRetry(ctx context.Context, id string) (err error) {
	for try := range 10 {
		if err = o.startContainer(ctx, id); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(try+1) * 3 * time.Second):
		}
	}
	return err
}

// StopAll stops every server cleanly when the host shuts down, without
// changing which ones should run.
func (o *Ops) StopAll(ctx context.Context) {
	var wg sync.WaitGroup
	for _, r := range o.store.all() {
		wg.Go(func() {
			msg, err := o.stop(ctx, r, time.Duration(r.Spec.StopTimeout)*time.Second)
			slog.Info("stopped for the shutdown of the host", "name", r.Spec.Name, "result", msg, "error", err)
		})
	}
	wg.Wait()
}

// RemoveAll stops every instance cleanly and removes its container, for the
// uninstaller. It removes nothing unless all have stopped. The volumes stay
// unless deleteData is set. It returns the volumes that are left.
func (o *Ops) RemoveAll(ctx context.Context, deleteData bool) ([]string, error) {
	records := o.store.all()
	errs := make([]error, len(records))
	var wg sync.WaitGroup
	for i, r := range records {
		wg.Go(func() {
			_, err := o.stop(ctx, r, time.Duration(r.Spec.StopTimeout)*time.Second)
			if e := (*core.OpError)(nil); errors.As(err, &e) && e.Code == "container_missing" {
				err = nil
			}
			if err != nil {
				errs[i] = fmt.Errorf("%s: %w", r.Spec.Name, err)
			}
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	for _, r := range records {
		if err := o.remove(ctx, r); err != nil {
			return nil, fmt.Errorf("%s: %w", r.Spec.Name, err)
		}
	}
	names, err := o.engine.Volumes(ctx, ownedLabel)
	if err != nil || !deleteData {
		return names, err
	}
	for _, n := range names {
		errs = append(errs, o.engine.RemoveVolume(ctx, n))
	}
	return nil, errors.Join(errs...)
}
