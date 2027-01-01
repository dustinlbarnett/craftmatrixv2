package plugins

import (
	"fmt"
	"strings"
	"testing"
)

func TestBedrockPlayers(t *testing.T) {
	f := setup(t)
	f.deploy(t, "lobby", "paper", obj{"exposure": "direct", "host_port": 25580})
	id := f.deploy(t, "main", "velocity", obj{"exposure": "direct", "host_port": 25565, "memory_mb": 512})
	path := "/instances/" + id
	memory := func() any { return f.Must(t, "GET", path, nil)["memory_mb"] }
	access := func(address string, port int) obj {
		return obj{"bedrock": obj{"address": address, "port": port, "console_players": false}, "confirm_restart": true}
	}
	off := obj{"bedrock": nil, "confirm_restart": true}
	setup := func() string {
		t.Helper()
		ports := f.sql(t, `SELECT coalesce(string_agg(protocol || container_port || '>' || host_port || bind, ' ' ORDER BY protocol), '') FROM instance_ports WHERE instance_id = $1 AND purpose = 'bedrock'`, id)
		return fmt.Sprint(f.Must(t, "GET", path+"/proxy", nil)["bedrock"], " | ", ports, " | ", f.plugins(t, id), " | ", f.onHost(t, id))
	}
	change := func(want string, body obj) {
		t.Helper()
		f.state(t, id, "running")
		check(t, "change", f.batch(t, f.Must(t, "PUT", path+"/proxy/bedrock", body)), want)
	}
	const none = "<nil> |  |  | "
	const plugins = " | Floodgate 2.2.5-b141!, Geyser 2.13.0-b1358! | floodgate-velocity.jar geyser-velocity.jar"
	const first = "map[address:play.example.com console_players:false port:19132] | tcp19132>19132public udp19132>19132public" + plugins

	f.Fails(t, "confirmation_mismatch", "PUT", path+"/proxy/bedrock", obj{"bedrock": access("a.example", 19132)["bedrock"], "confirm_restart": false})
	f.Fails(t, "invalid_request", "PUT", path+"/proxy/bedrock", access("127.0.0.1", 19132))
	f.Fails(t, "wrong_state", "PUT", path+"/proxy/bedrock", off)
	for _, port := range []int{25565, 25580} {
		f.Fails(t, "port_unavailable", "PUT", path+"/proxy/bedrock", access("a.example", port))
	}
	lobby := f.sql(t, `SELECT id FROM instances WHERE name = 'lobby'`)
	f.Fails(t, "wrong_state", "PUT", "/instances/"+lobby+"/proxy/bedrock", access("a.example", 19132))

	// A download that fails changes nothing.
	f.sites.set(func() { f.sites.damaged["2.13.0-b1358"] = true })
	f.Fails(t, "download_mismatch", "PUT", path+"/proxy/bedrock", access("a.example", 19132))
	f.sites.set(func() { clear(f.sites.damaged); f.sites.down["geysermc"] = 503 })
	f.Fails(t, "source_unavailable", "PUT", path+"/proxy/bedrock", access("a.example", 19132))
	f.sites.set(func() { clear(f.sites.down) })
	check(t, "still off", f.Must(t, "GET", path+"/proxy", nil)["bedrock"], any(nil))

	// Neither does a proxy that does not start with it, or a list that fails.
	for _, action := range []string{"configure_instance", "sync_plugins"} {
		f.state(t, id, "running")
		f.agent.Control(t, "fail-next", obj{"action": action, "code": "health_check_failed"})
		change("failed succeeded", access("play.example.com", 19132))
		check(t, "after a failure of "+action, setup(), none)
		check(t, "memory", memory(), any(512.0))
	}

	change("succeeded", access("play.example.com", 19132))
	check(t, "on", setup(), first)
	check(t, "memory", memory(), any(768.0))
	small := obj{"memory_mb": 512, "cpu_limit": nil, "stop_timeout_seconds": 60, "settings": obj{}}
	f.Fails(t, "locked_setting", "PUT", path+"/settings", obj{"based_on": 1, "config": small, "restart": false})
	f.Fails(t, "plugin_locked", "POST", path+"/plugin-changes", changes(change1("remove", "geysermc", "geyser", "")))
	f.Fails(t, "port_unavailable", "POST", "/instances", obj{"name": "late", "template_id": f.templates["paper"], "host_id": f.host, "exposure": "direct", "host_port": 19132, "eula_accepted": true, "memory_mb": 1024})
	check(t, "versions", len(f.list(t, path+"/plugins/versions?source=geysermc&project_id=geyser")), 3)

	// A change of the address keeps the plugins. If it fails, the old one is back.
	f.state(t, id, "running")
	f.agent.Control(t, "fail-next", obj{"action": "configure_instance", "code": "health_check_failed"})
	change("failed succeeded", access("other.example.com", 19140))
	check(t, "after a failed change", setup(), first)
	change("succeeded", access("203.0.113.7", 19140))
	check(t, "changed", setup(), "map[address:203.0.113.7 console_players:false port:19140] | tcp19140>19140public udp19140>19140public"+plugins)

	// The same if turning it off fails.
	f.state(t, id, "running")
	f.agent.Control(t, "fail-next", obj{"action": "configure_instance", "code": "start_failed"})
	change("failed succeeded", off)
	if s := setup(); !strings.HasSuffix(s, plugins) {
		t.Fatal("after a failed end: ", s)
	}
	change("succeeded", off)
	check(t, "off", setup(), none)
}

