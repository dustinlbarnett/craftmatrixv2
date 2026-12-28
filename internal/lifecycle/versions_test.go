package lifecycle

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"craftmatrix/internal/platform/httpapi"
)

// fakeVersions stands in for M11.
type fakeVersions struct{ silent bool }

func (v *fakeVersions) Has(_ context.Context, software, version string) (bool, error) {
	return slices.Contains([]string{"26.3", "26.4.1", "26.5", "1.26.71.1"}, version), nil
}

func (v *fakeVersions) Newest(context.Context) (string, error) {
	if v.silent {
		return "", httpapi.Conflict("source_unavailable", "Mojang does not answer")
	}
	return "1.26.71.1", nil
}

func (v *fakeVersions) Java(_ context.Context, version string) (int, error) {
	if v.silent {
		return 0, httpapi.Conflict("source_unavailable", "Mojang does not answer")
	}
	if version == "26.5" {
		return 29, nil
	}
	return 25, nil
}

// runs shows what is stored about the version of a server and of its world.
func (f *fixture) runs(t *testing.T, id string) string {
	t.Helper()
	return f.sql(t, `SELECT concat_ws(' ', i.minecraft_version, v.minecraft_version, substring(i.image_reference FROM '[^:]+$'), i.desired_state)
		FROM instances i JOIN volumes v ON v.id = i.volume_id WHERE i.id = $1`, id)
}

