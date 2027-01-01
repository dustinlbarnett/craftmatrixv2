package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"craftmatrix/internal/platform/s3"
	"craftmatrix/internal/platform/s3/s3test"
)

func backupID(n int) string { return strings.Replace(newID(n), "2222-4222", "3333-4222", 1) }

func (a *agent) backups() string {
	list, _ := filepath.Glob(filepath.Join(a.dir, "state", "backups", "*"))
	for i := range list {
		list[i] = strings.TrimLeft(filepath.Ext(list[i]), ".")
	}
	return strings.Join(list, " ")
}

func TestBackup(t *testing.T) {
	a := start(t)
	id, other := newID(71), newID(72)
	wipe(t, id, other)
	store := func(text string) string {
		h := sha256.Sum256([]byte(text))
		sum := hex.EncodeToString(h[:])
		a.call(204, "PUT", "/plugin-files/"+sum, []byte(text))
		return sum
	}
	one, two := store("one"), store("two")
	plugin := func(name, sum string) []obj { return []obj{{"file_name": name, "sha256": sum, "enabled": true}} }
	backup := func(id, b string) obj { return obj{"action": "backup", "instance_id": id, "backup_id": b} }
	restore := func(id, b string, rev int) obj {
		return obj{"action": "restore_backup", "instance_id": id, "backup_id": b, "revision": rev, "warning_seconds": 0}
	}
	sync := func(rev int, plugins []obj, restart bool) obj {
		return obj{"action": "sync_plugins", "instance_id": id, "revision": rev, "plugins": plugins, "restart": restart, "warning_seconds": 0}
	}
	is := func(id, path, text string) {
		t.Helper()
		if got := file(t, id, "/data/"+path); got != text {
			t.Errorf("%s contains %q, want %q", path, got, text)
		}
	}

	a.ok(with(deploy(id, spec(id, a.port+1)), func(o obj) { o["plugins"] = plugin("Good.jar", one) }))
	a.exec(id, "sh", "-c", "mkdir -p world/region && echo old > world/region/r.mca && chmod 640 world/region/r.mca && echo key: old > bukkit.yml && ln -s world other")
	first := backupID(71)
	o := a.ok(backup(id, first))
	a.wantSteps(o, "pause_saving copy_files resume_saving")
	log := a.logs(id)
	off, flush, on := strings.Index(log, "command: save-off"), strings.Index(log, "command: save-all flush"), strings.Index(log, "command: save-on")
	if off < 0 || flush < off || on < flush {
		t.Errorf("saving was not paused: %d %d %d", off, flush, on)
	}

	// What a person downloads is an ordinary archive.
	r, err := a.try("GET", "/backups/"+first+"/content", nil)
	must(t, err)
	if float64(len(r.body)) != o["result"].(obj)["size_bytes"] {
		t.Error("size", len(r.body), o["result"])
	}
	z, err := gzip.NewReader(bytes.NewReader(r.body))
	must(t, err)
	inside := map[string]string{}
	for tr := tar.NewReader(z); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		must(t, err)
		b, _ := io.ReadAll(tr)
		inside[h.Name] = string(b)
	}
	if inside["world/region/r.mca"] != "old\n" || inside["plugins/Good.jar"] != "one" {
		t.Error("archive:", inside)
	}

	// Everything changes, and something waits for a restart.
	a.exec(id, "sh", "-c", "echo new > world/region/r.mca && echo new > new.txt && rm other")
	a.ok(sync(1, plugin("Better.jar", two), true))
	a.ok(sync(2, plugin("Staged.jar", two), false))
	a.wantSteps(a.ok(restore(id, first, 3)), "unpack_backup warn_players save_world stop restore_files write_config start health_check")
	a.wantState(id, "running", "running")
	is(id, "world/region/r.mca", "old\n")
	is(id, "new.txt", "")
	is(id, "plugins/Good.jar", "one")
	is(id, "plugins/Better.jar", "")
	if a.instance(id)["plugins_revision"] != 3.0 {
		t.Error("revision", a.instance(id)["plugins_revision"])
	}
	for _, check := range []string{"test ! -e .craftmatrix-restore", "stat -c %u:%a world/region/r.mca | grep 1000:640", "test $(readlink other) = world", "grep server-port=25565 server.properties"} {
		a.exec(id, "sh", "-c", check)
	}
	a.wantSteps(a.ok(obj{"action": "restart", "instance_id": id, "warning_seconds": 0}), "warn_players save_world stop start health_check")
	a.ok(sync(4, append(plugin("Good.jar", one), plugin("More.jar", two)...), true)) // the plugin list is still whole

	// A backup that the server cannot start with.
	a.exec(id, "sh", "-c", "touch stub-no-start")
	bad := backupID(72)
	a.ok(backup(id, bad))
	a.exec(id, "sh", "-c", "rm stub-no-start; echo keep > world/region/r.mca")
	a.fails("config_rolled_back", restore(id, bad, 5))
	a.wantState(id, "running", "running")
	is(id, "world/region/r.mca", "keep\n")
	is(id, "plugins/More.jar", "two")
	if a.instance(id)["plugins_revision"] != 4.0 {
		t.Error("revision after rollback", a.instance(id)["plugins_revision"])
	}

	// A damaged or missing file does not even stop the server.
	path := filepath.Join(a.dir, "state", "backups", bad+".tar.gz")
	must(t, os.Truncate(path, 1000))
	started := a.logs(id)
	o = a.fails("archive_invalid", restore(id, bad, 5))
	a.wantSteps(o, "unpack_backup (warn_players) (save_world) (stop) (restore_files) (write_config) (start) (health_check)")
	a.call(204, "DELETE", "/backups/"+bad, nil)
	a.call(204, "DELETE", "/backups/"+bad, nil)
	a.call(404, "GET", "/backups/"+bad+"/content", nil)
	a.fails("backup_missing", restore(id, bad, 5))
	if strings.Contains(strings.TrimPrefix(a.logs(id), started), "command: stop") {
		t.Error("the server was stopped for a backup that cannot be used")
	}
	is(id, "world/region/r.mca", "keep\n")

	// Another server, which is stopped and stays so.
	a.ok(deploy(other, spec(other, a.port+2)))
	a.ok(obj{"action": "stop", "instance_id": other, "warning_seconds": 0})
	a.wantSteps(a.ok(restore(other, first, 1)), "unpack_backup (warn_players) (save_world) (stop) restore_files write_config (start) (health_check)")
	a.wantState(other, "stopped", "stopped")
	is(other, "world/region/r.mca", "old\n")
	a.wantSteps(a.ok(backup(other, backupID(73))), "(pause_saving) copy_files (resume_saving)")
	a.ok(obj{"action": "start", "instance_id": other})
	is(id, "world/region/r.mca", "keep\n")

	// An upload is on its way during a backup and a restore, and ends after them.
	body, more := io.Pipe()
	large := bytes.Repeat([]byte("0123456789abcdef"), 3<<16)
	req, err := http.NewRequest("PUT", "https://"+a.addr()+"/v1/instances/"+id+"/files/content?path=late/upload.bin&size_bytes="+strconv.Itoa(len(large)), body)
	must(t, err)
	req.Header.Set("Content-Type", "application/octet-stream")
	sent := make(chan string, 1)
	go func() {
		res, err := a.http.Do(req)
		if err != nil {
			sent <- err.Error()
			return
		}
		res.Body.Close()
		sent <- res.Status
	}()
	_, err = more.Write(large[:len(large)/2])
	must(t, err)
	eventually(t, 20*time.Second, func() error {
		if !strings.Contains(a.exec(id, "ls", "-A"), ".craftmatrix-upload-") {
			return errors.New("the upload has not arrived")
		}
		return nil
	})
	during := backupID(76)
	a.ok(backup(id, during))
	a.ok(restore(id, during, 5))
	_, err = more.Write(large[len(large)/2:])
	must(t, err)
	more.Close()
	if got := <-sent; got != "204 No Content" {
		t.Error("the upload ended with", got)
	}
	if got := a.exec(id, "sh", "-c", "wc -c < late/upload.bin; ls -A | grep -c craftmatrix-upload || true"); got != strconv.Itoa(len(large))+"\n0" {
		t.Errorf("after the upload: %q", got)
	}
	a.ok(restore(id, during, 5))
	a.exec(id, "sh", "-c", "test ! -e late && ! ls -A | grep craftmatrix-upload")
	a.call(204, "DELETE", "/backups/"+during, nil)

	// The agent dies in the middle of a backup.
	a.exec(id, "sh", "-c", "head -c 700M /dev/urandom > big")
	at := strings.Count(a.logs(id), "command: save-on")
	job := a.begin(backup(id, backupID(74)))
	eventually(t, 20*time.Second, func() error {
		if s := a.call(200, "GET", "/operations/"+job, nil)["steps"].([]any)[1].(obj); s["state"] != "running" || !strings.Contains(a.backups(), "partial") {
			return errors.New("not copying yet")
		}
		return nil
	})
	a.call(409, "POST", "/instances/"+id+"/files", obj{"changes": []obj{{"action": "delete", "path": "world"}}})
	a.crash()
	if e, _ := a.wait(job)["error"].(obj); e["code"] != "agent_restarted" {
		t.Error("the interrupted backup:", e)
	}
	eventually(t, 40*time.Second, func() error {
		if strings.Count(a.logs(id), "command: save-on") == at {
			return errors.New("saving is still paused")
		}
		return nil
	})
	if got := a.backups(); got != "json gz json gz" && got != "gz json gz json" && strings.Contains(got, "partial") {
		t.Error("left over:", got)
	}

	// And in the middle of a restore.
	big := backupID(75)
	a.ok(backup(id, big))
	a.exec(id, "sh", "-c", "echo later > world/region/r.mca; echo 5 > stub-slow-stop")
	for _, step := range []int{0, 3, 7} { // unpack_backup, stop, health_check
		job = a.begin(restore(id, big, 6))
		eventually(t, time.Minute, func() error {
			if s := a.call(200, "GET", "/operations/"+job, nil)["steps"].([]any)[step].(obj); s["state"] == "pending" {
				return errors.New("not there yet")
			}
			return nil
		})
		a.crash()
		eventually(t, time.Minute, func() error {
			if s := a.instance(id); s["state"] != "running" || s["desired_state"] != "running" {
				return errors.New("not running again")
			}
			return nil
		})
		is(id, "world/region/r.mca", "later\n")
		a.exec(id, "sh", "-c", "test ! -e .craftmatrix-restore")
	}
	a.ok(restore(id, big, 6))
	is(id, "world/region/r.mca", "keep\n")
}

