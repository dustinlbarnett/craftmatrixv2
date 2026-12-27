package lifecycle

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"craftmatrix/internal/hosts/hoststest"
	"craftmatrix/internal/mocklog"
	"craftmatrix/internal/platform/s3/s3test"
)

func (f *fixture) storage(srv *s3test.Server, more obj) obj {
	b := obj{"name": "Cloud", "provider": "backblaze", "endpoint": srv.Bucket.Endpoint, "region": srv.Bucket.Region, "bucket": srv.Bucket.Name,
		"prefix": "craft/matrix", "access_key_id": srv.Bucket.AccessKey, "secret_access_key": srv.Bucket.SecretKey}
	for k, v := range more {
		if v == nil {
			delete(b, k)
		} else {
			b[k] = v
		}
	}
	return b
}

// copied moves all copies on until the newest backup reaches a state, such as
// "ready ready true": the backup, its copy, and whether the host has the file.
func (f *fixture) copied(t *testing.T, want string) obj {
	t.Helper()
	var b obj
	got := ""
	defer func() {
		if t.Failed() {
			t.Log("last seen:", got, b)
		}
	}()
	hoststest.Eventually(t, "the backup to be "+want, func() bool {
		if err := f.moveCopies(context.Background()); err != nil {
			t.Fatal(err)
		}
		b = f.list(t, "/backups")[0]
		state := "-"
		if c, ok := b["copy"].(obj); ok {
			state = c["state"].(string)
		}
		got = fmt.Sprint(b["state"], " ", state, " ", b["on_host"])
		return got == want
	})
	return b
}