// A backup brings back its plugins, but not the port. So the list has to match
// what is set now.
func TestBedrockAndBackups(t *testing.T) {
	f := setup(t)
	id := f.deploy(t, "main", "velocity", obj{"exposure": "direct", "host_port": 25565})
	path := "/instances/" + id
	backup := func() string {
		t.Helper()
		f.state(t, id, "running")
		f.do(t, "succeeded", "POST", path+"/backups", obj{})
		f.state(t, id, "running")
		return "/backups/" + f.list(t, "/backups")[0]["id"].(string) + "/restore"
	}
	body := obj{"instance_id": id, "confirm_name": "main", "backup_first": false}
	without := backup()
	check(t, "on", f.batch(t, f.Must(t, "PUT", path+"/proxy/bedrock", obj{"bedrock": obj{"address": "a.example", "port": 19132, "console_players": false}, "confirm_restart": true})), "succeeded")
	with := backup()
	f.Fails(t, "missing_dependency", "POST", without, body)
	check(t, "restore", f.batch(t, f.Must(t, "POST", with, body)), "succeeded")
	check(t, "after it", f.plugins(t, id), "Floodgate 2.2.5-b141!, Geyser 2.13.0-b1358!")
	f.state(t, id, "running")
	check(t, "off", f.batch(t, f.Must(t, "PUT", path+"/proxy/bedrock", obj{"bedrock": nil, "confirm_restart": true})), "succeeded")
	f.state(t, id, "running")
	check(t, "restore", f.batch(t, f.Must(t, "POST", with, body)), "succeeded")
	// Without the setup they are plugins like any other.
	check(t, "after it", f.plugins(t, id), "Floodgate 2.2.5-b141, Geyser 2.13.0-b1358")
}

// Another copy of Geyser would keep the proxy from starting.
func TestBedrockReplacesCopies(t *testing.T) {
	f := setup(t)
	f.sites.set(func() {
		f.sites.extra = append(f.sites.extra, standInVersion{source: "modrinth", project: "wKkoqHrH", id: "geyser01", version: "2.12", software: []string{"velocity"}})
	})
	id := f.deploy(t, "main", "velocity", obj{"exposure": "direct", "host_port": 25565})
	path := "/instances/" + id
	f.do(t, "succeeded", "POST", path+"/plugin-changes", now(changes(change1("install", "modrinth", "wKkoqHrH", "geyser01"))))
	check(t, "before", f.plugins(t, id), "Geyser geyser01")
	f.state(t, id, "running")
	check(t, "on", f.batch(t, f.Must(t, "PUT", path+"/proxy/bedrock", obj{"bedrock": obj{"address": "a.example", "port": 19132, "console_players": false}, "confirm_restart": true})), "succeeded")
	check(t, "after", f.plugins(t, id), "Floodgate 2.2.5-b141!, Geyser 2.13.0-b1358!")
}

