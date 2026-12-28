package lifecycle

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"craftmatrix/internal/hosts/hoststest"
	"craftmatrix/internal/jobs"

	"github.com/jackc/pgx/v5"
)

func share(changes ...string) obj {
	list := []obj{}
	for _, c := range changes {
		action, name, _ := strings.Cut(c, " ")
		name, reason, _ := strings.Cut(name, " ")
		x := obj{"action": action, "name": name}
		if reason != "" {
			x["reason"] = reason
		}
		list = append(list, x)
	}
	return obj{"changes": list}
}

// synced keeps bringing servers up to date until their states are as wanted,
// such as "games synced, lobby waiting".
func (f *fixture) synced(t *testing.T, want string) obj {
	t.Helper()
	var out obj
	got := ""
	defer func() {
		if t.Failed() {
			t.Log("last seen:", got)
		}
	}()
	hoststest.Eventually(t, "the servers to be "+want, func() bool {
		if err := f.syncPlayers(context.Background()); err != nil {
			t.Fatal(err)
		}
		out = f.Must(t, "GET", "/shared-players", nil)
		list := []string{}
		for _, x := range out["servers"].([]any) {
			list = append(list, fmt.Sprint(x.(obj)["name"], " ", x.(obj)["state"]))
		}
		got = strings.Join(list, ", ")
		return got == want
	})
	return out
}

// lists returns the whitelist and the bans in a server's own files.
func (f *fixture) lists(t *testing.T, id string) string {
	t.Helper()
	p, bans := f.Must(t, "GET", "/instances/"+id+"/players", nil), []string{}
	for _, b := range p["bans"].([]any) {
		bans = append(bans, fmt.Sprint(b.(obj)["name"], ":", b.(obj)["reason"]))
	}
	return fmt.Sprint(p["whitelist"], bans)
}

