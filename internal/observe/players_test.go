package observe

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"craftmatrix/internal/observe/logstore"
)

// log adds lines at times after start, each written as "seconds text".
func (a *stub) log(t *testing.T, start time.Time, lines ...string) {
	t.Helper()
	for _, x := range lines {
		after, text, _ := strings.Cut(x, " ")
		d, err := time.ParseDuration(after)
		if err != nil {
			t.Fatal(err)
		}
		if err := a.logs.Set(server).Append([]logstore.Line{{Time: start.Add(d), Stream: logstore.Stdout, Text: text}}, nil); err != nil {
			t.Fatal(err)
		}
	}
}

// visits returns all visits as "name from-to", with times after start. The
// oldest is first.
func (f *fixture) visits(t *testing.T, start time.Time, query string) string {
	t.Helper()
	var out []string
	for _, x := range f.Must(t, "GET", "/instances/"+server+"/player-visits"+query, nil)["items"].([]any) {
		v := x.(map[string]any)
		at := func(key string) string {
			if v[key] == nil {
				return ""
			}
			when, err := time.Parse(time.RFC3339, v[key].(string))
			if err != nil {
				t.Fatal(err)
			}
			return when.Sub(start).Round(time.Second).String()
		}
		out = append([]string{fmt.Sprintf("%s %s-%s", v["name"], at("joined_at"), at("left_at"))}, out...)
	}
	return strings.Join(out, ", ")
}

func (f *fixture) setState(t *testing.T, state string) {
	exec(t, f.Pool, `UPDATE instances SET observed_state = $2 WHERE id = $1`, server, state)
}

func want(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s:\n got %s\nwant %s", what, got, want)
	}
}