// A restore that fails into a server that was down leaves it down.
func TestFailedRestoreWhileStopped(t *testing.T) {
	a := start(t)
	id, b := newID(77), backupID(77)
	wipe(t, id)
	a.ok(deploy(id, spec(id, a.port+1)))
	a.exec(id, "sh", "-c", `cp server.properties kept && printf 'a=\000\001\377' > server.properties`)
	a.ok(obj{"action": "backup", "instance_id": id, "backup_id": b})
	a.exec(id, "sh", "-c", "mv kept server.properties && echo new > new.txt")
	a.ok(obj{"action": "stop", "instance_id": id, "warning_seconds": 0})
	o := a.fails("engine_error", obj{"action": "restore_backup", "instance_id": id, "backup_id": b, "revision": 3, "warning_seconds": 0})
	a.wantSteps(o, "unpack_backup (warn_players) (save_world) (stop) restore_files write_config (start) (health_check)")
	a.wantState(id, "stopped", "stopped")
	if got := file(t, id, "/data/new.txt"); got != "new\n" {
		t.Errorf("the files from before are not back: %q", got)
	}
}

func TestBackupOfProxy(t *testing.T) {
	a := start(t)
	id := newID(76)
	wipe(t, id)
	a.ok(deploy(id, obj{"name": "proxy", "kind": "proxy", "software": "velocity", "minecraft_version": nil, "image": "localhost/cm-test-proxy", "memory_mb": 512,
		"cpu_limit": nil, "stop_timeout_seconds": 30, "volume_name": "cm-test-" + id, "forwarding_secret": secret,
		"settings": obj{}, "network": obj{"bind": "public", "host_port": a.port + 1, "proxy_network": nil}}))
	list := func(rev int, alias, secret string) {
		a.ok(obj{"action": "configure_proxy", "instance_id": id, "revision": rev, "forwarding_secret": secret, "forced_hosts": []obj{},
			"backends": []obj{{"alias": alias, "address": "10.255.0.1", "port": 25565, "default_order": 1}}})
	}
	list(1, "before", secret)
	a.wantSteps(a.ok(obj{"action": "backup", "instance_id": id, "backup_id": backupID(76)}), "(pause_saving) copy_files (resume_saving)")

	// The servers behind it and the secret stay as they are now, or nobody could join.
	const next = "another-secret-of-the-platform-01"
	list(2, "after", next)
	a.wantSteps(a.ok(obj{"action": "restore_backup", "instance_id": id, "backup_id": backupID(76), "revision": 1, "warning_seconds": 0}),
		"unpack_backup (warn_players) (save_world) stop restore_files write_config start health_check")
	text := file(t, id, "/server/velocity.toml")
	want(t, "velocity.toml", text, `after = "10.255.0.1:25565"`)
	if strings.Contains(text, "before") || strings.TrimSpace(file(t, id, "/server/forwarding.secret")) != next {
		t.Error("the backup brought its own servers or secret back:", text)
	}
}

