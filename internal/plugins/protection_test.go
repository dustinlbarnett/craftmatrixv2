package plugins

import (
	"fmt"
	"testing"

	"craftmatrix/protect"
)

func TestProtection(t *testing.T) {
	f := setup(t)
	id := f.deploy(t, "hub", "paper", obj{})
	path := "/instances/" + id
	state := func(path string) string {
		t.Helper()
		v := f.Must(t, "GET", path+"/protection", nil)
		return fmt.Sprint(v["supported"], " ", v["protected"], " ", v["after_restart"])
	}
	on, off := obj{"protected": true}, obj{"protected": false}
	nowOn := obj{"protected": true, "restart": true, "warning_seconds": 0}

	check(t, "before", state(path), "true false false")
	f.Fails(t, "wrong_state", "PUT", path+"/protection", off)
	f.do(t, "succeeded", "PUT", path+"/protection", on)
	check(t, "before the restart", state(path), "true false true")
	f.Fails(t, "wrong_state", "PUT", path+"/protection", on)
	f.do(t, "succeeded", "POST", path+"/restart", obj{"warning_seconds": 0})
	check(t, "on", state(path), "true true true")
	check(t, "plugins", f.plugins(t, id), "CraftMatrix Protect "+protect.Version)
	check(t, "a lobby", f.Must(t, "GET", path+"/lobby", nil)["state"], any("off"))

	// An older version is offered the one of this program.
	f.sql(t, `UPDATE volume_plugins SET version_id = '0.1', version_name = '0.1' WHERE project_id = 'protect' RETURNING version_id`)
	check(t, "update", f.plugins(t, id), "CraftMatrix Protect 0.1>"+protect.Version)

	// The plugin comes back if somebody disabled it.
	f.state(t, id, "running")
	f.do(t, "succeeded", "POST", path+"/plugin-changes", now(changes(change1("disable", "craftmatrix", "protect", ""))))
	check(t, "disabled", state(path), "true false false")
	f.state(t, id, "running")
	f.do(t, "succeeded", "PUT", path+"/protection", nowOn)
	check(t, "enabled", state(path), "true true true")

	f.state(t, id, "running")
	f.do(t, "succeeded", "PUT", path+"/protection", off)
	check(t, "before the end", state(path), "true true false")
	f.do(t, "succeeded", "POST", path+"/restart", obj{"warning_seconds": 0})
	check(t, "off", state(path), "true false false")
	check(t, "audit", f.sql(t, `SELECT count(*)::text FROM audit_events WHERE action = 'updateProtection'`) != "0", true)

	fabric := "/instances/" + f.deploy(t, "modded", "fabric", obj{})
	check(t, "Fabric", state(fabric), "false false false")
	f.Fails(t, "plugin_incompatible", "PUT", fabric+"/protection", on)
}