func (f *fixture) move(t *testing.T) {
	t.Helper()
	if err := f.moveCopies(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestStorage(t *testing.T) {
	f, srv := setup(t), s3test.Start(t)
	f.Fails(t, "invalid_request", "POST", "/backup-storage", f.storage(srv, obj{"secret_access_key": nil}))
	f.Fails(t, "invalid_request", "POST", "/backup-storage", f.storage(srv, obj{"endpoint": "https://s3.example.com/path"}))
	f.Fails(t, "storage_refused", "POST", "/backup-storage", f.storage(srv, obj{"secret_access_key": "wrong"}))
	st := f.Must(t, "POST", "/backup-storage", f.storage(srv, obj{"upload_limit_mbit": 50}))
	path := "/backup-storage/" + st["id"].(string)
	if len(srv.Objects()) != 0 {
		t.Error("the check left something behind")
	}
	if list := fmt.Sprint(f.list(t, "/backup-storage")); strings.Contains(list, srv.Bucket.SecretKey) || !strings.Contains(list, "upload_limit_mbit:50") {
		t.Error(list)
	}
	equal(t, "stored key is sealed", f.sql(t, `SELECT (position('secret'::bytea IN secret_key_enc) > 0)::text FROM backup_storage`), "false")
	f.Fails(t, "name_taken", "POST", "/backup-storage", f.storage(srv, nil))

	// A change keeps the key, or replaces it with one that works.
	equal(t, "renamed", f.Must(t, "PUT", path, f.storage(srv, obj{"name": "Offsite", "secret_access_key": nil}))["name"], "Offsite")
	f.Fails(t, "storage_refused", "PUT", path, f.storage(srv, obj{"secret_access_key": "wrong"}))
	f.Must(t, "PUT", path, f.storage(srv, obj{"secret_access_key": nil}))

	host, _ := f.host(t, "one", "10.0.0.1")
	id := f.deploy(t, "a1", f.paper, host, nil)
	night := f.Must(t, "POST", "/schedules", obj{"name": "Night", "action": "backup", "keep": 1, "storage_id": st["id"], "keep_on_host": false,
		"target": obj{"type": "instance", "id": id}, "cron": "0 4 * * *", "timezone": "UTC"})
	equal(t, "schedule", fmt.Sprint(night["storage_id"] == st["id"], night["keep_on_host"]), "true false")
	f.Fails(t, "in_use", "DELETE", path, nil)
	f.Must(t, "DELETE", "/schedules/"+night["id"].(string), nil)

	f.do(t, "succeeded", "POST", "/instances/"+id+"/backups", obj{"storage_id": st["id"]})
	f.copied(t, "ready ready true")
	f.do(t, "succeeded", "POST", "/instances/"+id+"/backups", obj{"storage_id": st["id"], "keep_on_host": false})
	f.copied(t, "ready ready false")
	equal(t, "copies", f.list(t, "/backup-storage")[0]["copies"], 2)
	other := srv.Bucket
	other.Name = "other"
	f.Fails(t, "storage_refused", "PUT", path, f.storage(srv, obj{"bucket": other.Name}))
	f.Fails(t, "in_use", "DELETE", path, nil)
	f.Must(t, "DELETE", path+"?abandon_copies=true", nil)
	f.move(t)
	equal(t, "only the one on the host is left", f.backups(t), []string{"a1 manual ready"})
	equal(t, "the bucket is as it was", len(srv.Objects()), 2)
}

func TestCopies(t *testing.T) {
	f, srv := setup(t), s3test.Start(t)
	host, agent := f.host(t, "one", "10.0.0.1")
	other, _ := f.host(t, "two", "10.0.0.2")
	id, far := f.deploy(t, "lobby", f.paper, host, nil), f.deploy(t, "far", f.paper, other, nil)
	st := f.Must(t, "POST", "/backup-storage", f.storage(srv, nil))["id"]
	backups := "/instances/" + id + "/backups"
	content := string(mocklog.ArchiveFile())

	// From the host to the storage, which then has the only copy.
	f.do(t, "succeeded", "POST", backups, obj{"storage_id": st, "keep_on_host": false})
	b := f.copied(t, "ready ready false")
	one := "/backups/" + b["id"].(string)
	for key, versions := range srv.Objects() {
		if !strings.HasPrefix(key, "craft/matrix/lobby/20") || !strings.HasSuffix(key, b["id"].(string)+".tar.gz") || len(versions) != 1 || versions[0] != content {
			t.Error(key, versions)
		}
	}
	equal(t, "job", f.sql(t, `SELECT state || ' ' || requester_name FROM jobs WHERE type = 'upload_backup'`), "succeeded system")
	equal(t, "no link is stored", f.sql(t, `SELECT count(*)::text FROM jobs WHERE params::text || coalesce(result::text, '') LIKE '%X-Amz%'`), "0")
	res, err := f.Client.HTTP.Get(f.API.URL + one + "/download")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(got) != content {
		t.Errorf("download: %s with %d bytes", res.Status, len(got))
	}
	f.Fails(t, "wrong_state", "POST", one+"/copy", obj{"storage_id": st})

	// A server on another host can have it too, and one on this host again.
	for target, name := range map[string]string{far: "far", id: "lobby"} {
		state, done := f.batch(t, f.Must(t, "POST", one+"/restore", obj{"instance_id": target, "confirm_name": name, "backup_first": false}))
		equal(t, "restore", fmt.Sprint(state, done), "succeeded[restore_backup "+name+" succeeded]")
		f.waitState(t, target, "running")
	}
	equal(t, "steps", f.sql(t, `SELECT min(name) FROM job_steps WHERE position = 1 AND job_id IN (SELECT id FROM jobs WHERE type = 'restore_backup')`), "fetch_backup")

	// Deleting it does not need the host.
	agent.Control(t, "offline", obj{"seconds": 6})
	f.waitHost(t, host, "offline")
	f.Must(t, "DELETE", one, nil)
	f.move(t)
	equal(t, "list", len(f.list(t, "/backups")), 0)
	equal(t, "bucket", len(srv.Objects()), 0)
	f.waitHost(t, host, "online")

	// The storage is down. What was sent goes, and later there is another try.
	srv.Fail(func(r *http.Request) int {
		if r.Method == "PUT" {
			return 403
		}
		return 0
	})
	f.do(t, "succeeded", "POST", backups, obj{"storage_id": st, "keep_on_host": false})
	hoststest.Eventually(t, "the upload to fail", func() bool {
		f.move(t)
		return f.sql(t, `SELECT copy_tries::text FROM backups`) == "1"
	})
	f.move(t)
	b = f.copied(t, "ready waiting true")
	if c := b["copy"].(obj); c["error"] == nil || c["retry_at"] == nil || srv.Uploads() != 0 {
		t.Error(c, srv.Uploads())
	}
	one = "/backups/" + b["id"].(string)
	f.exec(t, `UPDATE backups SET copy_tries = 3, copy_retry_at = now()`)
	f.copied(t, "ready failed true")
	f.move(t)
	srv.Fail(nil)
	f.move(t)
	f.copied(t, "ready failed true") // now somebody has to ask for it
	f.Must(t, "POST", one+"/copy", obj{"storage_id": st})
	f.copied(t, "ready ready true")

	// The last step fails, and only that is done again.
	srv.Fail(func(r *http.Request) int {
		if r.Method == "POST" && r.URL.Query().Has("uploadId") {
			return 503
		}
		return 0
	})
	f.do(t, "succeeded", "POST", backups, obj{"storage_id": st})
	f.copied(t, "ready finishing true")
	f.move(t)
	f.copied(t, "ready finishing true")
	srv.Fail(nil)
	f.copied(t, "ready ready true")
	equal(t, "uploads", f.sql(t, `SELECT count(*)::text FROM jobs WHERE type = 'upload_backup' AND params ->> 'backup_id' = $1`, f.list(t, "/backups")[0]["id"]), "1")

	// The host is gone for good, but not the copies.
	f.do(t, "succeeded", "POST", backups, obj{})
	f.job(t, f.Must(t, "DELETE", "/instances/"+id+"?confirm_name=lobby", nil)["job"])
	f.exec(t, `UPDATE volumes SET state = 'deleted', deleted_at = now() WHERE host_id = $1`, host)
	f.Fails(t, "host_not_empty", "DELETE", "/hosts/"+host+"?confirm_name=one", nil)
	f.Must(t, "DELETE", "/hosts/"+host+"?abandon_volumes=true&confirm_name=one", nil)
	list := f.list(t, "/backups")
	equal(t, "left", fmt.Sprint(len(list), list[0]["on_host"]), "2 false")
	one = "/backups/" + list[0]["id"].(string)
	state, done := f.batch(t, f.Must(t, "POST", one+"/restore", obj{"instance_id": far, "confirm_name": "far", "backup_first": false}))
	equal(t, "restore", fmt.Sprint(state, done), "succeeded[restore_backup far succeeded]")
}

func TestRetentionWaitsForCopies(t *testing.T) {
	f, srv := setup(t), s3test.Start(t)
	host, _ := f.host(t, "one", "10.0.0.1")
	id := f.deploy(t, "a1", f.paper, host, nil)
	st := f.Must(t, "POST", "/backup-storage", f.storage(srv, nil))["id"]
	night := f.Must(t, "POST", "/schedules", obj{"name": "Night", "action": "backup", "keep": 1, "storage_id": st, "target": obj{"type": "instance", "id": id}, "cron": "0 4 * * *", "timezone": "UTC"})
	now, _ := time.Parse(time.RFC3339, night["next_run_at"].(string))
	run := func() {
		t.Helper()
		if err := f.runSchedules(context.Background(), now.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		now = now.Add(24 * time.Hour)
		equal(t, "backup", f.job(t, obj{"id": f.list(t, "/schedules/"+night["id"].(string)+"/runs")[0]["job_id"]}), "succeeded")
		f.waitState(t, id, "running")
	}
	run()
	first := f.copied(t, "ready ready true")["id"]
	srv.Fail(func(*http.Request) int { return 403 })
	run()
	f.copied(t, "ready waiting true")
	hoststest.Eventually(t, "the try to fail", func() bool { f.move(t); return f.list(t, "/backups")[0]["copy"].(obj)["error"] != nil })
	equal(t, "without a new copy nothing goes", len(f.list(t, "/backups")), 2)
	srv.Fail(nil)
	run()
	last := f.copied(t, "ready ready true")["id"]
	if err := f.deleteDueBackups(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.move(t)
	list := f.list(t, "/backups")
	if len(list) != 1 || list[0]["id"] != last || last == first || len(srv.Objects()) != 1 {
		t.Error(len(list), list, len(srv.Objects()))
	}
}
