package main

import (
	"crypto/md5"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// playerID is what the stub answers for a name.
func playerID(name string) string {
	h := md5.Sum([]byte(name))
	h[6], h[8] = h[6]&15|0x30, h[8]&63|128
	return fmt.Sprintf("%x-%x-%x-%x-%x", h[:4], h[4:6], h[6:8], h[8:10], h[10:])
}

func TestRestoreParts(t *testing.T) {
	a := start(t)
	id, b := newID(78), backupID(78)
	wipe(t, id)
	a.ok(deploy(id, spec(id, a.port+1)))
	alex := playerID("Alex")
	a.exec(id, "sh", "-c", fmt.Sprintf(`mkdir -p world/playerdata world/stats config/shop && echo old > world/level.dat && echo old > world/playerdata/%[1]s.dat && echo old > world/stats/%[1]s.json &&
		echo old > config/shop/a.yml && echo old > config/shop/b.yml && echo '[{"name":"Alex","uuid":"%[1]s"}]' > usercache.json`, alex))
	a.ok(obj{"action": "backup", "instance_id": id, "backup_id": b})
	a.exec(id, "sh", "-c", "for f in world/level.dat world/*/*.* config/shop/a.yml; do echo new > $f; done; rm config/shop/b.yml; echo new > config/shop/c.yml")
	is := func(path, text string) {
		t.Helper()
		if got := file(t, id, "/data/"+path); got != text {
			t.Errorf("%s contains %q, want %q", path, got, text)
		}
	}
	take := func(paths ...string) (out []obj) {
		for _, p := range paths {
			from, to, moved := strings.Cut(p, ">")
			if !moved {
				to = from
			}
			out = append(out, obj{"path": from, "to": to})
		}
		return out
	}
	part := func(restart bool, files ...string) obj {
		return obj{"action": "restore_files", "instance_id": id, "backup_id": b, "files": take(files...), "files_bytes": 10, "restart": restart, "warning_seconds": 0}
	}
	player := func(files ...string) obj {
		return with(part(false, files...), func(o obj) { o["player"] = alex })
	}

	// What is in it. The list of an older backup is made when somebody asks.
	first := a.call(200, "GET", "/backups/"+b+"/files", nil)
	want(t, "contents", fmt.Sprint(first), "path:world/playerdata/"+alex+".dat", "name:Alex", "path:config/shop size_bytes:0 type:folder")
	must(t, os.Remove(filepath.Join(a.dir, "state", "backups", b+".files")))
	if again := a.call(200, "GET", "/backups/"+b+"/files", nil); len(again["files"].([]any)) != len(first["files"].([]any)) || fmt.Sprint(again["names"]) != fmt.Sprint(first["names"]) {
		t.Error("the list from the archive is different", len(first["files"].([]any)), len(again["files"].([]any)))
	}
	a.call(404, "GET", "/backups/"+backupID(79)+"/files", nil)

	// A folder, while the server runs.
	before := a.logs(id)
	a.wantSteps(a.ok(part(false, "config/shop")), "unpack_backup restore_files")
	is("config/shop/a.yml", "old\n")
	is("config/shop/b.yml", "old\n")
	is("config/shop/c.yml", "")
	is("world/level.dat", "new\n")
	a.exec(id, "sh", "-c", "test ! -e .craftmatrix-restore && stat -c %u config/shop | grep 1000")

	// A player who is online, and the other names of the folders.
	a.exec(id, "rcon-cli", "join Alex")
	a.exec(id, "rcon-cli", "join Sam")
	o := a.ok(player("world/playerdata/"+alex+".dat>world/players/data/"+alex+".dat", "world/stats/"+alex+".json"))
	want(t, "the message", fmt.Sprint(o["steps"]), "Alex was online")
	want(t, "online", fmt.Sprint(a.call(200, "GET", "/instances/"+id+"/online-players", nil)), "names:[Sam]")
	is("world/players/data/"+alex+".dat", "old\n")
	is("world/playerdata/"+alex+".dat", "new\n")
	is("world/stats/"+alex+".json", "old\n")
	if strings.Contains(strings.TrimPrefix(a.logs(id), before), "command: stop") {
		t.Error("the server was stopped")
	}
	a.wantSteps(a.ok(player("world/playerdata/"+alex+".dat")), "unpack_backup restore_files")
	is("world/playerdata/"+alex+".dat", "old\n")

	// With a restart, and with one that does not work.
	a.wantSteps(a.ok(part(true, "world")), "unpack_backup warn_players save_world stop restore_files start health_check")
	is("world/level.dat", "old\n")
	is("world/players/data/"+alex+".dat", "")
	bad := backupID(79)
	a.exec(id, "sh", "-c", "touch stub-no-start")
	a.ok(obj{"action": "backup", "instance_id": id, "backup_id": bad})
	a.exec(id, "sh", "-c", "rm stub-no-start; echo keep > world/level.dat")
	a.fails("config_rolled_back", with(part(true, "world/level.dat", "stub-no-start"), func(o obj) { o["backup_id"] = bad }))
	a.wantState(id, "running", "running")
	is("world/level.dat", "keep\n")
	a.exec(id, "sh", "-c", "test ! -e stub-no-start && test ! -e .craftmatrix-restore")

	// What is not in the backup, and what the platform manages.
	a.fails("command_failed", part(false, "config/shop/a.yml", "config/shop/c.yml"))
	a.call(403, "PUT", "/operations/"+newID(90), part(false, "server.properties"))
	a.exec(id, "test", "!", "-e", ".craftmatrix-restore")

	// A plugin that the platform had installed then, and has no more.
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("one")))
	a.call(204, "PUT", "/plugin-files/"+sum, []byte("one"))
	plugins := func(rev int, list ...obj) obj {
		return obj{"action": "sync_plugins", "instance_id": id, "revision": rev, "plugins": append([]obj{}, list...), "restart": true, "warning_seconds": 0}
	}
	a.ok(plugins(1, obj{"file_name": "Was.jar", "sha256": sum, "enabled": true}))
	a.exec(id, "sh", "-c", "echo old > plugins/note.txt")
	with3 := backupID(80)
	a.ok(obj{"action": "backup", "instance_id": id, "backup_id": with3})
	a.ok(plugins(2))
	a.exec(id, "sh", "-c", "echo new > plugins/note.txt")
	from := func(o obj) { o["backup_id"] = with3 }
	a.fails("command_failed", with(part(false, "plugins/Was.jar"), from))
	a.ok(with(part(false, "plugins"), from))
	is("plugins/note.txt", "old\n")
	is("plugins/Was.jar", "")

	// The agent dies with the server down.
	a.exec(id, "sh", "-c", "echo 5 > stub-slow-stop")
	job := a.begin(part(true, "world"))
	eventually(t, time.Minute, func() error {
		if s := a.call(200, "GET", "/operations/"+job, nil)["steps"].([]any)[6].(obj); s["state"] == "pending" {
			return fmt.Errorf("not there yet")
		}
		return nil
	})
	a.crash()
	eventually(t, time.Minute, func() error {
		if s := a.instance(id); s["state"] != "running" {
			return fmt.Errorf("not running again")
		}
		return nil
	})
	is("world/level.dat", "keep\n")

	a.ok(obj{"action": "stop", "instance_id": id, "warning_seconds": 0})
	a.wantSteps(a.ok(part(true, "world")), "unpack_backup (warn_players) (save_world) (stop) restore_files (start) (health_check)")
	a.wantState(id, "stopped", "stopped")
	is("world/level.dat", "old\n")
	a.ok(player("world/playerdata/" + alex + ".dat"))
}