// Consoles see the proxy through an extension, which Geyser loads from its own
// folder.
func TestConsolePlayers(t *testing.T) {
	f := setup(t)
	id := f.deploy(t, "main", "velocity", obj{"exposure": "direct", "host_port": 25565})
	path := "/instances/" + id
	change := func(want string, consoles bool) {
		t.Helper()
		f.state(t, id, "running")
		check(t, "change", f.batch(t, f.Must(t, "PUT", path+"/proxy/bedrock", obj{"bedrock": obj{"address": "a.example", "port": 19132, "console_players": consoles}, "confirm_restart": true})), want)
	}
	shown := func() string {
		t.Helper()
		return fmt.Sprint(f.Must(t, "GET", path+"/proxy", nil)["bedrock"].(obj)["console_players"], " ", f.plugins(t, id))
	}
	const without = "false Floodgate 2.2.5-b141!, Geyser 2.13.0-b1358!"
	const with = "true Floodgate 2.2.5-b141!, Geyser 2.13.0-b1358!, MCXboxBroadcast xbox0167!"
	change("succeeded", false)
	check(t, "without", shown(), without)
	f.state(t, id, "running")
	f.agent.Control(t, "fail-next", obj{"action": "configure_instance", "code": "health_check_failed"})
	change("failed succeeded", true)
	check(t, "after a failure", shown(), without)
	change("succeeded", true)
	check(t, "with", shown(), with)
	change("succeeded", false)
	check(t, "without again", shown(), without)

	// It can be updated like the others.
	change("succeeded", true)
	f.state(t, id, "running")
	f.do(t, "succeeded", "POST", path+"/plugin-changes", now(changes(change1("update", "geysermc", "mcxboxbroadcast", "xbox0166"))))
	f.state(t, id, "running")
	check(t, "older version", shown(), "true Floodgate 2.2.5-b141!, Geyser 2.13.0-b1358!, MCXboxBroadcast xbox0166!>xbox0167")
}

func TestExtensionFolder(t *testing.T) {
	list := files([]item{{Source: geyserMC, ProjectID: geyser, FileName: "a.jar"}, {Source: geyserMC, ProjectID: broadcast, FileName: "b.jar"}})
	check(t, "folders", list[0].Folder+"|"+list[1].Folder, "|Geyser-Velocity/extensions")
}