// onServer changes a server's files without the API, like an operator who
// types a command in the game.
func (f *fixture) onServer(t *testing.T, host, id string, c playerChange) {
	t.Helper()
	var j jobs.Job
	err := pgx.BeginFunc(t.Context(), f.Pool, func(tx pgx.Tx) (err error) {
		j, err = f.Runner.Start(t.Context(), tx, jobs.NewJob{Type: "manage_players", HostID: host, InstanceID: id, Params: params{Changes: []playerChange{c}}}, jobs.BySystem())
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "command", f.job(t, obj{"id": j.ID}), "succeeded")
}

func TestSharedPlayers(t *testing.T) {
	f := setup(t)
	host, agent := f.host(t, "one", "10.0.0.1")
	other, _ := f.host(t, "two", "10.0.0.2")
	lobby, games := f.deploy(t, "lobby", f.paper, host, nil), f.deploy(t, "games", f.paper, other, nil)
	f.deploy(t, "proxy", f.velocity, host, direct(25565)) // has no lists
	f.synced(t, "games synced, lobby synced")
	f.onServer(t, host, lobby, playerChange{Action: "ban", Name: "Local"})

	// Everything reaches both hosts. A name counts once, however it is written.
	f.Fails(t, "invalid_request", "POST", "/shared-players", share("operator_add Alex"))
	f.Must(t, "POST", "/shared-players", share("ban Griefer  Lava ", "whitelist_add Alex", "whitelist_add alex", "unban Nobody"))
	out := f.synced(t, "games synced, lobby synced")
	equal(t, "shared", fmt.Sprintln(len(out["whitelist"].([]any)), out["bans"].([]any)[0].(obj)["reason"], out["bans"].([]any)[0].(obj)["added_by"]), "1 Lava root\n")
	equal(t, "lobby", f.lists(t, lobby), "[Alex] [Local:<nil> Griefer:Lava]")
	equal(t, "games", f.lists(t, games), "[Alex] [Griefer:Lava]")
	equal(t, "audit", f.sql(t, `SELECT jsonb_array_length(details -> 'changes')::text FROM audit_events WHERE action = 'changeSharedPlayers'`), "2")
	jobsBefore := f.sql(t, `SELECT count(*)::text FROM jobs`)
	f.Must(t, "POST", "/shared-players", share("ban griefer", "unban Local"))
	f.synced(t, "games synced, lobby synced")
	equal(t, "no needless jobs", f.sql(t, `SELECT count(*)::text FROM jobs`), jobsBefore)

	// A new reason reaches the servers, and a ban without one keeps the last.
	f.Must(t, "POST", "/shared-players", share("ban Griefer Tnt"))
	f.synced(t, "games synced, lobby synced")
	equal(t, "lobby", f.lists(t, lobby), "[Alex] [Local:<nil> Griefer:Tnt]")
	equal(t, "games", f.lists(t, games), "[Alex] [Griefer:Tnt]")
	f.Must(t, "POST", "/shared-players", share("ban Griefer Lava"))
	f.synced(t, "games synced, lobby synced")

	// One server cannot leave the shared list, but keeps entries of its own.
	f.Fails(t, "wrong_state", "POST", "/instances/"+lobby+"/players", share("unban GRIEFER"))
	f.Fails(t, "wrong_state", "POST", "/instances/"+lobby+"/players", share("whitelist_remove Alex"))

	// A server that is stopped follows once it runs. An unban in the game lasts
	// until the next start.
	f.do(t, "succeeded", "POST", "/instances/"+games+"/stop", obj{"warning_seconds": 0})
	f.waitState(t, games, "stopped")
	f.Must(t, "POST", "/shared-players", share("ban Second", "unban Griefer", "whitelist_remove Alex"))
	f.synced(t, "games waiting, lobby synced")
	equal(t, "lobby", f.lists(t, lobby), "[] [Local:<nil> Second:<nil>]")
	equal(t, "games", f.lists(t, games), "[Alex] [Griefer:Lava]")
	f.do(t, "succeeded", "POST", "/instances/"+games+"/start", nil)
	f.synced(t, "games synced, lobby synced")
	equal(t, "games", f.lists(t, games), "[] [Second:<nil>]")
	f.onServer(t, host, lobby, playerChange{Action: "unban", Name: "Second"})
	f.synced(t, "games synced, lobby synced")
	equal(t, "lobby", f.lists(t, lobby), "[] [Local:<nil>]")

	// What was removed from the shared list can be banned on one server, and
	// a restart leaves that alone.
	f.onServer(t, host, lobby, playerChange{Action: "ban", Name: "Griefer"})
	f.do(t, "succeeded", "POST", "/instances/"+lobby+"/restart", obj{"warning_seconds": 0})
	f.synced(t, "games synced, lobby synced")
	equal(t, "lobby", f.lists(t, lobby), "[] [Local:<nil> Griefer:<nil> Second:<nil>]")

	// A new server gets the entries, and old removals do not touch it.
	third := f.deploy(t, "third", f.paper, host, obj{"initial_whitelist": []string{"Alex"}})
	f.synced(t, "games synced, lobby synced, third synced")
	equal(t, "third", f.lists(t, third), "[Alex] [Second:<nil>]")

	// A problem is shown, and tried again later. Others are not held up.
	agent.Control(t, "fail-next", obj{"action": "manage_players", "code": "command_failed"})
	f.Must(t, "POST", "/shared-players", share("ban Third"))
	// The next job is that of the lobby.
	f.exec(t, `UPDATE shared_player_syncs SET checked = true WHERE volume_id <> (SELECT volume_id FROM instances WHERE id = $1)`, lobby)
	out = f.synced(t, "games synced, lobby failed, third synced")
	if p, _ := out["servers"].([]any)[1].(obj)["problem"].(string); p == "" {
		t.Error("no problem is given")
	}
	equal(t, "next try", f.sql(t, `SELECT (retry_at BETWEEN now() AND now() + interval '1 minute')::text FROM shared_player_syncs WHERE retry_at IS NOT NULL`), "true")
	f.exec(t, `UPDATE shared_player_syncs SET retry_at = now() WHERE retry_at IS NOT NULL`)
	f.synced(t, "games synced, lobby synced, third synced")
	equal(t, "lobby", f.lists(t, lobby), "[] [Local:<nil> Griefer:<nil> Second:<nil> Third:<nil>]")
}

func TestSharedPlayersAfterRestore(t *testing.T) {
	f := setup(t)
	host, _ := f.host(t, "one", "10.0.0.1")
	id := f.deploy(t, "lobby", f.paper, host, nil)
	f.Must(t, "POST", "/shared-players", share("ban Early", "ban Late"))
	f.Must(t, "POST", "/shared-players", share("unban Early"))
	f.synced(t, "lobby synced")
	equal(t, "backup", f.job(t, f.Must(t, "POST", "/instances/"+id+"/backups", obj{})), "succeeded")
	backup := f.list(t, "/backups")[0]["id"].(string)
	f.Must(t, "POST", "/shared-players", share("unban Late"))
	f.synced(t, "lobby synced")
	f.waitState(t, id, "running")
	state, done := f.batch(t, f.Must(t, "POST", "/backups/"+backup+"/restore", obj{"instance_id": id, "confirm_name": "lobby", "backup_first": false}))
	equal(t, "restore", state, "succeeded")
	if t.Failed() {
		t.Fatal(done)
	}
	// The files are as old as the backup, so both names are as they were then.
	f.onServer(t, host, id, playerChange{Action: "ban", Name: "Late"})
	f.onServer(t, host, id, playerChange{Action: "ban", Name: "Early"})
	f.synced(t, "lobby synced")
	equal(t, "lobby", f.lists(t, id), "[] [Early:<nil>]")
}

func TestManySharedPlayers(t *testing.T) {
	f := setup(t)
	host, _ := f.host(t, "one", "10.0.0.1")
	id := f.deploy(t, "lobby", f.paper, host, nil)
	names := []string{}
	for i := range 250 {
		names = append(names, fmt.Sprint("ban Player", i))
	}
	f.Must(t, "POST", "/shared-players", share(names...))
	f.synced(t, "lobby synced")
	equal(t, "bans", len(f.Must(t, "GET", "/instances/"+id+"/players", nil)["bans"].([]any)), 250)
	equal(t, "jobs", f.sql(t, `SELECT count(*)::text FROM jobs WHERE type = 'manage_players'`), "3")
}