// A copy goes to a storage, and comes back on another host.
func TestBackupStorage(t *testing.T) {
	a, srv := start(t), s3test.Start(t)
	id := newID(91)
	wipe(t, id)
	a.ok(deploy(id, spec(id, a.port+1)))
	a.exec(id, "sh", "-c", "mkdir -p world && echo old > world/level.dat && head -c 12M /dev/urandom > world/big")
	b := backupID(91)
	total := int64(a.ok(obj{"action": "backup", "instance_id": id, "backup_id": b})["result"].(obj)["size_bytes"].(float64))

	const part = 5 << 20
	key, ctx := "lobby/"+b+".tar.gz", t.Context()
	upload, err := srv.Bucket.Begin(ctx, key)
	must(t, err)
	links := srv.Bucket.PartLinks(key, upload, int((total+part-1)/part), time.Hour)
	send := obj{"action": "upload_backup", "backup_id": b, "part_bytes": part, "urls": links, "limit_mbit": nil}
	a.fails("upload_failed", with(send, func(o obj) { o["urls"] = links[1:] }))
	busy := 0
	srv.Fail(func(r *http.Request) int {
		if busy++; busy == 2 {
			return 503
		}
		return 0
	})
	result := a.ok(with(send, func(o obj) { o["urls"] = links }))["result"].(obj)
	tags := []string{}
	for _, x := range result["parts"].([]any) {
		tags = append(tags, x.(string))
	}
	o, err := srv.Bucket.Finish(ctx, key, upload, tags, total)
	must(t, err)

	// What this host knew about the backup is gone.
	a.call(204, "DELETE", "/backups/"+b, nil)
	a.fails("backup_missing", with(send, func(o obj) { o["urls"] = links }))
	a.exec(id, "sh", "-c", "echo new > world/level.dat; rm world/big")
	from := func(o3 s3.Object, sum any) obj {
		return obj{"action": "restore_backup", "instance_id": id, "backup_id": b, "revision": 1, "warning_seconds": 0,
			"download": obj{"url": srv.Bucket.GetLink(o3, time.Hour), "size_bytes": total, "sha256": sum, "info": result["info"]}}
	}
	a.fails("archive_invalid", from(o, strings.Repeat("0", 64)))
	a.fails("download_failed", from(s3.Object{Key: "none"}, result["sha256"]))
	if got := file(t, id, "/data/world/level.dat"); got != "new\n" {
		t.Error("a copy that cannot be used changed", got)
	}
	a.wantSteps(a.ok(from(o, result["sha256"])), "fetch_backup unpack_backup warn_players save_world stop restore_files write_config start health_check")
	if got := file(t, id, "/data/world/level.dat"); got != "old\n" {
		t.Error("restored:", got)
	}
	a.exec(id, "sh", "-c", "test $(stat -c %s world/big) = 12582912")
	if got := a.backups(); got != "" {
		t.Error("the download was not deleted:", got)
	}
}

