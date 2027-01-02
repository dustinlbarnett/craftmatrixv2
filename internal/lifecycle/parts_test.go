package lifecycle

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"craftmatrix/internal/platform/s3/s3test"
)

func TestContents(t *testing.T) {
	const alex, sam = "069a79f4-44e9-4726-a5be-fca90e38aaf5", "853c80ef-3c37-49fd-aa49-938b674adae6"
	read := func(level string, paths ...string) *contents {
		files := []obj{}
		for i, p := range paths {
			kind := "file"
			if strings.HasSuffix(p, "/") {
				kind = "folder"
			}
			files = append(files, obj{"path": strings.TrimSuffix(p, "/"), "type": kind, "size_bytes": 1, "modified_at": fmt.Sprintf("2026-01-01T00:00:%02dZ", i)})
		}
		b, _ := json.Marshal(obj{"files": files, "names": []obj{{"uuid": alex, "name": "Alex"}}, "level_name": level})
		c := &contents{}
		if err := json.Unmarshal(b, c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	old, now := "1.21.11", "26.1"
	c := read("main", "main/level.dat", "main/playerdata/"+alex+".dat", "main/playerdata/"+alex+".dat_old", "main/playerdata/"+sam+".dat", "main/stats/"+alex+".json",
		"other/playerdata/"+alex+".dat", "worlds/two/level.dat", "worlds/two/region/", "worlds/notes.txt", "plugins/", "plugins/a/b.yml", "top.txt", "main-two/x")
	show := func(list []*backupEntry) (out string) {
		for _, e := range list {
			out += fmt.Sprintf("%s %s %d %v\n", e.Name, e.Type, e.Size, e.World)
		}
		return out
	}
	equal(t, "top", show(c.folder("")), "main folder 5 true\nmain-two folder 1 false\nother folder 1 false\nplugins folder 2 false\ntop.txt file 1 false\nworlds folder 3 true\n")
	equal(t, "worlds", show(c.folder("worlds")), "notes.txt file 1 false\ntwo folder 2 true\n")
	equal(t, "an empty folder", len(c.folder("worlds/two/region")), 0)
	equal(t, "no folder", fmt.Sprint(c.folder("top.txt") == nil, c.folder("none") == nil, c.folder("worlds/two/region") == nil), "true true false")

	p := c.players()
	equal(t, "players", fmt.Sprint(len(p), p[0].UUID == sam, p[0].Name == nil, *p[1].Name), "2 true trueAlex")
	equal(t, "the same version", fmt.Sprint(c.player(alex, &old)), fmt.Sprintf("[{main/playerdata/%[1]s.dat main/playerdata/%[1]s.dat} {main/stats/%[1]s.json main/stats/%[1]s.json}]", alex))
	equal(t, "a newer one", fmt.Sprint(c.player(alex, &now)), fmt.Sprintf("[{main/playerdata/%[1]s.dat main/players/data/%[1]s.dat} {main/stats/%[1]s.json main/players/stats/%[1]s.json}]", alex))
	equal(t, "nobody", c.player("00000000-0000-4000-8000-000000000000", &old) == nil, true)
	c = read("world", "world/players/data/"+alex+".dat", "world/players/advancements/"+alex+".json")
	equal(t, "26.1", fmt.Sprint(len(c.players()), len(c.player(alex, &now))), "1 2")

	c = read("world", "world/level.dat", "a/b", "a/c", "d")
	choose := func(from, to string, restart bool, paths ...string) string {
		list, err := c.choose(paths, backup{Software: "paper", Version: &from}, instance{Name: "x", State: "running", Version: &to}, restart)
		if err != nil {
			return strings.SplitN(err.Error(), ":", 2)[0]
		}
		return fmt.Sprint(firstFiles(list), " ", c.size(list))
	}
	equal(t, "nested", choose(old, old, true, "a/b", "d", "a"), "a, d 3")
	equal(t, "a world", choose(old, old, true, "world"), "world 1")
	for _, refused := range []string{choose(old, old, false, "world/level.dat"), choose(old, now, true, "world"), choose(now, old, true, "world"), choose(old, old, true, "e"), choose(old, old, true, "../a")} {
		if strings.Contains(refused, " 1") || strings.Contains(refused, " 0") {
			t.Error(refused)
		}
	}
	equal(t, "no world", choose(now, old, false, "a"), "a 2")
}

func TestRestoreParts(t *testing.T) {
	f := setup(t)
	host, agent := f.host(t, "one", "10.0.0.1")
	id := f.deploy(t, "lobby", f.paper, host, nil)
	proxy := f.deploy(t, "proxy", f.velocity, host, direct(25565))
	f.do(t, "succeeded", "POST", "/instances/"+id+"/backups", obj{})
	one := "/backups/" + f.list(t, "/backups")[0]["id"].(string)
	names := func(path string) (out []string) {
		for _, e := range f.list(t, one+"/files?path="+path) {
			out = append(out, fmt.Sprint(e["name"], e["world"]))
		}
		return out
	}
	equal(t, "files", names("plugins"), []string{"Demofalse", "Demo.jarfalse"})
	equal(t, "files", names("world"), []string{"datapackstrue", "level.dattrue", "playerdatatrue", "regiontrue", "statstrue"})
	equal(t, "stored", f.sql(t, `SELECT (contents IS NOT NULL)::text FROM backups`), "true")
	f.Fails(t, "not_found", "GET", one+"/files?path=none", nil)
	f.Fails(t, "file_not_allowed", "GET", one+"/files?path=../etc", nil)
	f.exec(t, `UPDATE backups SET minecraft_version = '1.21.4'`)
	who := f.list(t, one+"/players")
	equal(t, "players", fmt.Sprintf("%d %v %v", len(who), who[0]["name"], who[1]["name"]), "3 Alex <nil>")

	path := "/instances/" + id + "/config-files/content?path=bukkit.yml"
	text := f.Must(t, "GET", path, nil)
	f.Must(t, "PUT", path, obj{"content": "new", "based_on": text["sha256"], "when": "now"})
	part := func(more obj) obj {
		o := obj{"backup_first": false, "restart": false, "warning_seconds": 0}
		for k, v := range more {
			o[k] = v
		}
		return o
	}
	restore := one + "/restore-files"
	f.Fails(t, "invalid_request", "POST", restore, part(nil))
	f.Fails(t, "invalid_request", "POST", restore, part(obj{"paths": []string{"bukkit.yml"}, "player": who[0]["uuid"]}))
	f.Fails(t, "not_found", "POST", restore, part(obj{"paths": []string{"none"}}))
	f.Fails(t, "not_found", "POST", restore, part(obj{"player": proxy}))
	f.Fails(t, "invalid_request", "POST", restore, part(obj{"player": "../../ops"}))
	f.Fails(t, "wrong_state", "POST", restore, part(obj{"paths": []string{"world"}, "restart": true})) // from before 26.1
	batch := f.Must(t, "POST", restore, part(obj{"paths": []string{"bukkit.yml"}, "backup_first": true}))
	f.Fails(t, "in_use", "DELETE", one, nil)
	state, done := f.batch(t, batch)
	equal(t, "files", fmt.Sprint(state, done, batch["kind"]), "succeeded[backup lobby succeeded restore_files lobby succeeded]restore_backup")
	equal(t, "the file", f.Must(t, "GET", path, nil)["content"], text["content"])
	equal(t, "audit", f.sql(t, `SELECT details ->> 'files' FROM audit_events WHERE action = 'restoreBackupFiles'`), "bukkit.yml")

	batch = f.Must(t, "POST", restore, part(obj{"player": who[0]["uuid"], "restart": true}))
	state, done = f.batch(t, batch)
	equal(t, "player", fmt.Sprint(state, done), "succeeded[restore_files lobby succeeded]")
	steps := f.Must(t, "GET", "/batches/"+batch["id"].(string), nil)["jobs"].([]any)[0].(obj)["steps"].([]any)
	equal(t, "steps of a player", len(steps), 2)
	equal(t, "audit", f.sql(t, `SELECT details ->> 'player' FROM audit_events WHERE action = 'restoreBackupFiles' AND details ? 'player'`), "Alex")
	equal(t, "where it goes now", f.sql(t, `SELECT params -> 'files' -> 0 ->> 'to' FROM jobs WHERE params ? 'player'`), "world/players/data/"+who[0]["uuid"].(string)+".dat")

	f.exec(t, `UPDATE backups SET minecraft_version = '26.4'`)
	f.Fails(t, "world_downgrade", "POST", restore, part(obj{"paths": []string{"world"}, "restart": true}))
	f.Fails(t, "world_downgrade", "POST", restore, part(obj{"player": who[0]["uuid"]}))
	f.exec(t, `UPDATE backups SET minecraft_version = '26.3'`)
	f.Fails(t, "wrong_state", "POST", restore, part(obj{"paths": []string{"world/region"}}))
	agent.Control(t, "fail-next", obj{"action": "restore_files", "code": "config_rolled_back"})
	world := part(obj{"paths": []string{"world/region"}, "restart": true})
	state, done = f.batch(t, f.Must(t, "POST", restore, world))
	equal(t, "undone", fmt.Sprint(state, done), "failed[restore_files lobby failed]")
	state, done = f.batch(t, f.Must(t, "POST", restore, world))
	equal(t, "a part of the world", fmt.Sprint(state, done), "succeeded[restore_files lobby succeeded]")
	f.waitState(t, id, "running")

	// Proxies have files, but no players.
	f.do(t, "succeeded", "POST", "/instances/"+proxy+"/backups", obj{})
	of := "/backups/" + f.list(t, "/backups")[0]["id"].(string)
	f.Fails(t, "unsupported_software", "GET", of+"/players", nil)
	state, done = f.batch(t, f.Must(t, "POST", of+"/restore-files", part(obj{"paths": []string{"plugins/Demo"}})))
	equal(t, "proxy", fmt.Sprint(state, done), "succeeded[restore_files proxy succeeded]")

	f.job(t, f.Must(t, "DELETE", "/instances/"+id+"?confirm_name=lobby", nil)["job"])
	f.Fails(t, "wrong_state", "POST", restore, world)
}

// The list stays when only a storage has the backup.
func TestPartsOfACopy(t *testing.T) {
	f, srv := setup(t), s3test.Start(t)
	host, _ := f.host(t, "one", "10.0.0.1")
	id := f.deploy(t, "lobby", f.paper, host, nil)
	st := f.Must(t, "POST", "/backup-storage", f.storage(srv, nil))["id"]
	f.do(t, "succeeded", "POST", "/instances/"+id+"/backups", obj{"storage_id": st, "keep_on_host": false})
	b := f.copied(t, "ready ready false")
	one := "/backups/" + b["id"].(string)
	equal(t, "files", len(f.list(t, one+"/files?path=plugins/Demo")), 2)
	batch := f.Must(t, "POST", one+"/restore-files", obj{"paths": []string{"bukkit.yml"}, "backup_first": false, "restart": false})
	state, done := f.batch(t, batch)
	equal(t, "restore", fmt.Sprint(state, done), "succeeded[restore_files lobby succeeded]")
	step := f.Must(t, "GET", "/batches/"+batch["id"].(string), nil)["jobs"].([]any)[0].(obj)["steps"].([]any)[0].(obj)
	equal(t, "first step", step["name"], any("fetch_backup"))

	f.exec(t, `UPDATE backups SET contents = NULL`) // it was made before there was a list
	f.Fails(t, "wrong_state", "GET", one+"/files", nil)
	f.keepContents(context.Background(), b["id"].(string))
	f.Fails(t, "wrong_state", "GET", one+"/files", nil)
}
