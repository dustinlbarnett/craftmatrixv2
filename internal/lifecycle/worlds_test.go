package lifecycle

import (
	"context"
	"fmt"
	"testing"
	"time"

	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// replaceWorld stands in for M6. The world in its files is from 1.20.4.
func (f *fixture) replaceWorld(q *httpapi.Request) (out any, err error) {
	in := struct {
		InstanceID  string  `json:"instance_id"`
		ConfirmName string  `json:"confirm_name"`
		World       *string `json:"world"` // used here for the host with the files
		BackupFirst bool    `json:"backup_first"`
		Accept      bool    `json:"accept_world_upgrade"`
		Warning     int     `json:"warning_seconds"`
	}{BackupFirst: true}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(q.Context(), f.Pool, func(tx pgx.Tx) error {
		b, err := f.ReplaceWorld(q, tx, NewWorld{InstanceID: in.InstanceID, ConfirmName: in.ConfirmName, UploadID: q.ID(), HostID: *in.World, World: "w", WorldVersion: new("1.20.4"),
			BackupFirst: in.BackupFirst, WarningSeconds: in.Warning, Check: func(_ string, version *string) error {
				if !in.Accept {
					return httpapi.Conflict("world_upgrade_not_confirmed", *version)
				}
				return nil
			}})
		out = b
		return err
	})
	return out, err
}

func TestReplaceWorld(t *testing.T) {
	f := setup(t)
	host, agent := f.host(t, "one", "10.0.0.1")
	id, proxy := f.deploy(t, "lobby", f.paper, host, nil), f.deploy(t, "proxy", f.velocity, host, direct(25565))
	upload := f.Must(t, "GET", "/instances/"+id, nil)["id"].(string) // any id
	if err := f.Pool.QueryRow(context.Background(), `SELECT gen_random_uuid()::text`).Scan(&upload); err != nil {
		t.Fatal(err)
	}
	path := "/imports/" + upload + "/replace-world"
	body := func(more obj) obj {
		o := obj{"instance_id": id, "confirm_name": "lobby", "world": host, "accept_world_upgrade": true, "warning_seconds": 0}
		for k, v := range more {
			o[k] = v
		}
		return o
	}
	f.Fails(t, "confirmation_mismatch", "POST", path, body(obj{"confirm_name": "games"}))
	f.Fails(t, "unsupported_software", "POST", path, body(obj{"instance_id": proxy, "confirm_name": "proxy"}))
	f.Fails(t, "wrong_state", "POST", path, body(obj{"world": id}))
	f.Fails(t, "world_upgrade_not_confirmed", "POST", path, body(obj{"accept_world_upgrade": false}))
	outcome := func() string {
		t.Helper()
		select {
		case s := <-f.imports:
			return s
		case <-time.After(10 * time.Second):
			t.Fatal("M6 did not hear about the end")
			return ""
		}
	}
	version := func() string {
		return f.sql(t, `SELECT coalesce(minecraft_version, 'none') FROM volumes WHERE id = (SELECT volume_id FROM instances WHERE id = $1)`, id)
	}

	// The mock agent has no such upload, so the backup works and the rest does not.
	state, done := f.batch(t, f.Must(t, "POST", path, body(nil)))
	equal(t, "without the files", fmt.Sprint(state, done), "failed[backup lobby succeeded replace_world lobby failed]")
	equal(t, "M6 hears", outcome(), upload+" false")
	equal(t, "backups", f.backups(t), []string{"lobby before_world_change ready"})
	if f.list(t, "/backups")[0]["delete_after"] == nil {
		t.Error("the backup is kept for ever")
	}
	equal(t, "version", version(), "26.3")
	f.waitState(t, id, "running")

	// If the backup fails, nothing else happens.
	agent.Control(t, "fail-next", obj{"action": "backup", "code": "not_enough_disk"})
	state, done = f.batch(t, f.Must(t, "POST", path, body(nil)))
	equal(t, "no backup", fmt.Sprint(state, done), "failed[backup lobby failed replace_world lobby skipped]")
	equal(t, "M6 hears", outcome(), upload+" false")

	give := func() {
		t.Helper()
		c, err := f.client(context.Background(), host)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Call(context.Background(), "PUT", "/uploads/"+upload, obj{"content": "world", "folder_item": "world.zip"}, nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond) // until it is inspected
	}
	give()
	f.mods.mu.Lock()
	f.mods.ended = nil
	f.mods.mu.Unlock()
	batch := f.Must(t, "POST", path, body(obj{"backup_first": false}))
	f.Fails(t, "instance_busy", "POST", path, body(nil))
	state, done = f.batch(t, batch)
	equal(t, "replace", fmt.Sprint(state, done, batch["kind"], batch["label"]), "succeeded[replace_world lobby succeeded]replace_worldlobby")
	equal(t, "M6 hears", outcome(), upload+" true")
	equal(t, "version", version(), "26.3")
	f.mods.mu.Lock()
	equal(t, "M9 hears", fmt.Sprint(f.mods.ended), "[replace_world succeeded true]")
	f.mods.mu.Unlock()

	// A stopped server has not opened its new world yet.
	f.do(t, "succeeded", "POST", "/instances/"+id+"/stop", obj{"warning_seconds": 0})
	f.waitState(t, id, "stopped")
	give()
	state, _ = f.batch(t, f.Must(t, "POST", path, body(obj{"backup_first": false})))
	equal(t, "stopped", state, "succeeded")
	outcome()
	equal(t, "version", version(), "1.20.4")
	f.waitState(t, id, "stopped")

	// The Admin changes their mind during the backup.
	batch = f.Must(t, "POST", path, body(nil))
	f.Must(t, "POST", "/batches/"+batch["id"].(string)+"/cancel", nil)
	state, _ = f.batch(t, batch)
	equal(t, "canceled", state, "canceled")
	equal(t, "M6 hears", outcome(), upload+" false")
}

func TestOwnImage(t *testing.T) {
	s := &Service{Config: Config{Versions: &fakeVersions{}}}
	if _, err := s.OwnImage(context.Background(), "1.12.2"); err == nil {
		t.Error("a version without forwarding was accepted")
	}
}
