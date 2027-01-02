package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"craftmatrix/pkg/enroll"
)

const inst = "10000000-0000-4000-8000-000000000001"

func opID(n int) string { return fmt.Sprintf("20000000-0000-4000-8000-%012d", n) }

func call(t *testing.T, c *http.Client, method, url string, in any, want int) obj {
	t.Helper()
	b, _ := json.Marshal(in)
	req, _ := http.NewRequest(method, url, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		t.Fatalf("%s %s: got %d want %d: %s", method, url, res.StatusCode, want, body)
	}
	var out obj
	json.Unmarshal(body, &out)
	return out
}

func spec(port any) obj {
	bind := "none"
	if port != nil {
		bind = "private"
	}
	return obj{"name": "lobby", "kind": "server", "software": "paper", "minecraft_version": "1.21.4", "image": "x", "memory_mb": 2048,
		"cpu_limit": nil, "stop_timeout_seconds": 120, "settings": obj{}, "volume_name": "v1",
		"network": obj{"bind": bind, "host_port": port, "proxy_network": nil}, "forwarding_secret": nil}
}

func TestOperations(t *testing.T) {
	m := newMock("00000000-0000-4000-8000-0000000000a1", 5*time.Millisecond)
	h, err := m.handler()
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(h)
	defer s.Close()
	ctl := httptest.NewServer(m.controls())
	defer ctl.Close()
	c, n := s.Client(), 0
	run := func(in obj, state string) obj {
		t.Helper()
		n++
		u := s.URL + "/v1/operations/" + opID(n)
		op := call(t, c, "PUT", u, in, 202)
		for op["state"] == "running" {
			op = call(t, c, "GET", fmt.Sprintf("%s?wait_seconds=5&after_revision=%v", u, op["revision"]), nil, 200)
		}
		if op["state"] != state {
			t.Fatalf("%v: %v", in["action"], op)
		}
		call(t, c, "DELETE", u, nil, 204)
		return op
	}
	stop := func(a string) obj { return obj{"action": a, "instance_id": inst, "warning_seconds": 0} }
	deploy := obj{"action": "deploy", "instance_id": inst, "spec": spec(25600), "volume": obj{"create": true}, "eula_accepted": true}

	call(t, ctl.Client(), "POST", ctl.URL+"/__mock/fail-next", obj{"action": "deploy", "code": "image_pull_failed"}, 204)
	run(deploy, "failed")
	if len(m.instances) != 0 {
		t.Fatal("failed deployment left an instance")
	}
	run(deploy, "succeeded")

	// Same id and body is safe. Same id with another body, or a second action, is refused.
	u := s.URL + "/v1/operations/"
	call(t, c, "PUT", u+opID(900), stop("restart"), 202)
	call(t, c, "PUT", u+opID(900), stop("restart"), 200)
	call(t, c, "PUT", u+opID(900), stop("stop"), 409)
	call(t, c, "PUT", u+opID(901), stop("stop"), 409)
	call(t, c, "GET", u+opID(900)+"?wait_seconds=1&after_revision=99", nil, 200)

	call(t, ctl.Client(), "POST", ctl.URL+"/__mock/fail-next", obj{"action": "stop", "code": "stop_timeout"}, 204)
	run(stop("stop"), "failed")
	if m.instances[inst].State != "running" {
		t.Fatal("a stop timeout must leave the server running")
	}
	run(stop("stop"), "succeeded")
	st := call(t, c, "GET", s.URL+"/v1/status", nil, 200)["instances"].([]any)[0].(obj)
	if st["state"] != "stopped" || st["desired_state"] != "stopped" {
		t.Fatal(st)
	}
	run(obj{"action": "start", "instance_id": inst}, "succeeded")
	run(obj{"action": "kill", "instance_id": inst}, "succeeded")
	run(obj{"action": "configure_instance", "instance_id": inst, "spec": spec(nil), "start": false, "warning_seconds": 0}, "succeeded")
	if m.instances[inst].State != "stopped" {
		t.Fatal("configuring a stopped server must not start it")
	}
	r := run(obj{"action": "configure_proxy", "instance_id": inst, "revision": 3, "forwarding_secret": "0123456789ab",
		"backends": []obj{{"alias": "a", "address": "10.0.0.1", "port": 25600, "default_order": 1},
			{"alias": "Old Lobby", "address": "192.0.2.9", "port": 25566, "default_order": nil, "outside": true}},
		"forced_hosts": []obj{{"domain": "play.example.com", "aliases": []string{"Old Lobby"}}}}, "succeeded")
	if o := m.instances[inst].Outside; len(o) != 1 || o[0]["online"] != true {
		t.Fatal(o)
	}
	if r["result"].(obj)["applied_revision"] != 3.0 {
		t.Fatal(r)
	}
	players := obj{"action": "manage_players", "instance_id": inst, "changes": []obj{{"action": "ban", "name": "Griefer", "reason": "tnt"}, {"action": "whitelist_add", "name": "Alex"}}}
	run(players, "failed") // the server is stopped
	run(obj{"action": "configure_instance", "instance_id": inst, "spec": spec(nil), "start": true, "warning_seconds": 0}, "succeeded")
	if m.instances[inst].State != "running" {
		t.Fatal("start: true must start a stopped server")
	}
	run(players, "succeeded")
	if l := call(t, c, "GET", s.URL+"/v1/instances/"+inst+"/players", nil, 200); len(l["bans"].([]any)) != 1 || len(l["whitelist"].([]any)) != 1 {
		t.Fatal(l)
	}
	files := s.URL + "/v1/instances/" + inst + "/config-files"
	call(t, c, "GET", files, nil, 200)
	for _, p := range []string{"forwarding.secret", "../x.yml", "/etc/x.yml", "plugins/Demo.jar", "a/../../x.yml"} {
		call(t, c, "GET", files+"/content?path="+p, nil, 403)
	}
	call(t, c, "PUT", files+"/content?path=server.properties", obj{"based_on": "x", "content": "x"}, 403)
	one := files + "/content?path=bukkit.yml"
	old := call(t, c, "GET", one, nil, 200)["sha256"]
	call(t, c, "PUT", one, obj{"based_on": "wrong", "content": "a: 1"}, 409)
	call(t, c, "PUT", one, obj{"based_on": old, "content": "a: 1"}, 200)
	run(stop("restart"), "succeeded")
	if f := call(t, c, "GET", one, nil, 200); f["content"] != "a: 1" {
		t.Fatal(f)
	}
	if f := call(t, c, "GET", one+"&version=previous", nil, 200); f["sha256"] != old {
		t.Fatal(f)
	}
	call(t, c, "DELETE", one, nil, 204)
	key := strings.Repeat("A", 43) + "="
	network := obj{"revision": "r1", "own_address": "10.213.0.1", "subnet": "10.213.0.0/24", "peers": []obj{
		{"host_id": inst, "public_key": key, "endpoint": "192.0.2.11:51820", "address": "10.213.0.2"}}}
	call(t, c, "PUT", s.URL+"/v1/network", network, 204)
	if st := call(t, c, "GET", s.URL+"/v1/status", nil, 200); st["network_revision"] != "r1" {
		t.Fatal(st)
	}
	network["peers"].([]obj)[0]["public_key"] = "x\nPostUp = reboot"
	call(t, c, "PUT", s.URL+"/v1/network", network, 400)
	jar := []byte("jar")
	sum := fmt.Sprintf("%x", sha256.Sum256(jar))
	sync := obj{"action": "sync_plugins", "instance_id": inst, "warning_seconds": 0, "revision": 1, "restart": false, "plugins": []obj{{"file_name": "a.jar", "sha256": sum, "enabled": true}}}
	run(sync, "failed")
	if m.instances[inst].State != "running" {
		t.Fatal("a missing plugin file must not stop the server")
	}
	put := func(sum string, want int) {
		t.Helper()
		req, _ := http.NewRequest("PUT", s.URL+"/v1/plugin-files/"+sum, bytes.NewReader(jar))
		req.Header.Set("Content-Type", "application/octet-stream")
		res, err := c.Do(req)
		if err != nil || res.StatusCode != want {
			t.Fatal(res, err)
		}
		res.Body.Close()
	}
	put(fmt.Sprintf("%064d", 0), 400)
	put(sum, 204)
	run(sync, "succeeded")
	if i := m.instances[inst]; i.Revision != 0 || i.State != "running" {
		t.Fatal("staging must not touch a running server")
	}
	if r := run(stop("restart"), "succeeded"); r["result"].(obj)["plugins_revision"] != 1.0 {
		t.Fatal(r)
	}
	sync["revision"], sync["restart"], sync["plugins"] = 2, true, []obj{}
	call(t, ctl.Client(), "POST", ctl.URL+"/__mock/fail-next", obj{"action": "sync_plugins", "code": "config_rolled_back"}, 204)
	run(sync, "failed")
	if i := m.instances[inst]; i.Revision != 1 || i.State != "running" {
		t.Fatal("a failed change must keep the previous plugins running")
	}
	if f := call(t, c, "GET", s.URL+"/v1/instances/"+inst+"/plugin-files", nil, 200); len(f["items"].([]any)) != 1 {
		t.Fatal(f)
	}
	saved := obj{"action": "backup", "instance_id": inst, "backup_id": opID(700)}
	back := obj{"action": "restore_backup", "instance_id": inst, "backup_id": opID(700), "revision": 5, "warning_seconds": 0}
	run(back, "failed")
	if r := run(saved, "succeeded"); r["result"].(obj)["size_bytes"] == nil {
		t.Fatal(r)
	}
	if r := run(back, "succeeded"); r["result"].(obj)["plugins_revision"] != 5.0 || m.instances[inst].State != "running" {
		t.Fatal(r)
	}
	call(t, c, "GET", s.URL+"/v1/backups/"+opID(700)+"/content", nil, 200)
	if f := call(t, c, "GET", s.URL+"/v1/backups/"+opID(700)+"/files", nil, 200); len(f["files"].([]any)) < 10 {
		t.Fatal(f)
	}
	m.instances[inst].Files["bukkit.yml"]["current"], m.instances[inst].Files["eula.txt"]["current"] = "new", "new"
	part := obj{"action": "restore_files", "instance_id": inst, "backup_id": opID(700), "files": []obj{{"path": "bukkit.yml", "to": "moved.yml"}}, "files_bytes": 1, "restart": false, "warning_seconds": 0}
	if r := run(part, "succeeded"); len(r["steps"].([]any)) != 2 || m.instances[inst].Files["moved.yml"]["current"] != "a: 1" || m.instances[inst].Files["eula.txt"]["current"] != "new" {
		t.Fatal(r)
	}
	part["restart"] = true
	if r := run(part, "succeeded"); len(r["steps"].([]any)) != 7 || m.instances[inst].State != "running" {
		t.Fatal(r)
	}
	call(t, c, "DELETE", s.URL+"/v1/backups/"+opID(700), nil, 204)
	call(t, c, "GET", s.URL+"/v1/backups/"+opID(700)+"/content", nil, 404)
	replace := obj{"action": "replace_world", "instance_id": inst, "upload_id": opID(701), "world": "world", "warning_seconds": 0}
	run(replace, "failed")
	call(t, c, "PUT", s.URL+"/v1/uploads/"+opID(701), obj{"content": "world", "folder_item": "world.zip"}, 201)
	time.Sleep(20 * time.Millisecond)
	run(replace, "succeeded")
	run(replace, "failed") // the upload is used up
	if m.instances[inst].State != "running" {
		t.Fatal(m.instances[inst].State)
	}
	run(obj{"action": "delete_volume", "volume_name": "v1"}, "failed")
	run(stop("remove"), "succeeded")
	if l := call(t, c, "GET", s.URL+"/v1/log-sets/"+inst+"/lines?limit=5", nil, 200); len(l["items"].([]any)) != 5 {
		t.Fatal("logs must survive removing the server", l)
	}
	if l := call(t, c, "GET", s.URL+"/v1/log-sets", nil, 200); len(l["items"].([]any)) != 2 {
		t.Fatal(l)
	}
	call(t, c, "PUT", s.URL+"/v1/settings", obj{"log_days": 29}, 400)
	call(t, c, "PUT", s.URL+"/v1/settings", obj{"log_days": 45}, 204)
	since := time.Now().Add(-5 * time.Minute).UTC().Format(time.RFC3339)
	if l := call(t, c, "GET", s.URL+"/v1/metrics?after="+since, nil, 200); len(l["items"].([]any)) < 9 || l["more"] != false {
		t.Fatal(l)
	}
	run(obj{"action": "delete_volume", "volume_name": "v1"}, "succeeded")

	// Unknown fields are refused, so raw container options cannot get through.
	bad := spec(nil)
	bad["env"] = obj{"X": "1"}
	call(t, c, "PUT", u+opID(902), obj{"action": "deploy", "instance_id": inst, "spec": bad, "volume": obj{"create": true}, "eula_accepted": true}, 400)

	// Upload and import.
	up := s.URL + "/v1/uploads/" + opID(500)
	call(t, c, "PUT", up, obj{"content": "world", "filename": "w.zip", "size_bytes": 6}, 201)
	chunk := func(off, data string, want int) {
		t.Helper()
		req, _ := http.NewRequest("PATCH", up, bytes.NewReader([]byte(data)))
		req.Header.Set("Content-Type", "application/offset+octet-stream")
		req.Header.Set("Upload-Offset", off)
		res, err := c.Do(req)
		if err != nil || res.StatusCode != want {
			t.Fatal(res, err)
		}
		res.Body.Close()
	}
	chunk("0", "abc", 204)
	chunk("0", "abc", 409)
	chunk("3", "def", 204)
	time.Sleep(30 * time.Millisecond)
	if v := call(t, c, "GET", up, nil, 200); v["state"] != "ready" {
		t.Fatal(v)
	}
	run(obj{"action": "import", "instance_id": inst, "spec": spec(nil), "upload_id": opID(500), "world": nil, "eula_accepted": true}, "succeeded")

	// A proxy from the import folder.
	call(t, c, "GET", s.URL+"/v1/import-folder", nil, 200)
	up = s.URL + "/v1/uploads/" + opID(501)
	call(t, c, "PUT", up, obj{"content": "proxy", "folder_item": "../etc"}, 400)
	call(t, c, "PUT", up, obj{"content": "proxy", "folder_item": "missing"}, 404)
	call(t, c, "PUT", up, obj{"content": "proxy"}, 400)
	call(t, c, "PUT", up, obj{"content": "proxy", "folder_item": "old-proxy"}, 201)
	time.Sleep(30 * time.Millisecond)
	if v := call(t, c, "GET", up, nil, 200); len(v["inspection"].(obj)["proxy"].(obj)["backends"].([]any)) != 4 {
		t.Fatal(v)
	}
	call(t, c, "GET", up+"/forwarding-secret", nil, 200)

	// A lost connection does not lose the result.
	call(t, c, "PUT", u+opID(903), stop("restart"), 202)
	call(t, ctl.Client(), "POST", ctl.URL+"/__mock/offline", obj{"seconds": 0.1}, 204)
	if _, err := c.Get(u + opID(903)); err == nil {
		t.Fatal("expected a dropped connection")
	}
	time.Sleep(120 * time.Millisecond)
	if op := call(t, c, "GET", u+opID(903), nil, 200); op["state"] != "succeeded" {
		t.Fatal(op)
	}
}

