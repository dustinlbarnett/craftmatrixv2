package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"craftmatrix/internal/worldmap"
)

// patch sends a part of a backup. announced is more than that if the
// connection is to break.
func (a *agent) patch(id string, offset int, part []byte, announced int) (int, string) {
	a.t.Helper()
	in, out := io.Pipe()
	go func() {
		_, _ = out.Write(part)
		if announced > len(part) {
			time.Sleep(300 * time.Millisecond)
			out.CloseWithError(io.ErrUnexpectedEOF)
			return
		}
		out.Close()
	}()
	req, err := http.NewRequest("PATCH", "https://"+a.addr()+"/v1/backups/"+id+"/content", in)
	must(a.t, err)
	req.ContentLength = int64(max(announced, len(part)))
	req.Header.Set("Content-Type", "application/offset+octet-stream")
	req.Header.Set("Upload-Offset", fmt.Sprint(offset))
	res, err := a.http.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header.Get("Upload-Offset") + string(b)
}

// A server moves to another host: its backup goes there in pieces, and becomes
// the new volume.
func TestBackupFromAnotherHost(t *testing.T) {
	from, to := start(t), start(t)
	id, moved, stopped := newID(81), newID(82), newID(83)
	wipe(t, id, moved, stopped)
	from.ok(deploy(id, spec(id, from.port+1)))
	from.exec(id, "sh", "-c", "mkdir -p world/region && head -c 3M /dev/urandom > world/region/r.mca && echo online-mode=false >> server.properties && touch ours")
	const oneSum = "7692c3ad3540bb803c020b3aee66cd8887123234ea0c6e7143c0add73ff431ed"
	from.call(204, "PUT", "/plugin-files/"+oneSum, []byte("one"))
	const emptySum = "8739c76e681f900923b900c9df0ef75cf421d39cabb54650c4b9ad19b6a76d85"
	from.call(204, "PUT", "/plugin-files/"+emptySum, append([]byte("PK\x05\x06"), make([]byte, 18)...)) // stands in for BlueMap
	plugins := []obj{{"file_name": "Good.jar", "sha256": oneSum, "enabled": true}, {"file_name": worldmap.FileName, "sha256": emptySum, "enabled": true}}
	from.ok(obj{"action": "sync_plugins", "instance_id": id, "revision": 1, "plugins": plugins, "restart": true, "warning_seconds": 0})
	b := backupID(81)
	from.ok(obj{"action": "backup", "instance_id": id, "backup_id": b})
	hash := from.exec(id, "sha256sum", "world/region/r.mca")

	about := from.call(200, "GET", "/backups/"+b, nil)
	r, err := from.try("GET", "/backups/"+b+"/content", nil)
	must(t, err)
	whole := r.body
	if about["size_bytes"] != float64(len(whole)) {
		t.Fatal(about, len(whole))
	}
	req, _ := http.NewRequest("GET", "https://"+from.addr()+"/v1/backups/"+b+"/content", nil)
	req.Header.Set("Range", "bytes=1000-")
	res, err := from.http.Do(req)
	must(t, err)
	part, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 206 || !bytes.Equal(part, whole[1000:]) {
		t.Fatal("range:", res.Status, len(part))
	}

	move := func(id string, port int) obj {
		return with(deploy(id, spec(id, port)), func(o obj) { o["backup"] = obj{"id": b, "revision": 4} })
	}
	at := func(n int) {
		t.Helper()
		if got := to.call(200, "PUT", "/backups/"+b, about)["received_bytes"]; got != float64(n) {
			t.Fatalf("%v bytes are there, want %d", got, n)
		}
	}
	to.call(404, "GET", "/backups/"+b, nil)
	if code, text := to.patch(b, 0, whole, 0); code != 404 {
		t.Fatal(code, text)
	}
	if got := to.call(507, "PUT", "/backups/"+b, obj{"size_bytes": int64(1) << 50, "info": about["info"]}); got["code"] != "not_enough_disk" {
		t.Fatal(got)
	}
	if got := to.backups(); got != "" {
		t.Fatal("left after a refusal:", got)
	}
	at(0)
	if code, text := to.patch(b, 0, whole[:100000], 0); code != 204 || text != "100000" {
		t.Fatal(code, text)
	}
	at(100000)
	if code, text := to.patch(b, 5, whole[5:], 0); code != 409 || !strings.Contains(text, "offset_mismatch") {
		t.Fatal(code, text)
	}
	to.fails("backup_missing", move(moved, to.port+2)) // not yet complete
	// The failed operation drops what was received, like any other use of it.
	at(0)
	to.patch(b, 0, whole[:200000], len(whole)) // the connection breaks
	eventually(t, 10*time.Second, func() error {
		r, err := to.try("PUT", "/backups/"+b, about)
		if err == nil && r.json()["received_bytes"] != 200000.0 {
			err = fmt.Errorf("%s", r.body)
		}
		return err
	})
	if code, text := to.patch(b, 200000, append(whole[200000:len(whole):len(whole)], 'x'), 0); code != 413 {
		t.Fatal(code, text)
	}
	to.crash() // what is not complete starts again
	at(0)
	if code, text := to.patch(b, 0, whole, 0); code != 204 {
		t.Fatal(code, text)
	}
	at(len(whole))
	if got := to.call(200, "GET", "/backups/"+b, nil)["size_bytes"]; got != float64(len(whole)) {
		t.Fatal(got)
	}
	to.crash() // and what is complete stays
	at(len(whole))

	o := to.ok(move(moved, to.port+2))
	to.wantSteps(o, "pull_image create_volume unpack write_config create_container start health_check")
	to.wantState(moved, "running", "running")
	if got := to.exec(moved, "sha256sum", "world/region/r.mca"); got != hash {
		t.Error("the world differs:", got, hash)
	}
	to.exec(moved, "sh", "-c", "test -e ours && test ! -e .craftmatrix-restore && test $(stat -c %u ours) = 1000")
	if got := file(t, moved, "/data/plugins/Good.jar"); got != "one" {
		t.Error("plugin:", got)
	}
	// The map is in no backup, so its folder has to be there again.
	to.exec(moved, "test", "-e", ".craftmatrix-map/maps.json")
	want(t, "server.properties", file(t, moved, "/data/server.properties"), "online-mode=true", "max-players=7")
	if got := to.instance(moved)["plugins_revision"]; got != 4.0 {
		t.Error("revision", got)
	}
	if got := to.backups(); got != "" {
		t.Error("the received backup is still there:", got)
	}
	if got := strings.Fields(from.backups()); len(got) != 3 || !slices.Contains(got, "json") || !slices.Contains(got, "gz") || !slices.Contains(got, "files") {
		t.Error("the backup of the first host:", got)
	}

	// A plugin that only came with the backup can be changed too.
	to.ok(with(obj{"action": "sync_plugins", "instance_id": moved, "revision": 5, "restart": true, "warning_seconds": 0}, func(o obj) {
		o["plugins"] = []obj{{"file_name": "Good.jar", "sha256": oneSum, "enabled": false}}
	}))
	if got := file(t, moved, "/data/plugins/Good.jar.disabled"); got != "one" {
		t.Error("plugin turned off:", got)
	}

	// A server that was stopped stays so.
	at(0)
	to.patch(b, 0, whole, 0)
	o = to.ok(with(move(stopped, to.port+3), func(o obj) { o["start"] = false }))
	to.wantSteps(o, "pull_image create_volume unpack write_config create_container (start) (health_check)")
	to.wantState(stopped, "stopped", "stopped")
	to.ok(obj{"action": "start", "instance_id": stopped})
	to.wantState(stopped, "running", "running")

	// A restore can use it too. One that fails to unpack leaves nothing.
	to.exec(stopped, "rm", "ours")
	at(0)
	to.patch(b, 0, whole, 0)
	to.ok(obj{"action": "restore_backup", "instance_id": stopped, "backup_id": b, "revision": 5, "warning_seconds": 0})
	to.exec(stopped, "test", "-e", "ours")
	if got := to.backups(); got != "" {
		t.Error("the received backup is still there:", got)
	}
	at(0)
	to.patch(b, 0, make([]byte, len(whole)), 0)
	wipe(t, moved)
	broken := newID(84)
	wipe(t, broken)
	to.fails("archive_invalid", move(broken, to.port+4))
	if engineCall(t, "GET", "/volumes/cm-test-"+broken, nil) != 404 || to.backups() != "" {
		t.Error("the failed deployment left something:", to.backups())
	}

	// The same files on the host that made them, without a transfer.
	from.ok(move(broken, from.port+5))
	from.exec(broken, "test", "-e", "ours")
	if got := from.backups(); !strings.Contains(got, "gz") {
		t.Error("its own backup is gone")
	}
	from.call(200, "PUT", "/backups/"+b, about)
	to.call(400, "PUT", "/backups/"+strings.ToUpper(strings.Replace(b, "3333", "abcd", 1)), about)
}
