package ops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"time"

	"craftmatrix/internal/agent/core"
)

func (o *Ops) planDeploy(in request) (*core.Plan, error) {
	s := *in.Spec
	if err := s.validate(); err != nil {
		return nil, err
	}
	if err := checkPluginList(s, in.Plugins); err != nil {
		return nil, err
	}
	for _, name := range slices.Concat(in.InitialWhitelist, in.InitialOperators) {
		if err := s.checkName(name); err != nil {
			return nil, err
		}
	}
	if s.bedrock() && in.PackFiles != "" {
		return nil, core.Refusef(400, "invalid_request", "A Bedrock server cannot have a modpack")
	}
	if s.bedrock() && len(in.Plugins) > 0 {
		return nil, errNoPlugins
	}
	if !s.proxy() && !in.EULA {
		return nil, core.Refusef(400, "invalid_request", "The Minecraft EULA must be accepted")
	}
	plan := &core.Plan{InstanceID: in.InstanceID, Action: in.Action,
		Steps: []string{"pull_image", "create_volume", "write_config", "create_container", "start", "health_check"}}
	if in.Action == "import" {
		if o.Import == nil {
			return nil, core.Refusef(501, "internal", "This agent version cannot import yet")
		}
		plan.Steps = []string{"pull_image", "create_volume", "unpack", "write_config", "create_container", "start", "health_check"}
		in.Volume = &volumeSource{Create: true}
	} else if in.PackFiles != "" {
		if !in.Volume.Create {
			return nil, core.Refusef(400, "invalid_request", "A modpack needs a new volume")
		}
		plan.Steps = slices.Insert(plan.Steps, 2, "unpack")
	} else if in.Backup != nil {
		if !in.Volume.Create || s.proxy() || len(in.Plugins) > 0 || len(in.Addons) > 0 {
			return nil, core.Refusef(400, "invalid_request", "A backup needs a new server without other files")
		}
		if !core.ValidID(in.Backup.ID) {
			return nil, core.Refusef(400, "invalid_request", "The id of the backup must be a lower case UUID")
		}
		plan.Steps = slices.Insert(plan.Steps, 2, "unpack")
	} else if len(in.Addons) > 0 {
		if !s.bedrock() || !in.Volume.Create {
			return nil, core.Refusef(400, "invalid_request", "Add-ons need a new Bedrock server")
		}
		plan.Steps = slices.Insert(plan.Steps, 2, "unpack")
		if in.BetaAPIs {
			plan.Steps = append(plan.Steps, "turn_on_beta_apis")
		}
	}
	if !in.starts() {
		if in.Backup == nil {
			return nil, core.Refusef(400, "invalid_request", "Only a server from a backup can stay stopped")
		}
		plan.Skip = []string{"start", "health_check"}
	}
	plan.Run = func(ctx context.Context, p *core.Progress) (map[string]any, error) {
		return o.deploy(ctx, p, in, plan.Steps)
	}
	return plan, nil
}

var errStopped = errors.New("the engine stopped reading")

