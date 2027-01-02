package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"craftmatrix/internal/worldmap"
)

// TestRealMap lets the real BlueMap draw the map of a real server.
func TestRealMap(t *testing.T) {
	for n, software := range []string{"paper", "fabric", "neoforge"} {
		t.Run(software, func(t *testing.T) { realMap(t, software, newID(64+n)) })
	}
}

func realMap(t *testing.T, software, id string) {
	dir, image := os.Getenv("CM_TEST_BLUEMAP"), "localhost/cm-test-"+software
	jar, err := os.ReadFile(filepath.Join(dir, software+".jar"))
	if dir == "" || err != nil {
		t.Skip("CM_TEST_BLUEMAP names no folder with BlueMap as " + software + ".jar")
	}
	a := start(t)
	wipe(t, id)
	if engineCall(t, "GET", "/images/"+image+"/json", nil) != 200 {
		t.Skip("the image " + image + " was not built")
	}
	a.ok(deploy(id, with(spec(id, a.port+1), func(o obj) { o["software"], o["image"], o["memory_mb"] = software, image, 2048 })))
	path := "/instances/" + id + "/map"
	if m := a.call(200, "GET", path, nil); m["conflict"] != nil || len(m["maps"].([]any)) != 0 {
		t.Fatal("before", m)
	}

	// The test machine may not let containers download the game and the library
	// of BlueMap.
	files, err := exec.Command("tar", "--owner=1000", "--group=1000", "-C", filepath.Join(dir, "data"), "-c", ".").Output()
	must(t, err)
	cli, flag := "docker", "-H"
	if os.Getenv("CM_TEST_ENGINE") == "podman" {
		cli, flag = "podman", "--url"
	}
	put := exec.Command(cli, flag, "unix://"+os.Getenv("CM_TEST_SOCKET"), "cp", "-", "cm-"+id+":/data")
	put.Stdin = bytes.NewReader(files)
	if out, err := put.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}

	hash := sha256.Sum256(jar)
	sum := hex.EncodeToString(hash[:])
	a.call(204, "PUT", "/plugin-files/"+sum, jar)
	sync := func(revision int, plugins ...obj) {
		t.Helper()
		a.ok(obj{"action": "sync_plugins", "instance_id": id, "revision": revision, "plugins": append([]obj{}, plugins...), "restart": true, "warning_seconds": 0})
	}
	sync(1, obj{"file_name": worldmap.FileName, "sha256": sum, "enabled": true})
	dimensions := func() (out string) {
		for _, m := range a.call(200, "GET", path, nil)["maps"].([]any) {
			out += m.(obj)["dimension"].(string) + " "
		}
		return out
	}
	check := "minecraft:overworld minecraft:the_nether minecraft:the_end "
	if got := dimensions(); got != check {
		t.Errorf("dimensions %q", got)
	}
	a.exec(id, "rcon-cli", "forceload add 0 0 100 100")
	tile := func(level int) error {
		r, err := a.try("GET", fmt.Sprintf("%s/tile?map=overworld&level=%d&x=0&z=0", path, level), nil)
		if err != nil || r.status != 200 {
			return fmt.Errorf("level %d: %d %s %w", level, r.status, r.body, err)
		}
		img, err := png.Decode(bytes.NewReader(r.body))
		if err != nil {
			return err
		}
		if _, _, _, alpha := img.At(2, 2).RGBA(); alpha == 0 {
			return errors.New("nothing is drawn at the spawn")
		}
		return nil
	}
	// Paper makes the chunks later than it says. BlueMap waits for files to be
	// left alone, so they are not saved all the time.
	saved := time.Time{}
	eventually(t, 3*time.Minute, func() error {
		if time.Since(saved) > 20*time.Second {
			a.exec(id, "rcon-cli", "save-all flush")
			saved = time.Now()
		}
		return errors.Join(tile(1), tile(2), tile(3))
	})
	if s := a.exec(id, "sh", "-c", "cat .craftmatrix-map/maps/overworld/live/players.json"); !strings.HasPrefix(s, "{") {
		t.Error("players", s)
	}
	// Nothing but the game and RCON listens, so no web server of BlueMap.
	if s := a.exec(id, "sh", "-c", "cat /proc/net/tcp* | grep ' 0A '"); strings.Contains(s, ":1FA4 ") {
		t.Error("BlueMap has a port open")
	}
	want(t, "log", a.logs(id), "BlueMap")
	backup := backupID(64)
	a.ok(obj{"action": "backup", "instance_id": id, "backup_id": backup})
	out, err := exec.Command("tar", "-tzf", filepath.Join(a.dir, "state", "backups", backup+".tar.gz")).CombinedOutput()
	if err != nil || strings.Contains(string(out), ".craftmatrix-map/") || !strings.Contains(string(out), "level.dat") {
		t.Errorf("the backup has the map, or no world: %v", err)
	}

	sync(2)
	if got := dimensions(); got != "" {
		t.Error("after", got)
	}
	if s := a.exec(id, "sh", "-c", "ls -d .craftmatrix-map plugins/BlueMap config/bluemap 2>/dev/null; true"); s != "" {
		t.Error("left behind:", s)
	}
}