func TestPlayerHistory(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	path := "/instances/" + server
	// The server is older than the control plane's knowledge of its players.
	exec(t, f.Pool, `UPDATE instances SET created_at = now() - interval '10 days', observed_state = 'running'`)
	if h := f.Must(t, "GET", path+"/player-history", nil); h["since"] != nil || len(h["items"].([]any)) != 0 {
		t.Errorf("got %v", h)
	}
	f.sync(ctx, host) // no log yet

	start := time.Now().Add(-5 * 24 * time.Hour).Truncate(time.Second)
	f.agent.log(t, start,
		"0s [03:19:50 INFO]: Starting minecraft server version 1.21.8",
		"10s [03:19:58 INFO]: Steve joined the game",
		"10s [03:19:58 INFO]: Steve[/127.0.0.1:58860] logged in with entity id 35 at ([world]-2.5, -60.0, 9.5)",
		"11s [03:19:58 INFO]: [Not Secure] <Steve> Mallory[/1.2.3.4:5] logged in with entity id 9 at (",
		"12s [03:19:58 INFO]: <Steve> [x]: Mallory[/1.2.3.4:5] logged in with entity id 9 at (",
		"13s [03:20:00 INFO]: * Steve lost connection: haha",
		"14s [03:20:00 INFO]: /1.2.3.4:5 lost connection: Disconnected",
		"20s [03:20:02] [Server thread/INFO] [minecraft/PlayerList]: .Pocket_Sam[/[0:0:0:0:0:0:0:1]:5] logged in with entity id 42 at (-5.5, -60.0, -3.5)",
		"60s [03:20:10 INFO]: Steve lost connection: Disconnected",
		"100s [03:20:14 INFO]: Stopping server",
		"101s [03:20:14 INFO]: .Pocket_Sam lost connection: Server closed",
		// Killed, and started again hours later.
		"200s [03:20:14 INFO]: Starting minecraft server version 1.21.8",
		"210s [03:20:14 INFO]: Alex[IP hidden] logged in with entity id 42 at (-5.5, -60.0, -3.5)",
		"220s [03:20:14 INFO]: Done saving",
		"5h Starting org.bukkit.craftbukkit.Main",
		"5h10s [03:20:14 INFO]: Starting minecraft server version 1.21.8",
		// Another day, and a login from a second place.
		"49h [03:20:14 INFO]: Steve[/127.0.0.1:1] logged in with entity id 1 at (0.0, 0.0, 0.0)",
		"50h [03:20:14 INFO]: Steve[/127.0.0.2:1] logged in with entity id 2 at (0.0, 0.0, 0.0)",
	)
	f.sync(ctx, host)
	f.sync(ctx, host) // reading again changes nothing
	const before = "Steve 10s-1m0s, .Pocket_Sam 20s-1m40s, Alex 3m30s-3m40s, Steve 49h0m0s-50h0m0s"
	want(t, "visits", f.visits(t, start, ""), before+", Steve 50h0m0s-")

	// A player goes on to play while the log is silent.
	h := f.Must(t, "GET", path+"/player-history", nil)["items"].([]any)
	first := h[0].(map[string]any)
	if first["name"] != "Steve" || first["online"] != true || first["visits"] != 3.0 || first["seconds_played"].(float64) < 70*3600 || len(h) != 3 {
		t.Errorf("got %v", h)
	}
	last, _ := time.Parse(time.RFC3339, first["last_seen_at"].(string))
	if time.Since(last) > time.Minute {
		t.Errorf("last seen %v", last)
	}
	// Without the host, nobody knows whether they still play.
	f.setState(t, "unknown")
	if x := f.Must(t, "GET", path+"/player-history?q=STE", nil)["items"].([]any); len(x) != 1 || x[0].(map[string]any)["online"] != false {
		t.Errorf("got %v", x)
	}
	f.setState(t, "running")

	// Lines that arrive late still count.
	f.agent.log(t, start, "51h [03:20:14 INFO]: Alex[/127.0.0.2:1] logged in with entity id 3 at (0.0, 0.0, 0.0)")
	f.sync(ctx, host)
	want(t, "late lines", f.visits(t, start, ""), before+", Steve 50h0m0s-, Alex 51h0m0s-")
	// The server crashed without a word.
	f.agent.log(t, start, "52h [03:20:14 INFO]: Alex lost connection: Timed out", "53h [03:20:14 ERROR]: Out of memory")
	f.setState(t, "crashed")
	f.sync(ctx, host)
	all := before + ", Steve 50h0m0s-53h0m0s, Alex 51h0m0s-52h0m0s"
	want(t, "after a crash", f.visits(t, start, ""), all)

	// Filters and pages.
	from := func(d time.Duration) string { return url.QueryEscape(start.Add(d).Format(time.RFC3339)) }
	want(t, "one player", f.visits(t, start, "?name=.Pocket_Sam"), ".Pocket_Sam 20s-1m40s")
	want(t, "a time", f.visits(t, start, "?from="+from(30*time.Second)+"&to="+from(40*time.Second)), "Steve 10s-1m0s, .Pocket_Sam 20s-1m40s")
	var pages []string
	for next := ""; ; {
		p := f.Must(t, "GET", path+"/player-visits?limit=1"+next, nil)
		pages = append([]string{p["items"].([]any)[0].(map[string]any)["name"].(string)}, pages...)
		if p["next_cursor"] == nil {
			break
		}
		next = "&cursor=" + p["next_cursor"].(string)
	}
	want(t, "pages of visits", strings.Join(pages, " "), "Steve .Pocket_Sam Alex Steve Steve Alex")
	players := func(query string) string {
		var out []string
		for next := ""; ; {
			p := f.Must(t, "GET", path+"/player-history?limit=2"+query+next, nil)
			for _, x := range p["items"].([]any) {
				out = append(out, fmt.Sprint(x.(map[string]any)["name"], x.(map[string]any)["visits"], x.(map[string]any)["seconds_played"]))
			}
			if p["next_cursor"] == nil {
				return strings.Join(out, " ")
			}
			next = "&cursor=" + p["next_cursor"].(string)
		}
	}
	want(t, "last seen", players(""), "Steve3 14450 Alex2 3610 .Pocket_Sam1 80")
	want(t, "most played", players("&sort=time_played&from="+from(51*time.Hour+30*time.Minute)), "Steve1 5400 Alex1 1800")
	f.Fails(t, "invalid_request", "GET", path+"/player-history?cursor=x", nil)

	// Lines that were lost say nothing about who left meanwhile.
	f.setState(t, "running")
	f.agent.log(t, start, "60h [03:20:14 INFO]: Alex[/127.0.0.2:1] logged in with entity id 3 at (0.0, 0.0, 0.0)")
	f.sync(ctx, host)
	to := start.Add(70 * time.Hour)
	f.agent.logs.Set(server).AddGap(logstore.Gap{From: start.Add(61 * time.Hour), To: &to, Reason: logstore.AgentStopped})
	f.agent.log(t, start, "70h [03:20:14 INFO]: Steve[/127.0.0.2:1] logged in with entity id 3 at (0.0, 0.0, 0.0)")
	f.sync(ctx, host)
	want(t, "after a gap", f.visits(t, start, ""), all+", Alex 60h0m0s-61h0m0s, Steve 70h0m0s-")

	operator := serve(t, f.Pool, f.Service, "operator")
	operator.Must(t, "GET", path+"/player-history", nil)
	viewer := serve(t, f.Pool, f.Service, "viewer")
	viewer.Fails(t, "forbidden", "GET", path+"/player-history", nil)
	viewer.Fails(t, "forbidden", "GET", path+"/player-visits", nil)

	// The history ends with the server.
	exec(t, f.Pool, `UPDATE instances SET removed_at = now(), observed_state = 'removed', volume_id = NULL WHERE id = $1`, server)
	f.Fails(t, "not_found", "GET", path+"/player-history", nil)
	if err := f.clean(ctx); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := f.Pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM player_visits) + (SELECT count(*) FROM player_history_reads)`).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d rows are left, %v", left, err)
	}
}

func TestPlayerHistoryOfBedrock(t *testing.T) {
	f := setup(t)
	exec(t, f.Pool, `UPDATE instances SET created_at = now() - interval '1 day', software = 'bedrock', observed_state = 'running'`)
	start := time.Now().Add(-10 * time.Hour).Truncate(time.Second)
	f.agent.log(t, start,
		"0s NO LOG FILE! - [2027-01-02 12:00:00:000 INFO] Starting Server",
		"10s [2027-01-02 12:00:10:000 INFO] Player connected: Two Words, xuid: 2535400000000001",
		"12s [2027-01-02 12:00:10:000 INFO] Player Spawned: Two Words xuid: 2535400000000001, pfid: 1",
		"20s [2027-01-02 12:00:20:000 INFO] Player connected: Steve, xuid: 2535400000000002, pfid: 1",
		"30s [2027-01-02 12:00:30:000 INFO] Player disconnected: Two Words, xuid: 2535400000000001, pfid: 1",
		"40s [2027-01-02 12:00:40:000 INFO] Server stop requested.",
	)
	f.sync(context.Background(), host)
	want(t, "visits", f.visits(t, start, ""), "Two Words 10s-30s, Steve 20s-40s")
}