// A host that gets a backup from elsewhere has the plugins only in the volume.
func TestPluginsAfterRestoreOnNewHost(t *testing.T) {
	first, srv := start(t), s3test.Start(t)
	from, to := newID(93), newID(94)
	wipe(t, from, to)
	store := func(a *agent, text string) string {
		h := sha256.Sum256([]byte(text))
		sum := hex.EncodeToString(h[:])
		a.call(204, "PUT", "/plugin-files/"+sum, []byte(text))
		return sum
	}
	jar := func(name, sum string, on bool) obj { return obj{"file_name": name, "sha256": sum, "enabled": on} }
	good, off, changed := store(first, "good"), store(first, "off"), store(first, "changed")
	installed := []obj{jar("Good.jar", good, true), jar("Off.jar", off, false), jar("Changed.jar", changed, true)}
	first.ok(with(deploy(from, spec(from, first.port+1)), func(o obj) { o["plugins"] = installed }))
	first.exec(from, "sh", "-c", "echo updated itself > plugins/Changed.jar")

	b, ctx := backupID(93), t.Context()
	total := int64(first.ok(obj{"action": "backup", "instance_id": from, "backup_id": b})["result"].(obj)["size_bytes"].(float64))
	key := "lobby/" + b + ".tar.gz"
	upload, err := srv.Bucket.Begin(ctx, key)
	must(t, err)
	sent := first.ok(obj{"action": "upload_backup", "backup_id": b, "part_bytes": 5 << 20, "limit_mbit": nil,
		"urls": srv.Bucket.PartLinks(key, upload, 1, time.Hour)})["result"].(obj)
	copied, err := srv.Bucket.Finish(ctx, key, upload, []string{sent["parts"].([]any)[0].(string)}, total)
	must(t, err)

	a := start(t)
	a.ok(deploy(to, spec(to, a.port+1)))
	a.ok(obj{"action": "restore_backup", "instance_id": to, "backup_id": b, "revision": 1, "warning_seconds": 0,
		"download": obj{"url": srv.Bucket.GetLink(copied, time.Hour), "size_bytes": total, "sha256": sent["sha256"], "info": sent["info"]}})
	sync := func(revision int, list ...obj) obj {
		return obj{"action": "sync_plugins", "instance_id": to, "revision": revision, "plugins": list, "restart": true, "warning_seconds": 0}
	}
	in := func(name, text string) {
		t.Helper()
		if got := file(t, to, "/data/plugins/"+name); got != text {
			t.Errorf("%s contains %q, want %q", name, got, text)
		}
	}

	// Removing files is undone, although the control plane never sent them here.
	a.fails("config_rolled_back", sync(2, jar("Changed.jar", changed, true), jar("bad.jar", store(a, "new"), true)))
	in("Good.jar", "good")
	in("Off.jar.disabled", "off")

	a.ok(sync(3, jar("Good.jar", good, false), jar("Off.jar", off, true), jar("Changed.jar", changed, true), jar("New.jar", store(a, "new"), true)))
	in("Good.jar.disabled", "good")
	in("Off.jar", "off")
	in("New.jar", "new")
	in("Changed.jar", "updated itself\n")
	// This would write a file that nobody has any more.
	a.fails("plugin_file_missing", sync(4, jar("Changed.jar", changed, false)))
}