func (o *Ops) deploy(ctx context.Context, p *core.Progress, in request, steps []string) (map[string]any, error) {
	r := Record{ID: in.InstanceID, Spec: *in.Spec, Desired: "running", Deploying: true}
	if !in.starts() {
		r.Desired = "stopped"
	}
	if in.Backup != nil {
		defer o.dropReceived(ctx, in.Backup.ID)
	}
	name := r.Spec.VolumeName
	if _, taken := o.volumes.LoadOrStore(name, true); taken {
		return nil, core.Failf("volume_in_use", "Another operation uses the volume %s", name)
	}
	defer o.volumes.Delete(name)
	o.seen.setBusy(r.ID, "creating")
	defer o.seen.setBusy(r.ID, "")

	digest, recorded := "", false
	run := map[string]func() (string, error){
		"pull_image": func() (string, error) {
			if err := o.havePlugins(in.Plugins); err != nil {
				return "", err
			}
			if in.PackFiles != "" {
				if _, err := os.Stat(o.pluginPath(in.PackFiles)); err != nil {
					return "", core.Failf("plugin_file_missing", "The agent does not have the files of the modpack. Send them first")
				}
			}
			if in.Backup != nil { // before a download that can take long
				if _, err := o.wholeBackup(in.Backup.ID); err != nil {
					return "", err
				}
			}
			for _, a := range in.Addons {
				if _, err := os.Stat(o.pluginPath(a.SHA256)); err != nil {
					return "", core.Failf("plugin_file_missing", "The agent does not have the add-on %s. Send it first", a.FileName)
				}
			}
			if err := o.pull(ctx, r.Spec.Image, func(s string) { p.Note("pull_image", s) }); err != nil {
				return "", err
			}
			var err error
			digest, err = o.engine.ImageDigest(ctx, r.Spec.Image)
			return "", engineError(err)
		},
		"create_volume": func() (string, error) {
			// Fail on a taken port now, not after a world was unpacked.
			address := ""
			if r.Spec.Network.Bind == "private" {
				var err error
				if address, err = o.PrivateAddress(); err != nil {
					return "", core.Failf("engine_error", "%v", err)
				}
			}
			if err := o.portFree(r.Spec, nil, address); err != nil {
				return "", err
			}
			ok, err := o.engine.VolumeExists(ctx, name)
			if err != nil {
				return "", engineError(err)
			}
			if err := o.unused(ctx, name); err != nil {
				return "", err
			}
			switch {
			case in.Volume.Create && ok:
				return "", core.Failf("volume_in_use", "A volume named %s already exists on this host, so it is not overwritten", name)
			case !in.Volume.Create && !ok:
				return "", core.Failf("volume_missing", "There is no volume named %s on this host", name)
			}
			if e, err := o.engineInfo(ctx); err == nil {
				if _, free, err := core.DiskSpace(e.DataDir, o.StateDir); err == nil && free < 2<<10 {
					return "", core.Failf("not_enough_disk", "Only %d MB of disk space is free on this host. At least 2 GB is needed", free)
				}
			}
			r.VolumeCreated = in.Volume.Create
			if err := o.store.put(r); err != nil {
				return "", err
			}
			recorded = true
			if in.Volume.Create {
				o.store.forgetVolume(name) // left from an old volume of that name
				return "", engineError(o.engine.CreateVolume(ctx, name, map[string]string{ownedLabel: "1"}))
			}
			return "Using the existing volume", nil
		},
		"unpack": func() (string, error) {
			if in.Backup != nil {
				return o.fillVolume(ctx, r, *in.Backup)
			}
			if len(in.Addons) > 0 {
				return "", o.firstAddons(ctx, r, in.Addons, in.BetaAPIs)
			}
			return "", o.putFiles(ctx, r, func(w io.Writer) error {
				if in.PackFiles != "" {
					return writePack(o.pluginPath(in.PackFiles), "", w)
				}
				folder := ""
				if r.Spec.bedrock() {
					folder = bedrockWorld // only the world comes from the files
				}
				return o.Import.WriteTar(ctx, in.UploadID, in.World, r.Spec, folder, w)
			})
		},
		"write_config": func() (string, error) {
			if r.Spec.bedrock() {
				return "", o.ownVolume(ctx, r)
			}
			want := managedFiles(r.Spec)
			if in.Backup != nil {
				want = append(slices.Clone(want), "server.properties")
			}
			files, err := o.readTexts(ctx, r.volume(), want)
			if err != nil {
				return "", err
			}
			edits, err := configEdits(r, files)
			if err != nil {
				return "", err
			}
			if err := o.applyEdits(ctx, r.volume(), edits); err != nil {
				return "", err
			}
			if len(in.Plugins) == 0 {
				return "", nil
			}
			return "", o.addPlugins(ctx, r, in.Plugins)
		},
		"create_container": func() (string, error) { return o.createContainer(ctx, r.ID, r.Spec, &r.Spec) },
		"start": func() (string, error) {
			if in.Backup != nil && r.Spec.bedrock() {
				if err := o.finishAddons(ctx, r); err != nil {
					return "", engineError(err)
				}
			}
			if !r.Spec.bedrock() {
				o.prepareMap(ctx, r) // the files can be those of a server with a map
			}
			return "", o.startContainer(ctx, r.ID)
		},
		"health_check": func() (string, error) {
			if err := o.waitHealthy(ctx, r, func(s string) { p.Note("health_check", s) }); err != nil || r.Spec.Network.Bedrock == nil {
				return "", err
			}
			return "", o.waitGeyser(ctx, r)
		},
		// The setting is in a file that only the first start of the server makes.
		"turn_on_beta_apis": func() (string, error) {
			if _, err := o.stop(ctx, r, time.Duration(r.Spec.StopTimeout)*time.Second); err != nil {
				return "", err
			}
			if err := o.finishAddons(ctx, r); err != nil {
				return "", engineError(err)
			}
			if err := o.startContainer(ctx, r.ID); err != nil {
				return "", err
			}
			return "", o.waitHealthy(ctx, r, func(s string) { p.Note("turn_on_beta_apis", s) })
		},
	}
	for _, s := range steps {
		err := p.Step(s, run[s])
		if err == nil {
			continue
		}
		if ctx.Err() != nil {
			return nil, err // the agent stops, and cleans up at its next start
		}
		if recorded {
			if e := o.undoDeploy(ctx, r); e != nil {
				f := (*core.OpError)(nil)
				if errors.As(err, &f) {
					f.Message += fmt.Sprintf(". The partial server could not be removed: %v", e)
				}
			}
		}
		return nil, err
	}
	created := r.VolumeCreated
	r.Deploying, r.VolumeCreated = false, false
	if err := o.store.put(r); err != nil {
		return nil, err
	}
	if in.Action == "import" {
		if err := o.Import.Delete(in.UploadID); err != nil {
			slog.Warn("the imported archive could not be deleted", "upload", in.UploadID, "error", err)
		}
	}
	if created && in.Action == "deploy" {
		o.addFirstPlayers(ctx, p, r, in)
	}
	return map[string]any{"image_digest": digest}, nil
}

