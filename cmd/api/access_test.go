package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"craftmatrix/contracts"
	"craftmatrix/internal/hosts/hoststest"
	"craftmatrix/internal/platform/apitest"
	"craftmatrix/internal/platform/db/dbtest"

	"github.com/getkin/kin-openapi/openapi3"
)

// Two of everything: what ends in 1 belongs to the server that friend runs,
// and what ends in 2 to another one. Group jobs and hosts are made of both.
const twoServers = `
INSERT INTO approved_images (id, reference, kind) VALUES ('00000000-0000-4000-8000-000000000011', 'server', 'server');
INSERT INTO templates (id, name, kind, software, minecraft_version, image_id, memory_mb) VALUES ('00000000-0000-4000-8000-000000000021', 'Plain', 'server', 'paper', '1.21.4', '00000000-0000-4000-8000-000000000011', 2048);
INSERT INTO groups (id, name) VALUES ('00000000-0000-4000-8000-000000000070', 'hidden-group');
INSERT INTO users (id, username, password_hash, role, mfa_secret_enc, mfa_confirmed_at) VALUES
	('00000000-0000-4000-8000-0000000000a1', 'root', 'x', 'admin', 'x', now()), ('00000000-0000-4000-8000-0000000000a2', 'friend', 'x', 'limited', 'x', now());
INSERT INTO sessions (token_hash, user_id, csrf_token_hash, mfa_passed, created_at, last_used_at, expires_at)
	SELECT sha256(username::bytea), id, 'x', true, now(), now(), now() + interval '1 hour' FROM users;
CREATE TEMP TABLE two AS SELECT n, CASE n WHEN 1 THEN 'mine' ELSE 'hidden' END AS name, ('00000000-0000-4000-8000-00000000000' || n)::uuid AS host,
	('00000000-0000-4000-8000-00000000003' || n)::uuid AS volume, ('00000000-0000-4000-8000-00000000004' || n)::uuid AS server FROM generate_series(1, 2) n;
INSERT INTO hosts (id, name, agent_address, agent_port, status) SELECT host, name || '-host', '127.0.0.1', 1, 'offline' FROM two;
INSERT INTO volumes (id, host_id, engine_name, label) SELECT volume, host, name || '-volume', name || '-volume' FROM two;
INSERT INTO instances (id, host_id, template_id, volume_id, name, kind, software, minecraft_version, image_reference, source, exposure, eula_accepted_at)
	SELECT server, host, '00000000-0000-4000-8000-000000000021', volume, name || '-server', 'server', 'paper', '1.21.4', 'x', 'new', 'proxy_only', now() FROM two;
INSERT INTO settings_revisions (instance_id, number, state, memory_mb) SELECT server, 1, 'active', 2048 FROM two;
INSERT INTO job_batches (id, kind, label, requester_name, state) SELECT ('00000000-0000-4000-8000-00000000005' || n)::uuid, 'restore_backup', name || '-batch', 'x', 'running' FROM two;
INSERT INTO job_batches (id, kind, label, requester_name, state) VALUES ('00000000-0000-4000-8000-000000000053', 'group_restart', 'hidden-group', 'x', 'running');
INSERT INTO jobs (id, type, host_id, instance_id, state, finished_at, requester_name, batch_id, batch_position)
	SELECT ('00000000-0000-4000-8000-00000000006' || n)::uuid, 'restart', host, server, 'succeeded', now(), name || '-person', ('00000000-0000-4000-8000-00000000005' || n)::uuid, 1 FROM two;
INSERT INTO jobs (type, host_id, instance_id, state, finished_at, requester_name, batch_id, batch_position)
	SELECT 'restart', host, server, 'succeeded', now(), name || '-person', '00000000-0000-4000-8000-000000000053', n FROM two;
INSERT INTO backups (id, host_id, instance_id, volume_id, name, kind, software, minecraft_version, origin, requester_name, state, size_bytes)
	SELECT ('00000000-0000-4000-8000-00000000008' || n)::uuid, host, server, volume, name || '-server', 'server', 'paper', '1.21.4', 'manual', 'x', 'ready', 1 FROM two;
INSERT INTO schedules (id, name, instance_id, cron, timezone, next_run_at) SELECT ('00000000-0000-4000-8000-00000000009' || n)::uuid, name || '-schedule', server, '0 4 * * *', 'UTC', now() + interval '1 day' FROM two;
INSERT INTO schedules (id, name, group_id, cron, timezone, next_run_at) VALUES ('00000000-0000-4000-8000-000000000093', 'hidden-too', '00000000-0000-4000-8000-000000000070', '0 4 * * *', 'UTC', now() + interval '1 day');
INSERT INTO alerts (kind, subject_id, title, detail, link, opened_at, resolved_at) SELECT 'server_down', server, name || ' is down', 'x', '/', now(), now() FROM two;
INSERT INTO server_access VALUES ('00000000-0000-4000-8000-0000000000a2', '00000000-0000-4000-8000-000000000041', 'admin');
`

