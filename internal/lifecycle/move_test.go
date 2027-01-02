package lifecycle

import (
	"context"
	"fmt"
	"testing"

	"craftmatrix/internal/hosts/hoststest"
)

// where shows the host and the ports of a server, and what its volume is called.
func (f *fixture) where(t *testing.T, id string) string {
	t.Helper()
	return f.sql(t, `SELECT concat_ws(' ', h.name, i.desired_state, p.bind, p.host_port) FROM instances i JOIN hosts h ON h.id = i.host_id
		JOIN volumes v ON v.id = i.volume_id AND v.host_id = i.host_id JOIN instance_ports p ON p.instance_id = i.id AND p.host_id = i.host_id WHERE i.id = $1 AND p.protocol = 'tcp'`, id)
}

func (f *fixture) count(t *testing.T, sql string, args ...any) string {
	t.Helper()
	return f.sql(t, `SELECT count(*)::text FROM `+sql, args...)
}

// clean does what Run does from time to time.
func (f *fixture) clean(t *testing.T) {
	t.Helper()
	if err := f.removeLeftovers(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := f.deleteDueVolumes(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := f.deleteDueBackups(context.Background()); err != nil {
		t.Fatal(err)
	}
	hoststest.Eventually(t, "jobs to end", func() bool { return f.count(t, `jobs WHERE finished_at IS NULL`) == "0" })
}

func TestMove(t *testing.T) {
	f := setup(t)
	one, first := f.host(t, "one", "10.0.0.1")
	two, second := f.host(t, "two", "10.0.0.2")
	id := f.deploy(t, "lobby", f.paper, one, direct(25565))
	f.deploy(t, "other", f.paper, two, direct(25570))
	proxy := f.deploy(t, "proxy", f.velocity, one, direct(25577))
	volume := f.get(t, id)["volume_id"].(string)
	path := "/instances/" + id + "/move"
	to := func(host string, port any) obj { return obj{"host_id": host, "host_port": port, "warning_seconds": 0} }

	f.Fails(t, "wrong_state", "POST", "/instances/"+proxy+"/move", to(two, 25577))
	f.Fails(t, "wrong_state", "POST", path, to(one, 25566))
	f.Fails(t, "invalid_request", "POST", path, to(two, nil))
	f.Fails(t, "port_unavailable", "POST", path, to(two, 25570))
	f.Fails(t, "not_found", "POST", path, to(id, 25565))
	f.exec(t, `INSERT INTO plugin_syncs (volume_id, revision, applied_revision, state) VALUES ($1, 2, 1, 'staged')`, volume)
	f.Fails(t, "wrong_state", "POST", path, to(two, 25565))
	f.exec(t, `UPDATE plugin_syncs SET state = 'applied', revision = 7, applied_revision = 7`)
	equal(t, "nothing began", f.count(t, `backups`)+f.count(t, `job_batches`), "00")

	// While it is on its way, its port and memory are taken on both hosts.
	second.Control(t, "fail-next", obj{"action": "receive_backup", "code": "broken"}) // the connection breaks once
	b := f.Must(t, "POST", path, to(two, 25565))
	f.Fails(t, "instance_busy", "POST", "/instances/"+id+"/start", nil)
	f.Fails(t, "port_unavailable", "POST", "/instances", f.body("late", f.paper, two, direct(25565)))
	f.Fails(t, "wrong_state", "POST", "/batches/"+b["id"].(string)+"/cancel", nil)
	equal(t, "backups", len(f.list(t, "/backups")), 0)
	state, done := f.batch(t, b)
	equal(t, "move", fmt.Sprint(state, done, b["kind"], b["label"]), "succeeded[stop lobby succeeded backup lobby succeeded deploy lobby succeeded]move_serverlobby")
	equal(t, "where", f.where(t, id), "two running public 25565")
	x := f.get(t, id)
	equal(t, "instance", fmt.Sprint(x["state"], x["host_id"] == two, x["volume_id"] == volume, x["host_port"]), "runningtrue true 25565")
	f.waitState(t, id, "running")
	hoststest.Eventually(t, "the new host to report it", func() bool {
		return f.sql(t, `SELECT coalesce(players_online, -1)::text FROM instances WHERE id = $1`, id) == "2"
	})

	// The old files can come back for a week. Their container goes first.
	left := `FROM volumes WHERE host_id = $1 AND label = 'lobby'`
	equal(t, "left", f.sql(t, `SELECT concat_ws(' ', state, left_by = $2, delete_after > now() + interval '6 days') `+left, one, id), "pending_deletion t t")
	old := f.sql(t, `SELECT id::text `+left, one)
	f.Must(t, "DELETE", "/volumes/"+old+"?confirm_name=lobby&immediately=true", nil)
	equal(t, "deleted once the container is gone", f.sql(t, `SELECT concat_ws(' ', state, delete_after <= now()) `+left, one), "pending_deletion t")
	f.Fails(t, "wrong_state", "POST", path, to(one, 25565))
	f.Must(t, "POST", "/volumes/"+old+"/restore", nil)
	f.Fails(t, "wrong_state", "POST", "/instances", f.body("again", f.paper, one, obj{"volume_id": old}))
	f.clean(t)
	equal(t, "removed", f.sql(t, `SELECT concat_ws(' ', state, left_by) `+left, one), "retained")
	equal(t, "transfers", f.count(t, `backups`), "0")
	again := f.deploy(t, "again", f.paper, one, obj{"volume_id": old})
	equal(t, "the old files", f.get(t, again)["volume_id"], any(old))

	// A stopped one stays so, and can go back to where it was.
	f.do(t, "succeeded", "POST", "/instances/"+id+"/stop", obj{"warning_seconds": 0})
	f.waitState(t, id, "stopped")
	state, done = f.batch(t, f.Must(t, "POST", path, to(one, 25565)))
	equal(t, "move back", fmt.Sprint(state, done), "succeeded[backup lobby succeeded deploy lobby succeeded]")
	equal(t, "where", f.where(t, id), "one stopped public 25565")
	f.do(t, "succeeded", "POST", "/instances/"+id+"/start", nil)
	f.waitState(t, id, "running")
	f.clean(t)

	// Whatever fails before the switch, the server runs again where it was.
	for _, c := range []struct {
		on           *hoststest.Agent
		action, code string
		want         string
	}{
		{first, "stop", "stop_timeout", "failed[stop lobby failed backup lobby skipped deploy lobby skipped]"},
		{first, "backup", "not_enough_disk", "failed succeeded[stop lobby succeeded backup lobby failed deploy lobby skipped start lobby succeeded]"},
		{second, "receive_backup", "not_enough_disk", "failed succeeded[stop lobby succeeded backup lobby succeeded deploy lobby failed start lobby succeeded]"},
		{second, "deploy", "health_check_failed", "failed succeeded[stop lobby succeeded backup lobby succeeded deploy lobby failed start lobby succeeded]"},
		{second, "deploy", "agent_restarted", "failed succeeded[stop lobby succeeded backup lobby succeeded deploy lobby failed start lobby succeeded]"},
	} {
		c.on.Control(t, "fail-next", obj{"action": c.action, "code": c.code})
		state, done = f.batch(t, f.Must(t, "POST", path, to(two, 25565)))
		equal(t, c.action+" "+c.code, fmt.Sprint(state, done), c.want)
		if c.action != "stop" {
			equal(t, "where", f.where(t, id), "one running public 25565")
		}
		f.waitState(t, id, "running")
	}
	equal(t, "perhaps left", f.count(t, `volumes WHERE left_by = $1 AND host_id = $2`, id, two), "1")
	f.Fails(t, "wrong_state", "POST", path, to(two, 25565))
	f.clean(t) // the container, and then its volume
	f.clean(t)
	equal(t, "gone", f.count(t, `volumes WHERE host_id = $1 AND state <> 'deleted' AND label = 'lobby' AND delete_after <= now()`, two)+f.count(t, `backups`), "00")
	f.deploy(t, "late", f.paper, two, direct(25565)) // the port is free again
	equal(t, "audit", f.sql(t, `SELECT details ->> 'to_host' FROM audit_events WHERE action = 'moveInstance' LIMIT 1`), two)
}

func TestMoveBehindProxy(t *testing.T) {
	f := setup(t)
	one, first := f.host(t, "one", "10.0.0.1")
	two, _ := f.host(t, "two", "10.0.0.2")
	three, _ := f.host(t, "three", "10.0.0.3")
	proxy := f.deploy(t, "proxy", f.velocity, one, direct(25577))
	id := f.deploy(t, "lobby", f.paper, one, obj{"proxy": obj{"proxy_id": proxy, "alias": "lobby", "landing": true, "confirm_restarts": true}})
	path := "/instances/" + id + "/move"
	to := func(host string) obj { return obj{"host_id": host, "warning_seconds": 0, "confirm_restarts": true} }

	f.Fails(t, "confirmation_mismatch", "POST", path, obj{"host_id": two})
	f.exec(t, `UPDATE hosts SET private_address = NULL WHERE id = $1`, three)
	f.Fails(t, "wrong_state", "POST", path, to(three))
	state, done := f.batch(t, f.Must(t, "POST", path, to(two)))
	equal(t, "move", fmt.Sprint(state, done), "succeeded[stop lobby succeeded backup lobby succeeded deploy lobby succeeded configure_proxy proxy succeeded]")
	equal(t, "where", f.where(t, id), "two running private 25600")
	equal(t, "server", f.sent(t, id), "private 25600 secret")
	equal(t, "proxy", f.servers(t, proxy), "lobby=10.0.0.2:25600/1")
	_, applied := f.config(t, proxy)
	equal(t, "applied", applied, true)
	f.waitState(t, id, "running")
	f.waitState(t, proxy, "running")
	f.clean(t)

	// If only the proxy fails, the server stays where it is now.
	first.Control(t, "fail-next", obj{"action": "configure_proxy", "code": "config_rolled_back"})
	state, done = f.batch(t, f.Must(t, "POST", path, to(one)))
	equal(t, "move", fmt.Sprint(state, done), "failed[stop lobby succeeded backup lobby succeeded deploy lobby succeeded configure_proxy proxy failed]")
	equal(t, "where", f.where(t, id), "one running none")
	equal(t, "server", f.sent(t, id), "none network secret")
	equal(t, "proxy", f.servers(t, proxy), "lobby=cm-"+id+":25565/1")
	f.waitState(t, proxy, "running")
	f.do(t, "succeeded", "POST", "/instances/"+proxy+"/restart", obj{"warning_seconds": 0})
	_, applied = f.config(t, proxy)
	equal(t, "applied", applied, true)
}

func TestCopyServer(t *testing.T) {
	f := setup(t)
	one, _ := f.host(t, "one", "10.0.0.1")
	two, second := f.host(t, "two", "10.0.0.2")
	id := f.deploy(t, "lobby", f.paper, one, obj{"exposure": "direct", "host_port": 25565, "settings": obj{"motd": "Hello", "max_players": 9}})
	proxy := f.deploy(t, "proxy", f.velocity, one, direct(25577))
	volume := f.get(t, id)["volume_id"]
	f.exec(t, `INSERT INTO volume_modpacks (volume_id, source, project_id, version_id, loader_version) VALUES ($1, 'modrinth', 'p', 'v', '')`, volume)
	f.exec(t, `INSERT INTO data_packs (volume_id, file_name, source, project_id, version_id, size_bytes) VALUES ($1, 'x.zip', 'manual', 'x.zip', '1', 1)`, volume)
	path := "/instances/" + id + "/copy"
	as := func(name, host string, more obj) obj {
		b := obj{"name": name, "host_id": host, "exposure": "proxy_only"}
		for k, v := range more {
			b[k] = v
		}
		return b
	}

	f.Fails(t, "wrong_state", "POST", "/instances/"+proxy+"/copy", as("proxy2", two, direct(25577)))
	f.Fails(t, "name_taken", "POST", path, as("lobby", two, nil))
	f.Fails(t, "port_unavailable", "POST", path, as("lobby2", one, direct(25565)))
	f.Fails(t, "invalid_request", "POST", path, as("lobby2", one, obj{"exposure": "direct"}))
	f.Fails(t, "not_found", "POST", path, as("lobby2", id, nil))
	equal(t, "nothing began", f.count(t, `backups`)+f.count(t, `job_batches`), "00")

	out := f.Must(t, "POST", path, as("lobby2", two, direct(25565)))
	made := out["instance"].(obj)["id"].(string)
	equal(t, "the one that is copied", f.get(t, id)["state"], any("running"))
	state, done := f.batch(t, out["batch"])
	equal(t, "copy", fmt.Sprint(state, done, out["batch"].(obj)["kind"]), "succeeded[backup lobby succeeded deploy lobby2 succeeded]copy_server")
	f.waitState(t, made, "running")
	x := f.get(t, made)
	equal(t, "copy", fmt.Sprint(x["host_id"] == two, x["minecraft_version"], x["memory_mb"], x["host_port"], x["settings"].(obj)["motd"], x["settings"].(obj)["max_players"]), "true26.31024 25565Hello9")
	for _, table := range []string{"volume_modpacks", "data_packs"} {
		equal(t, table, f.count(t, table+` WHERE volume_id = $1`, x["volume_id"]), "1")
	}
	f.clean(t)
	equal(t, "backups", f.count(t, `backups`), "0")

	// On the same host nothing has to travel. A stopped server can be copied.
	f.do(t, "succeeded", "POST", "/instances/"+id+"/stop", obj{"warning_seconds": 0})
	f.waitState(t, id, "stopped")
	out = f.Must(t, "POST", path, as("lobby3", one, obj{"memory_mb": 2048, "proxy": obj{"proxy_id": proxy, "alias": "copy", "confirm_restarts": true}}))
	state, done = f.batch(t, out["batch"])
	equal(t, "copy", fmt.Sprint(state, done), "succeeded[backup lobby succeeded deploy lobby3 succeeded configure_proxy proxy succeeded]")
	third := out["instance"].(obj)["id"].(string)
	equal(t, "memory", f.get(t, third)["memory_mb"], any(2048.0))
	equal(t, "proxy", f.servers(t, proxy), "copy=cm-"+third+":25565/-")
	equal(t, "the one that is copied", f.get(t, id)["state"], any("stopped"))

	// One that fails leaves nothing.
	second.Control(t, "fail-next", obj{"action": "deploy", "code": "health_check_failed"})
	out = f.Must(t, "POST", path, as("lobby4", two, nil))
	state, done = f.batch(t, out["batch"])
	equal(t, "copy", fmt.Sprint(state, done), "failed[backup lobby succeeded deploy lobby4 failed]")
	f.clean(t)
	equal(t, "left", f.count(t, `instances WHERE removed_at IS NULL AND name = 'lobby4'`)+f.count(t, `volumes WHERE label = 'lobby4' AND state <> 'deleted'`)+f.count(t, `backups`), "000")
	second.Stop()
	f.waitHost(t, two, "offline")
	f.Fails(t, "host_offline", "POST", path, as("lobby5", two, nil))
}

func TestMoveAndCopyBedrock(t *testing.T) {
	f := setup(t)
	f.Versions = &fakeVersions{}
	one, _ := f.host(t, "one", "10.0.0.1")
	two, _ := f.host(t, "two", "10.0.0.2")
	id := f.deploy(t, "phones", f.bedrock, one, direct(19132))
	out := f.Must(t, "POST", "/instances/"+id+"/copy", obj{"name": "phones2", "host_id": one, "exposure": "direct", "host_port": 19133})
	if state, done := f.batch(t, out["batch"]); state != "succeeded" {
		t.Fatal(state, done)
	}
	if state, done := f.batch(t, f.Must(t, "POST", "/instances/"+id+"/move", obj{"host_id": two, "host_port": 19132, "warning_seconds": 0})); state != "succeeded" {
		t.Fatal(state, done)
	}
	equal(t, "ports", f.sql(t, `SELECT string_agg(concat_ws(' ', protocol, host_port, bind), ', ' ORDER BY protocol) FROM instance_ports WHERE instance_id = $1 AND host_id = $2`, id, two),
		"tcp 19132 public, udp 19132 public")
}