func TestEnrollment(t *testing.T) {
	ca, err := enroll.NewCA()
	if err != nil {
		t.Fatal(err)
	}
	client, _ := ca.ControlPlaneCert()
	hostID := "30000000-0000-4000-8000-000000000001"
	tok := enroll.NewToken(hostID, ca.Cert)
	parsed, err := enroll.ParseToken(tok.String())
	if err != nil {
		t.Fatal(err)
	}
	m := newMock(hostID, time.Millisecond)
	m.agent, _ = enroll.NewAgent(parsed)
	h, _ := m.handler()
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	srv := &http.Server{Handler: h, TLSConfig: m.agent.ServerTLS()}
	go srv.ServeTLS(ln, "", "")
	defer srv.Close()
	addr, ctx := ln.Addr().String(), context.Background()

	// Another CA, or a control plane with the wrong secret, cannot enroll it.
	keep := func([]byte, string) error { return nil }
	otherCA, _ := enroll.NewCA()
	otherClient, _ := otherCA.ControlPlaneCert()
	if _, err := enroll.Enroll(ctx, otherCA, otherClient, addr, tok, keep); err == nil {
		t.Fatal("agent accepted a foreign control plane")
	}
	if _, err := enroll.Enroll(ctx, ca, client, addr, enroll.NewToken(hostID, ca.Cert), keep); err == nil {
		t.Fatal("control plane accepted a wrong proof")
	}
	if _, err := enroll.Enroll(ctx, ca, client, "127.0.0.1:1", tok, keep); !errors.Is(err, enroll.ErrUnreachable) {
		t.Fatal(err)
	}
	failed := errors.New("database is down")
	if _, err := enroll.Enroll(ctx, ca, client, addr, tok, func([]byte, string) error { return failed }); !errors.Is(err, failed) || m.agent.Enrolled() {
		t.Fatal("agent enrolled although the certificate was not stored", err)
	}
	var stored []byte
	var storedKey string
	key, err := enroll.Enroll(ctx, ca, client, addr, tok, func(der []byte, k string) error {
		if m.agent.Enrolled() {
			t.Error("the certificate was installed before it was stored")
		}
		stored, storedKey = der, k
		return nil
	})
	if err != nil || len(key) != 44 || storedKey != key {
		t.Fatal(key, storedKey, err)
	}
	if c, err := x509.ParseCertificate(stored); err != nil || c.URIs[0].String() != "urn:craftmatrix:host:"+hostID {
		t.Fatal(c, err)
	}
	if _, err := enroll.Enroll(ctx, ca, client, addr, tok, keep); err == nil {
		t.Fatal("the token worked twice")
	}

	get := func(ca *enroll.CA, host string) error {
		c := &http.Client{Transport: &http.Transport{TLSClientConfig: enroll.ClientTLS(ca.Cert, client, host)}}
		res, err := c.Get("https://" + addr + "/v1/status")
		if err != nil {
			return err
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return fmt.Errorf("status %d", res.StatusCode)
		}
		return nil
	}
	if err := get(ca, hostID); err != nil {
		t.Fatal(err)
	}
	if get(ca, "30000000-0000-4000-8000-000000000002") == nil {
		t.Fatal("accepted a certificate for another host")
	}
}
