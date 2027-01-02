package lifecycle

import (
	"context"
	"fmt"
	"testing"
	"time"

	"craftmatrix/internal/hosts/hoststest"
	"craftmatrix/internal/mocklog"
)

// backups shows the list, newest first, such as "lobby manual ready".
func (f *fixture) backups(t *testing.T) (out []string) {
	t.Helper()
	for _, b := range f.list(t, "/backups") {
		out = append(out, fmt.Sprint(b["name"], " ", b["origin"], " ", b["state"]))
	}
	return out
}

func TestBackups(t *testing.T) {
	f := setup(t)
	host, agent := f.host(t, "one", "10.0.0.1")
	other, _ := f.host(t, "two", "10.0.0.2")
	id, second, far := f.deploy(t, "lobby", f.paper, host, nil), f.deploy(t, "games", f.paper, host, nil), f.deploy(t, "far", f.paper, other, nil)
	proxy := f.deploy(t, "proxy", f.velocity, host, direct(25565))
	path := "/instances/" + id

	job := f.Must(t, "POST", path+"/backups", obj{"note": "  before the event "})
	f.Fails(t, "instance_busy", "POST", path+"/backups", obj{})
	b := f.list(t, "/backups")[0]
	equal(t, "at once", fmt.Sprintln(b["state"], b["size_bytes"], b["note"], b["created_by"], b["instance_id"] == id, b["minecraft_version"]), "creating <nil> before the event root true 26.3\n")
	one := "/backups/" + b["id"].(string)
	f.Fails(t, "wrong_state", "DELETE", one, nil)
	equal(t, "backup", f.job(t, job), "succeeded")
	b = f.list(t, "/backups")[0]
	equal(t, "ready", fmt.Sprint(b["state"], b["size_bytes"], b["delete_after"]), fmt.Sprintf("ready%d <nil>", len(mocklog.ArchiveFile())))

	// The host may still have a part of one that failed.
	agent.Control(t, "fail-next", obj{"action": "backup", "code": "not_enough_disk"})
	f.do(t, "failed not_enough_disk", "POST", path+"/backups", obj{})
	equal(t, "after a failure", f.backups(t), []string{"lobby manual deleting", "lobby manual ready"})
	ctx := context.Background()
	if err := f.deleteDueBackups(ctx); err != nil {
		t.Fatal(err)
	}
	equal(t, "list", f.backups(t), []string{"lobby manual ready"})

	restore := func(target, name string, more obj) obj {
		o := obj{"instance_id": target, "confirm_name": name, "warning_seconds": 0}
		for k, v := range more {
			o[k] = v
		}
		return o
	}
	f.Fails(t, "confirmation_mismatch", "POST", one+"/restore", restore(id, "games", nil))
	f.Fails(t, "unsupported_software", "POST", one+"/restore", restore(proxy, "proxy", nil))
	f.exec(t, `UPDATE backups SET minecraft_version = '26.4'`)
	f.Fails(t, "world_downgrade", "POST", one+"/restore", restore(id, "lobby", nil))
	f.exec(t, `UPDATE backups SET minecraft_version = '1.21.4'`)
	f.Fails(t, "world_upgrade_not_confirmed", "POST", one+"/restore", restore(id, "lobby", nil))

	batch := f.Must(t, "POST", one+"/restore", restore(id, "lobby", obj{"accept_world_upgrade": true}))
	f.Fails(t, "instance_busy", "POST", path+"/stop", obj{})
	f.Fails(t, "in_use", "DELETE", one, nil)
	state, done := f.batch(t, batch)
	equal(t, "restore", fmt.Sprint(state, done, batch["kind"], batch["label"]), "succeeded[backup lobby succeeded restore_backup lobby succeeded]restore_backuplobby")
	equal(t, "list", f.backups(t), []string{"lobby before_restore ready", "lobby manual ready"})
	after, _ := time.Parse(time.RFC3339, f.list(t, "/backups")[0]["delete_after"].(string))
	if d := time.Until(after); d < 167*time.Hour || d > 169*time.Hour {
		t.Error("kept for", d)
	}
	f.waitState(t, id, "running")

	// Nothing is replaced if the backup before it fails.
	agent.Control(t, "fail-next", obj{"action": "backup", "code": "command_failed"})
	upgrade := obj{"accept_world_upgrade": true}
	state, done = f.batch(t, f.Must(t, "POST", one+"/restore", restore(id, "lobby", upgrade)))
	equal(t, "restore", fmt.Sprint(state, done), "failed[backup lobby failed restore_backup lobby skipped]")
	upgrade["backup_first"] = false
	agent.Control(t, "fail-next", obj{"action": "restore_backup", "code": "config_rolled_back"})
	state, done = f.batch(t, f.Must(t, "POST", one+"/restore", restore(second, "games", upgrade)))
	equal(t, "restore", fmt.Sprint(state, done), "failed[restore_backup games failed]")
	equal(t, "the host's answer", f.Must(t, "GET", "/hosts/"+host, nil)["status"], any("online"))
	f.waitState(t, second, "running")
	state, done = f.batch(t, f.Must(t, "POST", one+"/restore", restore(second, "games", upgrade)))
	equal(t, "restore", fmt.Sprint(state, done), "succeeded[restore_backup games succeeded]")

	// A server on another host gets the file through the control plane.
	batch = f.Must(t, "POST", one+"/restore", restore(far, "far", obj{"accept_world_upgrade": true, "backup_first": false}))
	state, done = f.batch(t, batch)
	equal(t, "restore elsewhere", fmt.Sprint(state, done), "succeeded[restore_backup far succeeded]")
	steps := f.Must(t, "GET", "/batches/"+batch["id"].(string), nil)["jobs"].([]any)[0].(obj)["steps"].([]any)
	equal(t, "first step", fmt.Sprint(steps[0].(obj)["name"], " ", steps[0].(obj)["state"]), "get_files succeeded")

	// The time of the one before the restore is over.
	f.exec(t, `UPDATE backups SET delete_after = now() WHERE delete_after IS NOT NULL`)
	if err := f.deleteDueBackups(ctx); err != nil {
		t.Fatal(err)
	}
	equal(t, "list", f.backups(t), []string{"lobby manual ready"})

	// A backup outlives its server, and a file on an absent host goes later.
	f.waitState(t, id, "running")
	equal(t, "remove", f.job(t, f.Must(t, "DELETE", path+"?confirm_name=lobby", nil)["job"]), "succeeded")
	res, err := f.Client.HTTP.Get(f.API.URL + one + "/download")
	if err != nil || res.StatusCode != 200 || res.Header.Get("Content-Disposition") == "" {
		t.Fatal(res, err)
	}
	res.Body.Close()
	equal(t, "audit", f.sql(t, `SELECT target_name FROM audit_events WHERE action = 'downloadBackup'`), "lobby")
	agent.Stop()
	f.waitHost(t, host, "offline")
	f.Fails(t, "host_offline", "POST", one+"/restore", restore(far, "far", obj{"accept_world_upgrade": true}))
	f.Fails(t, "host_offline", "GET", one+"/download", nil)
	f.Must(t, "DELETE", one, nil)
	equal(t, "list", f.backups(t), []string{"lobby manual deleting"})
}