// TestAccessPerServer runs the whole program, and tries every operation of the
// contract as somebody who is admin of one server and nothing else.
func TestAccessPerServer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	pool := dbtest.New(t)
	if _, err := pool.Exec(ctx, twoServers); err != nil {
		t.Fatal(err)
	}
	install := filepath.Join(t.TempDir(), "install")
	if err := os.CopyFS(install, hoststest.Files()); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"DATA_DIR": t.TempDir(), "INSTALL_DIR": install, "DATABASE_URL": pool.Config().ConnString(),
		"INSECURE_COOKIE": "true", "PUBLIC_URL": "https://panel.example", "LISTEN": fmt.Sprintf("127.0.0.1:%d", hoststest.FreePort(t)), "WIREGUARD_PORT": fmt.Sprint(hoststest.FreePort(t))} {
		t.Setenv("CRAFTMATRIX_"+name, value)
	}
	ended := make(chan error, 1)
	go func() { ended <- run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-ended; err != nil {
			t.Error(err)
		}
	})
	base := "http://" + setting("LISTEN", "")
	hoststest.Eventually(t, "the API", func() bool {
		select {
		case err := <-ended:
			ended <- err
			t.Fatal("the API ended: ", err)
		default:
		}
		res, err := http.Get(base + "/api/v1/setup")
		if err == nil {
			res.Body.Close()
		}
		return err == nil
	})
	target, _ := url.Parse(base)
	api := apitest.Serve(t, http.NotFoundHandler()) // for its checks
	api.URL = base + "/api/v1"
	signIn := func(name string) *apitest.Client {
		c := api.Client()
		c.HTTP.Jar.SetCookies(target, []*http.Cookie{{Name: "cm_session", Value: name, Path: "/"}})
		c.Must(t, "GET", "/auth/session", nil)
		return c
	}
	root, friend := signIn("root"), signIn("friend")

	doc, err := openapi3.NewLoader().LoadFromData(contracts.API)
	if err != nil {
		t.Fatal(err)
	}
	// The id of the friend's object and of others of each kind.
	mine := map[string]string{"instance": id(41), "job": id(61), "batch": id(51), "backup": id(81), "schedule": id(91), "host": id(1)}
	others := map[string][]string{"instance": {id(42)}, "job": {id(62)}, "batch": {id(52), id(53)}, "backup": {id(82)}, "schedule": {id(92), id(93)}, "host": {id(2)}}
	// Without one of these, an id can be that of anything.
	all := []string{id(41), id(42), id(1), id(2), id(31), id(32), id(70)}
	code := func(r apitest.Result) string {
		if r.Status == 403 && r.Body == nil { // HEAD has no body
			return "forbidden"
		}
		return r.Code()
	}
	type try struct{ op, method, path string }
	var allowed []try
	lists := 0
	for path, item := range doc.Paths.Map() {
		for method, op := range item.Operations() {
			need, access := op.Extensions["x-min-role"], op.Extensions["x-server-access"]
			if need == "public" || need == "session" {
				continue
			}
			at := func(id string) string {
				return strings.NewReplacer("{id}", id, "{source}", "hangar", "{addon_id}", id).Replace(path)
			}
			refused := func(ids []string) {
				for _, id := range ids {
					if got := code(friend.Do(t, method, at(id), nil)); got != "forbidden" {
						t.Errorf("%s of %s: %q", op.OperationID, id, got)
					}
				}
			}
			switch access {
			case "list":
				lists++
				if op.OperationID == "streamEvents" {
					continue // below
				}
				seen, _ := json.Marshal(friend.Must(t, method, path, nil))
				if strings.Contains(string(seen), "hidden") || strings.Contains(string(seen), id(42)) {
					t.Errorf("%s shows too much: %s", op.OperationID, seen)
				}
				if op.OperationID != "listUpdates" && !strings.Contains(string(seen), id(41)) && !strings.Contains(string(seen), "mine") {
					t.Errorf("%s shows nothing: %s", op.OperationID, seen)
				}
				everything, _ := json.Marshal(root.Must(t, method, path, nil))
				if op.OperationID != "listUpdates" && !strings.Contains(string(everything), "hidden") && !strings.Contains(string(everything), id(42)) {
					t.Errorf("%s has nothing to hide, so this test proves nothing: %s", op.OperationID, everything)
				}
			case "any", "own":
				allowed = append(allowed, try{op.OperationID, method, at(id(41))})
			case nil, "none":
				refused(all)
			default:
				refused(others[access.(string)])
				allowed = append(allowed, try{op.OperationID, method, at(mine[access.(string)])})
			}
		}
	}
	if lists < 9 {
		t.Errorf("only %d lists were checked", lists)
	}

	// What a request names in its body counts too.
	for _, x := range []struct {
		method, path string
		body         obj
	}{
		{"POST", "/backups/" + id(81) + "/restore", obj{"instance_id": id(42), "confirm_name": "hidden-server"}},
		{"POST", "/schedules", obj{"name": "x", "target": obj{"type": "instance", "id": id(42)}, "cron": "0 4 * * *", "timezone": "UTC"}},
		{"POST", "/schedules", obj{"name": "x", "target": obj{"type": "group", "id": id(70)}, "cron": "0 4 * * *", "timezone": "UTC"}},
		{"PUT", "/schedules/" + id(91), obj{"name": "x", "target": obj{"type": "instance", "id": id(42)}, "cron": "0 4 * * *", "timezone": "UTC"}},
		{"PUT", "/instances/" + id(41) + "/settings", obj{"based_on": 1, "config": obj{"memory_mb": 4096, "cpu_limit": nil, "stop_timeout_seconds": 120, "settings": obj{}}}},
		{"PUT", "/instances/" + id(41) + "/settings", obj{"based_on": 1, "config": obj{"memory_mb": 2048, "cpu_limit": 4, "stop_timeout_seconds": 120, "settings": obj{}}}},
	} {
		friend.Fails(t, "forbidden", x.method, x.path, x.body)
	}
	friend.Must(t, "POST", "/schedules", obj{"name": "x", "target": obj{"type": "instance", "id": id(41)}, "cron": "0 4 * * *", "timezone": "UTC"})
	friend.Must(t, "POST", "/schedules", command(41))
	friend.Fails(t, "forbidden", "POST", "/schedules", command(42))

	// Live updates are about the same servers as the lists.
	req, _ := http.NewRequestWithContext(ctx, "GET", api.URL+"/events", nil)
	req.Header.Set("Accept", "text/event-stream")
	res, err := friend.HTTP.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	late := time.AfterFunc(20*time.Second, func() { res.Body.Close() })
	defer late.Stop()
	lines := bufio.NewScanner(res.Body)
	lines.Buffer(nil, 1<<20)
	lines.Scan() // connected
	save := obj{"based_on": 1, "config": obj{"memory_mb": 2048, "cpu_limit": nil, "stop_timeout_seconds": 100, "settings": obj{"motd": "new"}}}
	root.Must(t, "PUT", "/instances/"+id(42)+"/settings", save)
	friend.Must(t, "PUT", "/instances/"+id(41)+"/settings", save)
	got := false
	for !got && lines.Scan() {
		if strings.Contains(lines.Text(), "hidden") {
			t.Errorf("an event shows too much: %s", lines.Text())
		}
		got = strings.Contains(lines.Text(), "mine-server")
	}
	if !got {
		t.Error("no event about the friend's own server")
	}

	// These can change things, so they come last, and those that delete after the others.
	slices.SortStableFunc(allowed, func(a, b try) int { return strings.Index(a.method, "DELETE") - strings.Index(b.method, "DELETE") })
	for _, x := range allowed {
		if x.op == "streamLogs" {
			continue
		}
		if got := code(friend.Do(t, x.method, x.path, nil)); got == "forbidden" {
			t.Errorf("%s: the friend may not use their own server", x.op)
		}
	}

	// A lower role on the server, and then none.
	set := func(role string, servers ...any) {
		t.Helper()
		root.Must(t, "PATCH", "/users/00000000-0000-4000-8000-0000000000a2", obj{"role": role, "servers": append([]any{}, servers...)})
	}
	set("limited", obj{"instance_id": id(41), "role": "viewer"})
	friend.Must(t, "GET", "/instances/"+id(41), nil)
	friend.Fails(t, "forbidden", "POST", "/instances/"+id(41)+"/restart", obj{})
	friend.Fails(t, "forbidden", "GET", "/log-sets", nil)
	set("limited")
	friend.Fails(t, "forbidden", "GET", "/instances/"+id(41), nil)
	if list := friend.Must(t, "GET", "/instances", nil)["items"].([]any); len(list) != 0 {
		t.Error(list)
	}
	// A role for every server and a higher one on a single server add up.
	set("viewer", obj{"instance_id": id(41), "role": "operator"})
	if list := friend.Must(t, "GET", "/instances", nil)["items"].([]any); len(list) != 2 {
		t.Error(list)
	}
	if list := friend.Must(t, "GET", "/log-sets", nil)["items"].([]any); len(list) != 1 || list[0].(obj)["id"] != id(41) {
		t.Error(list)
	}
	// Commands need the role Admin on the very server.
	friend.Fails(t, "forbidden", "POST", "/schedules", command(41))
	friend.Fails(t, "forbidden", "POST", "/instances/"+id(41)+"/commands", obj{"command": "list"})
	friend.Fails(t, "forbidden", "POST", "/instances/"+id(42)+"/restart", obj{})
	friend.Fails(t, "host_offline", "POST", "/instances/"+id(41)+"/restart", obj{})

	// A list that cannot be saved changes nothing, and an admin needs none.
	account := "/users/00000000-0000-4000-8000-0000000000a2"
	grant := obj{"instance_id": id(41), "role": "operator"}
	root.Fails(t, "invalid_request", "PATCH", account, obj{"servers": []any{grant, grant}})
	root.Fails(t, "not_found", "PATCH", account, obj{"servers": []any{obj{"instance_id": id(99), "role": "viewer"}}})
	root.Fails(t, "invalid_request", "PATCH", account, obj{"servers": []any{obj{"instance_id": id(41), "role": "limited"}}})
	if u := root.Must(t, "PATCH", account, obj{"disabled": false}); len(u["servers"].([]any)) != 1 {
		t.Error(u)
	}
	if u := root.Must(t, "PATCH", account, obj{"role": "admin"}); len(u["servers"].([]any)) != 0 {
		t.Error(u)
	}
	u := root.Must(t, "POST", "/users", obj{"username": "other", "role": "limited", "temporary_password": "temporary password", "servers": []any{grant}})
	if len(u["servers"].([]any)) != 1 || u["role"] != "limited" {
		t.Error(u)
	}
}

func id(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-0000000000%02d", n) }

// command schedules a command for one server.
func command(server int) obj {
	return obj{"name": fmt.Sprint("command ", server), "action": "command", "command": "list", "target": obj{"type": "instance", "id": id(server)}, "cron": "0 4 * * *", "timezone": "UTC"}
}
