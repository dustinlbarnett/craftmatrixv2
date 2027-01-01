package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"craftmatrix/internal/hosts"
	"craftmatrix/internal/hosts/hoststest"
	"craftmatrix/internal/identity"
	"craftmatrix/internal/imports"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/apitest"
	"craftmatrix/internal/platform/db/dbtest"
	"craftmatrix/internal/platform/events"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/platform/secrets"
	"craftmatrix/pkg/enroll"
)

type obj = map[string]any

// TestImport runs hosts, jobs, lifecycle and imports together, with a mock agent.
func TestImport(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	pool, hub := dbtest.New(t), events.NewHub()
	ctx, cancel := context.WithCancel(context.Background())
	box, err := secrets.NewBox(make([]byte, 32))
	must(err)
	ca, err := enroll.NewCA()
	must(err)
	inventory, err := hosts.New(hosts.Config{Pool: pool, Box: box, CA: ca, Hub: hub, PublicURL: "https://panel.example", Install: hoststest.Files(),
		PollEvery: 100 * time.Millisecond, EnrollEvery: 100 * time.Millisecond})
	must(err)
	user := httpapi.User{Name: "root", Role: "admin"}
	must(pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, role) VALUES ('root', 'x', 'admin') RETURNING id`).Scan(&user.ID))
	auth := apitest.Auth{User: user}
	runner, err := jobs.New(jobs.Config{Pool: pool, Hub: hub, Agents: inventory, Auth: auth, RetryEvery: 50 * time.Millisecond})
	must(err)
	uploads := imports.New(imports.Config{Pool: pool, Hub: hub, Agents: inventory, PollEvery: 50 * time.Millisecond})
	servers := lifecycle.New(lifecycle.Config{Pool: pool, Box: box, Hub: hub, Runner: runner, Agents: inventory, ImportDone: uploads.ImportDone})
	uploads.Deployer = importDeployer{servers}
	inventory.Observe(servers.Observe)
	accounts, err := identity.New(ctx, identity.Config{Pool: pool, Box: box}) // for the audit log
	must(err)
	srv, err := httpapi.New(httpapi.Config{Auth: auth})
	must(err)
	for _, h := range []map[string]httpapi.Handler{accounts.Handlers(), inventory.Handlers(), runner.Handlers(), servers.Handlers(), uploads.Handlers()} {
		srv.Handle(h)
	}
	for op, h := range uploads.Streams() {
		srv.HandleStream(op, h)
	}
	handler, err := srv.Build()
	must(err)
	c := apitest.Serve(t, handler).Client()
	var parts sync.WaitGroup
	for _, run := range []func(context.Context){inventory.Run, servers.Run, uploads.Run, hub.Run, func(ctx context.Context) {
		if err := runner.Run(ctx); err != nil {
			t.Error(err)
		}
	}} {
		parts.Go(func() { run(ctx) })
	}
	t.Cleanup(func() { cancel(); parts.Wait() })

	port := hoststest.FreePort(t)
	added := c.Must(t, "POST", "/hosts", obj{"name": "h", "agent_address": "127.0.0.1", "agent_port": port, "network_mode": "shared", "private_address": "10.0.0.1"})
	agent := hoststest.Start(t, port, added["token"].(string))
	host := added["host"].(obj)["id"].(string)
	wait := func(path, state string) (out obj) {
		t.Helper()
		hoststest.Eventually(t, path+" to be "+state, func() bool {
			out = c.Must(t, "GET", path, nil)
			return out["state"] == state || out["status"] == state
		})
		return out
	}
	wait("/hosts/"+host, "online")
	templates := map[any]any{}
	hoststest.Eventually(t, "templates", func() bool {
		for _, x := range c.Must(t, "GET", "/templates", nil)["items"].([]any) {
			if x.(obj)["software"] != "bedrock" {
				templates[x.(obj)["kind"]] = x.(obj)["id"]
			}
		}
		return len(templates) == 2
	})

	// A world is uploaded. The first try to import it fails.
	upload := c.Must(t, "POST", "/imports", obj{"host_id": host, "content": "world", "filename": "w.zip", "size_bytes": 5})
	path := "/imports/" + upload["id"].(string)
	r, _ := http.NewRequest("PATCH", c.API.URL+"/uploads/"+upload["id"].(string), bytes.NewReader([]byte("12345")))
	for k, v := range map[string]string{"Tus-Resumable": "1.0.0", "Upload-Offset": "0", "Content-Type": "application/offset+octet-stream"} {
		r.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(r)
	must(err)
	res.Body.Close()
	if res.StatusCode != 204 {
		t.Fatal(res.Status)
	}
	wait(path, "ready")
	body := obj{"name": "survival", "template_id": templates["server"], "exposure": "proxy_only", "eula_accepted": true, "accept_world_upgrade": true}
	agent.Control(t, "fail-next", obj{"action": "import", "code": "health_check_failed"})
	failed := c.Must(t, "POST", path+"/deploy", body)
	wait("/jobs/"+failed["job"].(obj)["id"].(string), "failed")
	wait(path, "ready")
	// The second try works, also with the same name.
	worked := c.Must(t, "POST", path+"/deploy", body)
	wait("/jobs/"+worked["job"].(obj)["id"].(string), "succeeded")
	if got := wait(path, "consumed"); got["instance_id"] != worked["instance"].(obj)["id"] {
		t.Error(got)
	}

	// Another world takes its place. The first try is undone by the host.
	server := worked["instance"].(obj)["id"]
	second := c.Must(t, "POST", "/imports", obj{"host_id": host, "content": "world", "folder_item": "world.zip"})
	path = "/imports/" + second["id"].(string)
	wait(path, "ready")
	// The host tells the state of a server a moment after the end of a job.
	running := func() { t.Helper(); wait("/instances/"+server.(string), "running") }
	running()
	replace := obj{"instance_id": server, "confirm_name": "survival", "accept_world_upgrade": true, "warning_seconds": 0}
	agent.Control(t, "fail-next", obj{"action": "replace_world", "code": "config_rolled_back"})
	batch := c.Must(t, "POST", path+"/replace-world", replace)
	wait("/batches/"+batch["id"].(string), "failed")
	wait(path, "ready")
	running()
	batch = c.Must(t, "POST", path+"/replace-world", replace)
	wait("/batches/"+batch["id"].(string), "succeeded")
	if got := wait(path, "consumed"); got["instance_id"] != server {
		t.Error(got)
	}

	// A proxy brings its server list. The mock's proxy uses legacy forwarding.
	proxy := c.Must(t, "POST", "/imports", obj{"host_id": host, "content": "proxy", "folder_item": "old-proxy"})
	path = "/imports/" + proxy["id"].(string)
	wait(path, "ready")
	body = obj{"name": "proxy", "template_id": templates["proxy"], "exposure": "direct", "host_port": 25565, "eula_accepted": false}
	c.Fails(t, "forwarding_change_not_confirmed", "POST", path+"/deploy", body)
	body["accept_forwarding_change"] = true
	out := c.Must(t, "POST", path+"/deploy", body)
	wait("/batches/"+out["batch"].(obj)["id"].(string), "succeeded")
	config := c.Must(t, "GET", "/instances/"+out["instance"].(obj)["id"].(string)+"/proxy", nil)
	if n := len(config["backends"].([]any)); n != 4 {
		t.Errorf("%d servers behind the proxy, want 4", n)
	}

	// The audit log says what came of each of them, newest first.
	for action, want := range map[string]string{"deployImport": "succeeded succeeded failed", "replaceWorld": "succeeded failed"} {
		var got []string
		for _, e := range c.Must(t, "GET", "/audit-events?action="+action, nil)["items"].([]any) {
			if e := e.(obj); e["outcome"] == "accepted" {
				got = append(got, fmt.Sprint(e["result"]))
			}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: got %v, want %s", action, got, want)
		}
	}
}