// addPlugins adds files to the list that the volume already has.
func (o *Ops) addPlugins(ctx context.Context, r Record, list []PluginFile) error {
	state, err := o.store.plugins(r.Spec.VolumeName)
	if err != nil {
		return err
	}
	want := PluginState{Revision: state.Revision}
	add := map[string]bool{}
	for _, p := range list {
		add[p.FileName] = true
	}
	for _, p := range state.Files {
		if !add[p.FileName] {
			want.Files = append(want.Files, p)
		}
	}
	want.Files = append(want.Files, list...)
	return o.syncPlugins(ctx, r, want)
}

// addFirstPlayers fills the lists of a new server through its own commands,
// so that the server looks up each player's id. A wrong name does not fail the
// deployment, because the server is fine.
func (o *Ops) addFirstPlayers(ctx context.Context, p *core.Progress, r Record, in request) {
	var changes []playerChange
	for _, n := range in.InitialWhitelist {
		changes = append(changes, playerChange{Action: "whitelist_add", Name: n})
	}
	for _, n := range in.InitialOperators {
		changes = append(changes, playerChange{Action: "operator_add", Name: n})
	}
	if len(changes) == 0 {
		return
	}
	if r.Spec.bedrock() {
		// Its lists are files, so there is nothing to wait for.
		if err := o.changePlayers(ctx, r, changes); err != nil {
			p.Note("health_check", fmt.Sprintf("The server runs, but some players could not be added: %v", err))
		}
		return
	}
	// The status port can open a moment before commands are accepted.
	for range 10 {
		if _, err := o.rcon(ctx, containerName(r.ID), "list"); err == nil {
			break
		}
		time.Sleep(o.Poll)
	}
	if err := o.changePlayers(ctx, r, changes); err != nil {
		p.Note("health_check", fmt.Sprintf("The server runs, but some players could not be added: %v", err))
	}
}

// undoDeploy removes the container, and the volume only if this deployment
// created it.
func (o *Ops) undoDeploy(ctx context.Context, r Record) error {
	name := containerName(r.ID)
	if c, err := o.engine.Inspect(ctx, name); err == nil && (c.Up() || c.State.Status == "restarting") {
		// It never worked, so there is no world to save.
		if err := o.engine.Signal(ctx, name, "SIGKILL"); err == nil {
			_, _ = o.engine.Wait(ctx, name)
		}
	}
	if err := o.discard(ctx, r.ID, name); err != nil {
		return err
	}
	if r.VolumeCreated {
		ok, err := o.engine.VolumeExists(ctx, r.Spec.VolumeName)
		if err == nil && ok {
			err = o.engine.RemoveVolume(ctx, r.Spec.VolumeName)
		}
		if err != nil {
			return err
		}
		o.store.forgetVolume(r.Spec.VolumeName)
	}
	o.dropNetwork(ctx, r.Spec)
	return o.store.remove(r.ID)
}

// putFiles streams the tar that write makes into the volume.
func (o *Ops) putFiles(ctx context.Context, r Record, write func(io.Writer) error) error {
	pr, pw := io.Pipe()
	written := make(chan error, 1)
	go func() {
		err := write(pw)
		pw.CloseWithError(err)
		written <- err
	}()
	putErr := o.files.PutTar(ctx, r.volume(), pr)
	pr.CloseWithError(errStopped)
	err := <-written
	if putErr != nil && (err == nil || errors.Is(err, errStopped)) {
		return engineError(putErr)
	}
	if e := (*core.OpError)(nil); err != nil && !errors.As(err, &e) && ctx.Err() == nil {
		err = core.Failf("engine_error", "The files could not be unpacked: %v", err)
	}
	return err
}
