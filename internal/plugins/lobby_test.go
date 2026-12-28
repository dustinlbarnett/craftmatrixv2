package plugins

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"craftmatrix/internal/hosts/hoststest"
	"craftmatrix/lobby"
)

func TestLobby(t *testing.T) {
	f := setup(t)
	proxy := f.deploy(t, "main", "velocity", obj{"exposure": "direct", "host_port": 25565})
	behind := func(alias string) obj {
		return obj{"proxy": obj{"proxy_id": proxy, "alias": alias, "landing": alias == "hub", "confirm_restarts": true}}
	}
	hub := f.deploy(t, "hub", "paper", behind("hub"))
	games := f.deploy(t, "games", "fabric", behind("games"))
	f.deploy(t, "test", "paper", behind("test"))
	path := "/instances/" + hub
	view := func() string {
		t.Helper()
		v, out := f.Must(t, "GET", path+"/lobby", nil), []string{}
		for _, x := range v["servers"].([]any) {
			s := x.(obj)
			out = append(out, fmt.Sprint(s["alias"], " ", s["state"], " ", s["hidden"], " ", s["spot"]))
		}
		return fmt.Sprint(v["state"], " ", v["spots"], " ", v["proxy_answers"], ": ", strings.Join(out, ", "))
	}
	file := func(name string) string { return path + "/files/content?replace=true&path=" + url.QueryEscape(name) }
	// has waits for what the plugin would read.
	has := func(want string) {
		t.Helper()
		got := ""
		hoststest.Eventually(t, "the lobby to have "+want, func() bool {
			code, body := f.send(t, "GET", file(lobby.ServersFile), nil)
			if code != 200 {
				return false
			}
			list := []string{}
			for _, s := range body["servers"].([]any) {
				list = append(list, fmt.Sprint(s.(obj)["name"], " ", s.(obj)["state"]))
			}
			got = strings.Join(list, ", ")
			return got == want
		})
	}

	check(t, "before", view(), "off <nil> <nil>: games online false <nil>, test online false <nil>")
	f.Fails(t, "wrong_state", "GET", "/instances/"+proxy+"/lobby", nil)
	check(t, "a Fabric server", f.Must(t, "GET", "/instances/"+games+"/lobby", nil)["state"], any("not_supported"))
	install := changes(change1("install", "craftmatrix", "lobby", lobby.Version))
	f.Fails(t, "plugin_incompatible", "POST", "/instances/"+games+"/plugin-changes", install)
	f.Fails(t, "not_found", "POST", path+"/plugin-changes", changes(change1("install", "craftmatrix", "lobby", "0.1")))

	f.state(t, hub, "running")
	f.do(t, "succeeded", "POST", path+"/plugin-changes", install)
	check(t, "before the restart", view(), "waiting <nil> <nil>: games online false <nil>, test online false <nil>")
	f.do(t, "succeeded", "POST", path+"/restart", obj{"warning_seconds": 0})
	check(t, "plugins", f.plugins(t, hub), "CraftMatrix Lobby "+lobby.Version)
	has("games online, test online")
	check(t, "on", view(), "on <nil> <nil>: games online false <nil>, test online false <nil>")

	// The plugin answers with a file, too.
	servers := f.Must(t, "GET", path+"/lobby", nil)["servers"].([]any)
	id := func(n int) string { return servers[n].(obj)["backend_id"].(string) }
	if code, body := f.send(t, "PUT", file(lobby.StatusFile), []byte(`{"proxy_answers":true,"spots":[{"number":1,"server":"`+id(1)+`"},{"number":2,"server":null}]}`)); code != 204 {
		t.Fatal(code, body)
	}
	check(t, "with spots", view(), "on 2 true: games online false <nil>, test online false 1")

	// Changes reach it without a restart.
	f.Must(t, "PUT", path+"/lobby", obj{"hidden": []string{id(1), hub}})
	has("games online")
	check(t, "hidden", view(), "on 2 true: games online false <nil>, test online true <nil>")
	check(t, "audit", f.sql(t, `SELECT details ->> 'hidden' FROM audit_events WHERE action = 'updateLobby'`), `["test"]`)
	f.do(t, "succeeded", "POST", "/instances/"+games+"/stop", obj{"warning_seconds": 0})
	has("games offline")
	f.Must(t, "PUT", path+"/lobby", obj{"hidden": []string{}})
	has("games offline, test online")
	f.deploy(t, "late", "paper", behind("Late"))
	has("games offline, Late online, test online")

	// An older version is offered the one of this program.
	f.sql(t, `UPDATE volume_plugins SET version_id = '0.1', version_name = '0.1' WHERE source = 'craftmatrix' RETURNING version_id`)
	check(t, "update", f.plugins(t, hub), "CraftMatrix Lobby 0.1>"+lobby.Version)
	f.state(t, hub, "running")
	f.do(t, "succeeded", "POST", path+"/plugin-changes", now(changes(change1("remove", "craftmatrix", "lobby", ""))))
	check(t, "removed", strings.HasPrefix(view(), "off "), true)
}