func TestScheduledBackups(t *testing.T) {
	f := setup(t)
	host, agent := f.host(t, "one", "10.0.0.1")
	a, b := f.deploy(t, "a1", f.paper, host, nil), f.deploy(t, "b1", f.paper, host, nil)
	f.do(t, "succeeded", "POST", "/instances/"+b+"/stop", obj{})
	f.waitState(t, b, "stopped")
	group := f.Must(t, "POST", "/groups", obj{"name": "All", "instance_ids": []string{a, b}})["id"]
	body := obj{"name": "Night", "action": "backup", "target": obj{"type": "group", "id": group}, "cron": "0 4 * * *", "timezone": "America/Chicago"}
	f.Fails(t, "invalid_request", "POST", "/schedules", body)
	body["keep"] = 2
	night := f.Must(t, "POST", "/schedules", body)
	path := "/schedules/" + night["id"].(string)
	equal(t, "schedule", fmt.Sprint(night["action"], night["keep"]), "backup2")
	now, _ := time.Parse(time.RFC3339, night["next_run_at"].(string))
	run := func(want string) {
		t.Helper()
		if err := f.runSchedules(context.Background(), now.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		now = now.Add(24 * time.Hour)
		r := f.list(t, path+"/runs")[0]
		if r["batch_id"] == nil {
			t.Fatal(r)
		}
		state, done := f.batch(t, obj{"id": r["batch_id"]})
		equal(t, "run", fmt.Sprint(state, done), want)
		if err := f.deleteDueBackups(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	all := "succeeded[backup a1 succeeded backup b1 succeeded]"
	run(all)
	run(all)
	agent.Control(t, "fail-next", obj{"action": "backup", "code": "command_failed"})
	run("failed[backup a1 failed backup b1 succeeded]")
	count := `SELECT string_agg(name || ' ' || n, ' ' ORDER BY name) FROM (SELECT name, count(*) AS n FROM backups GROUP BY name) x`
	equal(t, "kept", f.sql(t, count), "a1 2 b1 2")
	run(all)
	equal(t, "kept", f.sql(t, count), "a1 2 b1 2")
	equal(t, "audit", f.sql(t, `SELECT DISTINCT action || ' ' || target_name FROM audit_events WHERE actor_type = 'schedule'`), "createBackup All")

	// The backups stay when the schedule stops to make new ones.
	body["name"], body["action"] = "Restart", "restart"
	equal(t, "keep", f.Must(t, "PUT", path, body)["keep"], nil)
	f.Must(t, "DELETE", path, nil)
	equal(t, "kept", f.sql(t, count), "a1 2 b1 2")

	body = obj{"name": "One", "action": "backup", "keep": 1, "target": obj{"type": "instance", "id": a}, "cron": "0 5 * * *", "timezone": "UTC"}
	one := f.Must(t, "POST", "/schedules", body)
	due, _ := time.Parse(time.RFC3339, one["next_run_at"].(string))
	if err := f.runSchedules(context.Background(), due.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	equal(t, "one", f.job(t, obj{"id": f.list(t, "/schedules/"+one["id"].(string)+"/runs")[0]["job_id"]}), "succeeded")
	equal(t, "kept", f.sql(t, count), "a1 3 b1 2")

	// A host with nothing but backups is not forgotten by accident.
	for id, name := range map[string]string{a: "a1", b: "b1"} {
		hoststest.Eventually(t, "the server to be free", func() bool { return f.get(t, id)["active_job_id"] == nil })
		f.job(t, f.Must(t, "DELETE", "/instances/"+id+"?confirm_name="+name, nil)["job"])
	}
	f.exec(t, `UPDATE volumes SET state = 'deleted', deleted_at = now()`)
	f.Fails(t, "host_not_empty", "DELETE", "/hosts/"+host+"?confirm_name=one", nil)
	f.Must(t, "DELETE", "/hosts/"+host+"?abandon_volumes=true&confirm_name=one", nil)
	equal(t, "backups", len(f.list(t, "/backups")), 0)
}
