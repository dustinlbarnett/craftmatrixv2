package plugins

import (
	"testing"

	"craftmatrix/internal/hosts/hoststest"
)

func TestMoveAndCopyKeepTheList(t *testing.T) {
	f := setup(t)
	port := hoststest.FreePort(t)
	out := f.Must(t, "POST", "/hosts", obj{"name": "two", "agent_address": "127.0.0.1", "agent_port": port, "network_mode": "shared", "private_address": "10.0.0.2"})
	two, one := out["host"].(obj)["id"].(string), f.host
	hoststest.Start(t, port, out["token"].(string))
	hoststest.Eventually(t, "host to be online", func() bool { return f.sql(t, `SELECT status FROM hosts WHERE id = $1`, two) == "online" })

	main := f.deploy(t, "main", "velocity", obj{"exposure": "direct", "host_port": 25565})
	behind := func(alias string) obj {
		return obj{"proxy_id": main, "alias": alias, "landing": true, "confirm_restarts": true}
	}
	sky := f.deploy(t, "sky", "fabric", obj{"proxy": behind("sky")})
	path := "/instances/" + sky
	const mods = "Fabric API fabapi01, FabricProxy-Lite fabprox1!"
	const list = mods + ", LuckPerms luck0002"
	install := changes(change1("install", "modrinth", "LuckPerm", "luck0002"))
	f.do(t, "succeeded", "POST", path+"/plugin-changes", install)

	// What waits for a restart is not in the files yet.
	to := obj{"host_id": two, "confirm_restarts": true, "warning_seconds": 0}
	f.Fails(t, "wrong_state", "POST", path+"/move", to)
	f.do(t, "succeeded", "POST", path+"/restart", obj{"warning_seconds": 0})
	f.state(t, sky, "running")
	check(t, "before", f.plugins(t, sky), list)
	check(t, "move", f.batch(t, f.Must(t, "POST", path+"/move", to)), "succeeded")
	check(t, "after the move", f.plugins(t, sky), list)
	f.host = two
	before := f.onHost(t, sky)
	f.state(t, sky, "running")
	f.do(t, "succeeded", "POST", path+"/plugin-changes", now(changes(change1("remove", "modrinth", "LuckPerm", ""))))
	check(t, "a change after it", f.plugins(t, sky), mods)
	f.state(t, sky, "running")
	f.do(t, "succeeded", "POST", path+"/plugin-changes", now(install))
	check(t, "on the host", f.onHost(t, sky), before)

	// A server that only lets its proxy in is no use without one.
	f.state(t, sky, "running")
	f.state(t, main, "running")
	body := obj{"name": "sky2", "host_id": one, "exposure": "direct", "host_port": 25570}
	f.Fails(t, "wrong_state", "POST", path+"/copy", body)
	body = obj{"name": "sky2", "host_id": one, "exposure": "proxy_only", "proxy": behind("sky2")}
	out = f.Must(t, "POST", path+"/copy", body)
	second := out["instance"].(obj)["id"].(string)
	check(t, "copy", f.batch(t, out["batch"]), "succeeded")
	f.host = one
	check(t, "the copy", f.plugins(t, second), list)
	check(t, "on the host", f.onHost(t, second), before)
	f.state(t, second, "running")
	f.do(t, "succeeded", "POST", "/instances/"+second+"/plugin-changes", now(changes(change1("remove", "modrinth", "LuckPerm", ""))))
	check(t, "a change of the copy", f.plugins(t, second), mods)
	check(t, "the other one", f.plugins(t, sky), list)

	free := f.deploy(t, "free", "fabric", obj{"exposure": "direct", "host_port": 25580})
	f.state(t, main, "running")
	f.Fails(t, "missing_dependency", "POST", "/instances/"+free+"/copy", obj{"name": "free2", "host_id": one, "exposure": "proxy_only", "proxy": behind("free2")})
}