func TestChangeVersion(t *testing.T) {
	f := setup(t)
	versions := &fakeVersions{}
	f.Versions = versions
	host, agent := f.host(t, "one", "10.0.0.1")
	id := f.deploy(t, "lobby", f.paper, host, nil)
	proxy := f.deploy(t, "proxy", f.velocity, host, direct(25565))
	path := "/instances/" + id
	to := func(version string, more obj) obj {
		o := obj{"minecraft_version": version, "accept_world_upgrade": true, "warning_seconds": 0}
		for k, v := range more {
			o[k] = v
		}
		return o
	}
	f.Fails(t, "wrong_state", "PUT", "/instances/"+proxy+"/version", to("26.4.1", nil))
	f.Fails(t, "wrong_state", "PUT", path+"/version", to("26.3", nil))
	f.Fails(t, "world_downgrade", "PUT", path+"/version", to("1.21.4", nil))
	f.Fails(t, "unsupported_software", "PUT", path+"/version", to("26.9", nil))
	f.Fails(t, "invalid_request", "PUT", path+"/version", to("26.4-rc1", nil))
	f.Fails(t, "world_upgrade_not_confirmed", "PUT", path+"/version", to("26.4.1", obj{"accept_world_upgrade": false}))
	versions.silent = true
	f.Fails(t, "source_unavailable", "PUT", path+"/version", to("26.4.1", nil))
	versions.silent = false
	equal(t, "nothing yet", len(f.backups(t)), 0)
	was := f.runs(t, id)
	equal(t, "before", was, "26.3 26.3 java25 running")

	check := f.Must(t, "GET", path+"/version-check?minecraft_version=26.5", nil)
	equal(t, "check", fmt.Sprint(check["image"], " ", check["new_image"]), "docker.io/itzg/minecraft-server:java29 true")
	check = f.Must(t, "GET", path+"/version-check?minecraft_version=26.4.1", nil)
	equal(t, "check", fmt.Sprint(check["image"], " ", check["new_image"]), "docker.io/itzg/minecraft-server:java25 false")

	// The new version does not start, so the world from before comes back.
	agent.Control(t, "fail-next", obj{"action": "configure_instance", "code": "health_check_failed"})
	batch := f.Must(t, "PUT", path+"/version", to("26.4.1", nil))
	f.Fails(t, "instance_busy", "POST", path+"/stop", obj{})
	f.Fails(t, "wrong_state", "POST", "/batches/"+batch["id"].(string)+"/cancel", nil)
	state, done := f.batch(t, batch)
	equal(t, "failed", fmt.Sprint(state, done, batch["kind"]), "failed succeeded[stop lobby succeeded backup lobby succeeded configure_instance lobby failed restore_backup lobby succeeded start lobby succeeded]change_version")
	equal(t, "after the failure", f.runs(t, id), was)
	f.waitState(t, id, "running")
	equal(t, "backups", f.backups(t), []string{"lobby before_version_change ready"})

	// Older software must not get a world that could not be put back.
	for _, a := range []string{"configure_instance", "restore_backup"} {
		agent.Control(t, "fail-next", obj{"action": a, "code": "health_check_failed"})
	}
	state, done = f.batch(t, f.Must(t, "PUT", path+"/version", to("26.4.1", nil)))
	equal(t, "failed twice", fmt.Sprint(state, done), "failed failed[stop lobby succeeded backup lobby succeeded configure_instance lobby failed restore_backup lobby failed start lobby failed]")
	f.waitState(t, id, "stopped")
	f.do(t, "succeeded", "POST", path+"/start", nil)
	f.waitState(t, id, "running")

	// Without a backup nothing changes, and a server that did not stop runs on.
	agent.Control(t, "fail-next", obj{"action": "backup", "code": "not_enough_disk"})
	state, done = f.batch(t, f.Must(t, "PUT", path+"/version", to("26.4.1", nil)))
	equal(t, "no backup", fmt.Sprint(state, done), "failed succeeded[stop lobby succeeded backup lobby failed configure_instance lobby skipped start lobby succeeded]")
	f.waitState(t, id, "running")
	agent.Control(t, "fail-next", obj{"action": "stop", "code": "stop_timeout"})
	state, done = f.batch(t, f.Must(t, "PUT", path+"/version", to("26.4.1", nil)))
	equal(t, "no stop", fmt.Sprint(state, done), "failed[stop lobby failed backup lobby skipped configure_instance lobby skipped]")
	f.waitState(t, id, "running")

	// A stopped server stays stopped after a failure, and runs after a success.
	f.do(t, "succeeded", "POST", path+"/stop", obj{"warning_seconds": 0})
	f.waitState(t, id, "stopped")
	agent.Control(t, "fail-next", obj{"action": "configure_instance", "code": "health_check_failed"})
	state, done = f.batch(t, f.Must(t, "PUT", path+"/version", to("26.4.1", nil)))
	equal(t, "stopped", fmt.Sprint(state, done), "failed succeeded[backup lobby succeeded configure_instance lobby failed restore_backup lobby succeeded stop lobby succeeded]")
	f.waitState(t, id, "stopped")
	state, done = f.batch(t, f.Must(t, "PUT", path+"/version", to("26.5", nil)))
	equal(t, "changed", fmt.Sprint(state, done), "succeeded[backup lobby succeeded configure_instance lobby succeeded]")
	f.waitState(t, id, "running")
	equal(t, "after the change", f.runs(t, id), "26.5 26.5 java29 running")
	equal(t, "audit", f.sql(t, `SELECT concat_ws(' ', target_name, details ->> 'from', details ->> 'to') FROM audit_events
		WHERE action = 'changeInstanceVersion' ORDER BY id DESC LIMIT 1`), "lobby 26.3 26.5")

	// The way back is the backup from before, with its version and image.
	last := f.list(t, "/backups")[0]
	restore := obj{"instance_id": id, "confirm_name": "lobby", "warning_seconds": 0, "use_backup_version": true}
	agent.Control(t, "fail-next", obj{"action": "configure_instance", "code": "health_check_failed"})
	state, done = f.batch(t, f.Must(t, "POST", "/backups/"+last["id"].(string)+"/restore", restore))
	equal(t, "back failed", fmt.Sprint(state, done), "failed succeeded[stop lobby succeeded backup lobby succeeded restore_backup lobby succeeded configure_instance lobby failed restore_backup lobby succeeded start lobby succeeded]")
	equal(t, "after a failed way back", f.runs(t, id), "26.5 26.5 java29 running")
	f.waitState(t, id, "running")
	state, done = f.batch(t, f.Must(t, "POST", "/backups/"+last["id"].(string)+"/restore", restore))
	equal(t, "back", fmt.Sprint(state, done), "succeeded[stop lobby succeeded backup lobby succeeded restore_backup lobby succeeded configure_instance lobby succeeded]")
	equal(t, "after the way back", f.runs(t, id), was)
}

func TestImageFor(t *testing.T) {
	s := &Service{Config: Config{Versions: &fakeVersions{}}}
	for _, c := range [][3]string{
		{"docker.io/itzg/minecraft-server:java21", "26.4.1", "docker.io/itzg/minecraft-server:java25"},
		{"docker.io/itzg/minecraft-server:java17-alpine", "26.4.1", "docker.io/itzg/minecraft-server:java25-alpine"},
		{"docker.io/itzg/minecraft-server:java25", "26.4.1", "docker.io/itzg/minecraft-server:java25"},
		{"docker.io/itzg/minecraft-server:latest", "26.5", "docker.io/itzg/minecraft-server:latest"},
		{"docker.io/itzg/minecraft-server:java21@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", "26.5", ""},
	} {
		got, err := s.imageFor(context.Background(), c[0], c[1])
		equal(t, c[0], fmt.Sprint(got, " ", err != nil), fmt.Sprint(c[2], " ", c[2] == ""))
	}
}