// A new server can bring its own proxy, which has the plugins from its first
// start on.
func TestDeployWithNewProxy(t *testing.T) {
	f := setup(t)
	f.deploy(t, "lobby", "paper", obj{"exposure": "direct", "host_port": 25580})
	proxy := func(more obj) obj {
		p := obj{"name": "both-proxy", "template_id": f.templates["velocity"], "host_port": 25565, "lan_visible": true,
			"bedrock": obj{"address": "192.168.1.20", "port": 19132, "console_players": false}}
		for k, v := range more {
			p[k] = v
		}
		return p
	}
	body := func(more obj) obj {
		b := obj{"name": "both", "template_id": f.templates["paper"], "host_id": f.host, "exposure": "proxy_only", "eula_accepted": true, "new_proxy": proxy(nil),
			"settings": obj{"motd": "Our island", "max_players": 30}}
		for k, v := range more {
			b[k] = v
		}
		return b
	}
	bedrock := func(address string, port int) obj {
		return obj{"new_proxy": proxy(obj{"bedrock": obj{"address": address, "port": port, "console_players": false}})}
	}
	left := func() string {
		t.Helper()
		return f.sql(t, `SELECT concat_ws(' ', (SELECT string_agg(name, ' ' ORDER BY name) FROM instances WHERE removed_at IS NULL), (SELECT count(*) FROM volumes WHERE state = 'attached'), (SELECT count(*) FROM instance_ports))`)
	}

	before := left()
	for _, x := range []struct {
		code string
		more obj
	}{
		{"invalid_request", obj{"proxy": obj{"proxy_id": f.host, "alias": "x", "confirm_restarts": true}}},
		{"wrong_state", obj{"exposure": "direct", "host_port": 25570}},
		{"eula_not_accepted", obj{"eula_accepted": false}},
		{"name_taken", obj{"new_proxy": proxy(obj{"name": "both"})}},
		{"name_taken", obj{"new_proxy": proxy(obj{"name": "lobby"})}},
		{"name_taken", obj{"name": "lobby"}},
		{"name_taken", obj{"name": "try"}},
		{"wrong_state", obj{"new_proxy": proxy(obj{"template_id": f.templates["paper"]})}},
		{"unsupported_software", obj{"template_id": f.templates["bedrock"]}},
		{"port_unavailable", obj{"new_proxy": proxy(obj{"host_port": 25580})}},
		{"port_unavailable", bedrock("a.example", 25580)},
		{"port_unavailable", bedrock("a.example", 25565)},
		{"invalid_request", bedrock("127.0.0.1", 19132)},
		{"insufficient_capacity", obj{"memory_mb": 4000000}},
	} {
		f.Fails(t, x.code, "POST", "/instances", body(x.more))
	}
	f.sites.set(func() { f.sites.down["geysermc"] = 503 })
	f.Fails(t, "source_unavailable", "POST", "/instances", body(nil))
	f.sites.set(func() { clear(f.sites.down) })
	check(t, "after refusals", left(), before)

	// Without the proxy there is no use in the server.
	f.agent.Control(t, "fail-next", obj{"action": "deploy", "code": "health_check_failed"})
	out := f.Must(t, "POST", "/instances", body(nil))
	check(t, "a proxy that fails", f.batch(t, out["batch"]), "failed")
	check(t, "after it", f.sql(t, `SELECT string_agg(name, ' ') FROM instances WHERE removed_at IS NULL`), "lobby")

	out = f.Must(t, "POST", "/instances", body(nil))
	b := out["batch"].(obj)
	check(t, "both", f.batch(t, b), "succeeded")
	check(t, "jobs", f.sql(t, `SELECT string_agg(j.type || ' ' || i.name, ', ' ORDER BY j.batch_position) FROM jobs j JOIN instances i ON i.id = j.instance_id WHERE j.batch_id = $1`, b["id"]),
		"deploy both-proxy, deploy both, configure_proxy both-proxy")
	id := f.sql(t, `SELECT id FROM instances WHERE name = 'both-proxy' AND removed_at IS NULL`)
	server := f.Must(t, "GET", "/instances/"+out["instance"].(obj)["id"].(string), nil)
	check(t, "server", fmt.Sprint(server["name"], server["exposure"], server["proxy_id"]), "bothproxy_only"+id)
	p := f.Must(t, "GET", "/instances/"+id, nil)
	check(t, "proxy", fmt.Sprint(p["host_port"], p["exposure"], p["memory_mb"], p["settings"]), fmt.Sprint(25565, "direct", 768, obj{"lan_visible": true, "motd": "Our island", "max_players": 30}))
	config := f.Must(t, "GET", "/instances/"+id+"/proxy", nil)
	check(t, "bedrock", config["bedrock"], any("map[address:192.168.1.20 console_players:false port:19132]"))
	entry := config["backends"].([]any)[0].(obj)
	check(t, "entry", fmt.Sprint(entry["alias"], entry["default_order"], config["revision"] == config["applied_revision"]), "both1 true")
	check(t, "plugins", f.plugins(t, id)+" | "+f.onHost(t, id), "Floodgate 2.2.5-b141!, Geyser 2.13.0-b1358! | floodgate-velocity.jar geyser-velocity.jar")
	f.state(t, id, "running")
	check(t, "off", f.batch(t, f.Must(t, "PUT", "/instances/"+id+"/proxy/bedrock", obj{"bedrock": nil, "confirm_restart": true})), "succeeded")
	check(t, "without them", f.plugins(t, id), "")
}
