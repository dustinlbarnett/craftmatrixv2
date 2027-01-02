package alerts

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"craftmatrix/internal/platform/apitest"
	"craftmatrix/internal/platform/db/dbtest"
	"craftmatrix/internal/platform/events"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/platform/secrets"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	hostA  = "00000000-0000-4000-8000-0000000000a1"
	lobby  = "00000000-0000-4000-8000-000000000001"
	games  = "00000000-0000-4000-8000-000000000002"
	hook   = "https://discord.com/api/webhooks/123/secret-token"
	pushed = "https://fcm.googleapis.com/fcm/send/abc"
)

// outside stands in for Discord and the push services.
type outside struct {
	mu     sync.Mutex
	status int
	header http.Header
	got    []*http.Request
	bodies [][]byte
}

func (o *outside) RoundTrip(r *http.Request) (*http.Response, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	b, _ := io.ReadAll(r.Body)
	o.got, o.bodies = append(o.got, r), append(o.bodies, b)
	return &http.Response{StatusCode: o.status, Header: o.header, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
}

// titles returns what Discord was told, and forgets it.
func (o *outside) titles(t *testing.T) (out []string) {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, b := range o.bodies {
		var m struct{ Embeds []struct{ Title string } }
		if err := json.Unmarshal(b, &m); err != nil || len(m.Embeds) != 1 {
			t.Fatalf("%s: %v", b, err)
		}
		out = append(out, m.Embeds[0].Title)
	}
	o.got, o.bodies = nil, nil
	return out
}

type fixture struct {
	*Service
	out  *outside
	now  time.Time
	pool *pgxpool.Pool
}

func setup(t *testing.T) *fixture {
	t.Helper()
	t.Parallel()
	pool := dbtest.New(t)
	box, err := secrets.NewBox(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{out: &outside{status: 200}, now: time.Now(), pool: pool}
	cfg := Config{Pool: pool, Box: box, Hub: events.NewHub(), ConsoleURL: "https://panel.example/", HTTP: &http.Client{Transport: f.out}}
	if f.Service, err = New(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `INSERT INTO hosts (id, name, agent_address, status, network_mode, last_seen_at, cpu_count, memory_total_mb, disk_total_mb, disk_free_mb) VALUES ($1, 'host-a', 'x', 'online', 'shared', now(), 4, 10000, 100000, 50000)`, hostA)
	f.exec(t, `WITH image AS (INSERT INTO approved_images (kind, reference) VALUES ('server', 'x') RETURNING id)
		INSERT INTO templates (id, name, kind, software, image_id, minecraft_version, memory_mb) SELECT $1, 't', 'server', 'paper', id, '1.21.4', 2048 FROM image`, hostA)
	for id, name := range map[string]string{lobby: "lobby", games: "games"} {
		f.exec(t, `INSERT INTO volumes (id, host_id, engine_name, label) VALUES ($1, $2, $3, $3)`, id, hostA, name)
		f.exec(t, `INSERT INTO instances (id, host_id, template_id, volume_id, name, kind, software, image_reference, source, eula_accepted_at, observed_state)
			VALUES ($1, $2, $2, $1, $3, 'server', 'paper', 'x', 'new', now(), 'running')`, id, hostA, name)
	}
	f.exec(t, `SELECT create_metric_partition((now() AT TIME ZONE 'UTC')::date - 1), create_metric_partition((now() AT TIME ZONE 'UTC')::date)`)
	return f
}

func (f *fixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := f.pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) as(t *testing.T, role string) *apitest.Client {
	t.Helper()
	var id string
	if err := f.pool.QueryRow(t.Context(), `INSERT INTO users (username, password_hash, role) VALUES ($1, 'x', $1) RETURNING id`, role).Scan(&id); err != nil {
		t.Fatal(err)
	}
	srv, err := httpapi.New(httpapi.Config{Auth: apitest.Auth{User: httpapi.User{ID: id, Name: role, Role: role}}})
	if err != nil {
		t.Fatal(err)
	}
	srv.Handle(f.Handlers())
	h, err := srv.Build()
	if err != nil {
		t.Fatal(err)
	}
	return apitest.Serve(t, h).Client()
}

// after looks at everything once more, some time later, and sends the news.
func (f *fixture) after(t *testing.T, d time.Duration, want ...string) {
	t.Helper()
	f.now = f.now.Add(d)
	if err := f.watch(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	for {
		if more, err := f.sendDue(t.Context()); err != nil {
			t.Fatal(err)
		} else if !more {
			break
		}
	}
	if got := f.out.titles(t); !slices.Equal(got, want) {
		t.Errorf("told %q, want %q", got, want)
	}
}

func (f *fixture) state(t *testing.T, id, state string) {
	t.Helper()
	f.exec(t, `UPDATE instances SET observed_state = $2 WHERE id = $1`, id, state)
}

func (f *fixture) discord(t *testing.T, c *apitest.Client, categories ...string) string {
	t.Helper()
	id := c.Must(t, "POST", "/discord-channels", map[string]any{"name": "ops", "webhook_url": hook, "categories": categories})["id"].(string)
	f.out.titles(t)
	return id
}

func TestServersThatGoDown(t *testing.T) {
	f := setup(t)
	f.discord(t, f.as(t, "admin"), "offline")
	f.after(t, 0)

	f.state(t, lobby, "crashed")
	f.after(t, 0, "lobby has crashed")
	f.state(t, lobby, "running")
	f.after(t, time.Minute)
	f.state(t, lobby, "crashed") // a loop stays one alert
	f.after(t, time.Minute)
	f.state(t, lobby, "running")
	f.after(t, time.Minute)
	f.after(t, 2*time.Minute, "lobby is running again")

	f.state(t, lobby, "unhealthy")
	f.after(t, 0)
	f.state(t, lobby, "running")
	f.after(t, time.Hour)

	// A person stops it, so nothing is wrong. Someone in the game does, which is news.
	f.exec(t, `UPDATE instances SET desired_state = 'stopped'`)
	f.state(t, lobby, "stopped")
	f.after(t, 0)
	f.after(t, time.Hour)
	f.exec(t, `UPDATE instances SET desired_state = 'running'`)
	f.after(t, 0)
	f.after(t, 2*time.Minute, "lobby has stopped")
	f.exec(t, `UPDATE instances SET desired_state = 'stopped' WHERE id = $1`, lobby)
	f.after(t, 0)

	// Both restart with their host, which is one message.
	f.exec(t, `UPDATE instances SET desired_state = 'running'`)
	f.state(t, lobby, "starting")
	f.state(t, games, "starting")
	f.after(t, 0)
	f.now = f.now.Add(time.Minute)
	if err := f.watch(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.sendDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := f.out.titles(t); len(got) != 1 || !strings.HasSuffix(got[0], " restarted by itself, and 1 more") {
		t.Errorf("told %q", got)
	}
}

func TestJobsAndOfflineHostsHoldServerAlerts(t *testing.T) {
	f := setup(t)
	f.discord(t, f.as(t, "admin"), "offline")
	f.exec(t, `INSERT INTO jobs (type, host_id, instance_id, state, requester_name) VALUES ('restart', $1, $2, 'running', 'x')`, hostA, lobby)
	f.state(t, lobby, "crashed")
	f.after(t, 0)
	f.after(t, time.Hour)
	f.exec(t, `UPDATE jobs SET state = 'succeeded', finished_at = now()`)
	f.after(t, 0, "lobby has crashed")

	f.exec(t, `UPDATE hosts SET status = 'offline', last_seen_at = now() - interval '1 minute'`)
	f.state(t, lobby, "unknown")
	f.after(t, 0)
	f.exec(t, `UPDATE hosts SET last_seen_at = now() - interval '3 minutes'`)
	f.after(t, 0, "host-a is offline")
	f.after(t, time.Hour)
	f.exec(t, `UPDATE hosts SET status = 'online', last_seen_at = now()`)
	f.state(t, lobby, "running")
	f.after(t, 0, "host-a is online again")
	f.after(t, 3*time.Minute, "lobby is running again")

	f.exec(t, `UPDATE hosts SET status = 'offline', last_seen_at = now() - interval '1 hour'`)
	f.after(t, 0, "host-a is offline")
	f.exec(t, `UPDATE hosts SET removed_at = now()`)
	f.after(t, 0)
	var open int
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM alerts WHERE resolved_at IS NULL`).Scan(&open); err != nil || open != 0 {
		t.Errorf("%d open, %v", open, err)
	}
}

func (f *fixture) use(t *testing.T, instance *string, cpu float64, memory, minutes int) {
	t.Helper()
	f.exec(t, `DELETE FROM metric_samples`)
	f.exec(t, `INSERT INTO metric_samples (minute, host_id, instance_id, cpu_avg, cpu_peak, memory_avg_mb, memory_peak_mb)
		SELECT date_trunc('minute', now(), 'UTC') - n * interval '1 minute', $1, $2, $3, $3, $4, $4 FROM generate_series(0, $5::int - 1) n`, hostA, instance, cpu, memory, minutes)
}

func TestHighUse(t *testing.T) {
	f := setup(t)
	f.discord(t, f.as(t, "admin"), "performance")
	f.use(t, nil, 1, 9500, 2) // too short
	f.after(t, 0)
	f.use(t, nil, 1, 9500, 10)
	f.after(t, 0, "High memory use on host-a")
	f.use(t, nil, 3.9, 8800, 10) // memory is just below the limit, which is not over yet
	f.after(t, 0, "High CPU use on host-a")
	f.exec(t, `DELETE FROM metric_samples`) // cannot tell
	f.after(t, 0)
	f.use(t, nil, 1, 5000, 10)
	f.after(t, 0, "CPU use on host-a is back to normal", "Memory use on host-a is back to normal")

	f.exec(t, `UPDATE hosts SET disk_free_mb = 9000`)
	f.after(t, 0, "Little disk space on host-a")
	f.exec(t, `UPDATE hosts SET disk_free_mb = 11000`)
	f.after(t, 0)
	f.exec(t, `UPDATE hosts SET disk_free_mb = 20000`)
	f.after(t, 0, "Disk space on host-a is back to normal")

	id := lobby
	f.use(t, &id, 1.9, 2000, 10) // without a limit of its own
	f.after(t, 0)
	f.exec(t, `INSERT INTO settings_revisions (instance_id, number, state, memory_mb, cpu_limit) VALUES ($1, 1, 'active', 2048, 2)`, lobby)
	f.after(t, 0, "High CPU use of lobby")
	f.state(t, lobby, "stopped")
	f.after(t, 0)

	f.exec(t, `UPDATE alert_settings SET minutes = 60`) // the longest that can be set
	f.use(t, nil, 3.9, 5000, 50)
	f.after(t, 0)
	f.use(t, nil, 3.9, 5000, 65)
	f.after(t, 0, "High CPU use on host-a")
}

// speed gives a server samples of the latest minutes, newest first. Below 0
// means that the game paused.
func (f *fixture) speed(t *testing.T, id string, tps ...float64) {
	t.Helper()
	f.exec(t, `DELETE FROM metric_samples WHERE instance_id = $1`, id)
	f.exec(t, `INSERT INTO metric_samples (minute, host_id, instance_id, cpu_avg, cpu_peak, memory_avg_mb, memory_peak_mb, tps_avg, tps_low)
		SELECT date_trunc('minute', now(), 'UTC') - (n - 1) * interval '1 minute', $1, $2, 1, 1, 1, 1, nullif(v, -1), nullif(v, -1) FROM unnest($3::float8[]) WITH ORDINALITY u (v, n)`, hostA, id, tps)
}

func TestLag(t *testing.T) {
	f := setup(t)
	f.discord(t, f.as(t, "admin"), "performance")
	f.exec(t, `UPDATE instances SET players_online = 3`)
	f.speed(t, lobby, 5, 5) // too short
	f.after(t, 0)
	f.speed(t, lobby, 5, 20, 20, 20, 20, 20) // one bad minute
	f.after(t, 0)
	f.speed(t, lobby, 5, 5, -1, -1, -1, -1) // players just joined
	f.after(t, 0)
	f.speed(t, lobby, 10, 10, 10, 10, 10, 10)
	f.after(t, 0, "lobby is lagging")
	f.speed(t, lobby, 15.5, 15.5, 15.5, 15.5, 15.5, 15.5) // just above the limit, which is not over yet
	f.after(t, time.Hour)
	f.speed(t, lobby, -1, -1, -1, -1, -1, -1) // cannot tell
	f.after(t, time.Hour)
	f.speed(t, lobby, 20, 20, 20, 20, 20, 20)
	f.after(t, 0, "The speed of lobby is back to normal")

	// Everyone leaves, or a person stops it. Both end the alert, but are no news.
	open := func() (n int) {
		if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM alerts WHERE kind = 'server_lag' AND resolved_at IS NULL`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	f.speed(t, lobby, 10, 10, 10, 10, 10, 10)
	f.after(t, 0, "lobby is lagging")
	f.speed(t, lobby, -1, -1, 10, 10, 10, 10)
	f.exec(t, `UPDATE instances SET players_online = 0`)
	f.after(t, 0)
	if open() != 0 {
		t.Error("an empty server is still lagging")
	}
	f.speed(t, lobby, 10, 10, 10, 10, 10, 10)
	f.after(t, 0, "lobby is lagging")
	f.state(t, lobby, "crashed")
	f.after(t, 0)
	if open() != 1 {
		t.Error("a crash ended the alert")
	}
	f.state(t, lobby, "stopped")
	f.after(t, 0)
	if open() != 0 {
		t.Error("a stopped server is still lagging")
	}

	f.state(t, lobby, "running")
	f.exec(t, `UPDATE alert_settings SET min_tps = 8`)
	f.after(t, 0)
}

// Every check runs each 10 seconds, so none may read the whole history.
func TestUseReadsOnlyNewSamples(t *testing.T) {
	f := setup(t)
	f.exec(t, `SELECT create_metric_partition(current_date - n) FROM generate_series(2, 20) n`)
	for _, instance := range []string{"NULL::uuid", "h.id"} {
		rows, err := f.pool.Query(t.Context(), `EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF) SELECT u.cpu FROM hosts h`+fmt.Sprintf(window, instance), 5)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		if text := strings.Join(plan, "\n"); strings.Contains(text, "metric_samples_"+time.Now().UTC().AddDate(0, 0, -10).Format("20060102")) {
			t.Errorf("an old day is read:\n%s", text)
		}
	}
}

func TestFailures(t *testing.T) {
	f := setup(t)
	f.discord(t, f.as(t, "admin"), "failure")
	backup := func(state string, code *string) {
		f.exec(t, `INSERT INTO jobs (type, host_id, instance_id, state, requester_name, error_code, error_message, finished_at, created_at)
			VALUES ('backup', $1, $2, $3, 'Nightly', $4, $4, clock_timestamp(), clock_timestamp())`, hostA, lobby, state, code)
	}
	code := "engine_error"
	backup("failed", &code)
	f.after(t, 0, "The backup of lobby failed")
	f.after(t, time.Hour)
	backup("failed", &code) // the next night
	f.after(t, 0, "The backup of lobby failed")
	backup("succeeded", nil)
	f.after(t, 0, "lobby is backed up again")

	f.exec(t, `INSERT INTO backup_storage (id, name, provider, endpoint, region, bucket, access_key_id, secret_key_enc) VALUES ($1, 'b2', 'other', 'x', 'x', 'x', 'x', 'x')`, hostA)
	f.exec(t, `INSERT INTO backups (host_id, instance_id, volume_id, name, kind, software, origin, requester_name, storage_id, copy_state, copy_error) VALUES ($1, $2, $2, 'lobby', 'server', 'paper', 'manual', 'x', $1, 'failed', 'no')`, hostA, lobby)
	f.after(t, 0, "The backup of lobby is not in b2")
	f.exec(t, `UPDATE backups SET copy_state = 'uploading'`)

	var schedule string
	if err := f.pool.QueryRow(t.Context(), `INSERT INTO schedules (name, instance_id, cron, timezone, next_run_at) VALUES ('Nightly', $1, '0 4 * * *', 'UTC', now()) RETURNING id`, games).Scan(&schedule); err != nil {
		t.Fatal(err)
	}
	f.after(t, 0)
	run := func(outcome string, why *string, ago string) {
		f.exec(t, `INSERT INTO schedule_runs (schedule_id, due_at, outcome, reason) VALUES ($1, now() - $2::interval, $3, $4)`, schedule, ago, outcome, why)
	}
	stopped, offline := "wrong_state", "host_offline"
	run("skipped", &stopped, "5 hours")
	f.after(t, 0)
	run("skipped", &offline, "4 hours")
	f.after(t, 0, "The scheduled restart Nightly did not run")
	f.exec(t, `WITH j AS (INSERT INTO jobs (type, host_id, instance_id, state, requester_name, error_code, error_message, finished_at) VALUES ('restart', $1, $2, 'failed', 'Nightly', 'stop_timeout', 'It did not stop', now()) RETURNING id)
		INSERT INTO schedule_runs (schedule_id, due_at, outcome, job_id) SELECT $3, now() - interval '1 hour', 'started', id FROM j`, hostA, games, schedule)
	f.after(t, 0, "The scheduled restart Nightly failed")
	f.exec(t, `UPDATE jobs SET state = 'succeeded', error_code = NULL WHERE type = 'restart'`)
	f.after(t, 0, "The scheduled restart Nightly works again")

	// A command has no job.
	f.exec(t, `UPDATE schedules SET action = 'command', command = 'list'`)
	f.exec(t, `INSERT INTO schedule_runs (schedule_id, due_at, outcome, reason, message) VALUES ($1, now() - interval '30 minutes', 'failed', 'agent_unreachable', 'No answer')`, schedule)
	f.after(t, 0, "The scheduled command Nightly failed")
	run("started", nil, "10 minutes")
	f.after(t, 0, "The scheduled command Nightly works again")
}

func TestDiscord(t *testing.T) {
	f := setup(t)
	admin, viewer := f.as(t, "admin"), f.as(t, "viewer")
	body := map[string]any{"name": "ops", "webhook_url": "https://discord.com.evil.example/api/webhooks/1/x", "categories": []string{"offline"}}
	admin.Fails(t, "invalid_request", "POST", "/discord-channels", body)
	body["webhook_url"] = hook
	viewer.Fails(t, "forbidden", "POST", "/discord-channels", body)
	f.out.status = 404
	admin.Fails(t, "alert_not_sent", "POST", "/discord-channels", body)
	f.out.status = 200
	c := admin.Must(t, "POST", "/discord-channels", body)
	path := "/alert-channels/" + c["id"].(string)
	if got, _ := json.Marshal(admin.Must(t, "GET", "/alert-channels", nil)); strings.Contains(string(got), "secret-token") {
		t.Errorf("the address is shown: %s", got)
	}
	if n := len(viewer.Must(t, "GET", "/alert-channels", nil)["items"].([]any)); n != 0 {
		t.Errorf("a viewer sees %d channels", n)
	}
	viewer.Fails(t, "not_found", "DELETE", path, nil)
	viewer.Fails(t, "not_found", "POST", path+"/test", nil)

	// Discord is busy, then works. The order stays.
	f.out.titles(t)
	f.out.status, f.out.header = 429, http.Header{"Retry-After": {"60"}}
	f.state(t, lobby, "crashed")
	f.after(t, 0, "lobby has crashed")
	f.state(t, lobby, "running")
	f.after(t, 0)
	f.after(t, time.Hour)
	var wait float64
	if err := f.pool.QueryRow(t.Context(), `SELECT extract(epoch FROM min(retry_at) - now())::float8 FROM alert_messages WHERE tries > 0`).Scan(&wait); err != nil || wait < 50 || wait > 61 {
		t.Errorf("waits %v seconds, %v", wait, err)
	}
	f.out.status = 200
	f.exec(t, `UPDATE alert_messages SET retry_at = now()`)
	f.after(t, 0, "lobby has crashed", "lobby is running again")

	if err := f.send(t.Context(), channelOf(t, f, c["id"].(string)), message{Title: "my_server", Body: "@everyone", Link: "/hosts"}); err != nil {
		t.Fatal(err)
	}
	if b := string(f.out.bodies[0]); !strings.Contains(b, `my\\_server`) || !strings.Contains(b, `"url":"https://panel.example/hosts"`) || !strings.Contains(b, `"parse":[]`) {
		t.Error(b)
	}
	admin.Must(t, "PUT", path, map[string]any{"name": "new", "categories": []string{}})
	admin.Must(t, "DELETE", path, nil)
}

func channelOf(t *testing.T, f *fixture, id string) channel {
	t.Helper()
	c, err := one(t.Context(), f.pool, selectChannels+` WHERE id = $1`, scanChannel, id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPush(t *testing.T) {
	f := setup(t)
	viewer, operator := f.as(t, "viewer"), f.as(t, "operator")
	phone, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"name": "Pixel", "endpoint": "https://10.0.0.1/x", "p256dh": b64.EncodeToString(phone.PublicKey().Bytes()), "auth": b64.EncodeToString(make([]byte, 16))}
	for _, bad := range []string{"https://10.0.0.1/x", "http://fcm.googleapis.com/x", "https://fcm.googleapis.com:8443/x", "https://fcm.googleapis.com@evil.example/x", "https://evilpush.apple.com.example/x"} {
		body["endpoint"] = bad
		viewer.Fails(t, "invalid_request", "PUT", "/push-devices", body)
	}
	body["endpoint"] = pushed
	first := viewer.Must(t, "PUT", "/push-devices", body)
	path := "/alert-channels/" + first["id"].(string)
	viewer.Must(t, "PUT", path, map[string]any{"name": "Pixel", "categories": []string{"offline"}})
	if again := viewer.Must(t, "PUT", "/push-devices", body); again["id"] != first["id"] || len(again["categories"].([]any)) != 1 {
		t.Errorf("saved again as %v", again)
	}
	operator.Fails(t, "not_found", "DELETE", path, nil)

	f.state(t, lobby, "crashed")
	if err := f.watch(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.sendDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(f.out.got) != 1 {
		t.Fatalf("%d messages", len(f.out.got))
	}
	r := f.out.got[0]
	key := viewer.Must(t, "GET", "/alert-channels", nil)["push_key"].(string)
	token, k, _ := strings.Cut(strings.TrimPrefix(r.Header.Get("Authorization"), "vapid t="), ", k=")
	if parts := strings.Split(token, "."); k != key || len(parts) != 3 {
		t.Errorf("signed %q with %q", token, k)
	} else {
		hash := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		sig, _ := b64.DecodeString(parts[2])
		claims, _ := b64.DecodeString(parts[1])
		if !ecdsa.Verify(&f.key.PublicKey, hash[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) || !strings.Contains(string(claims), `"aud":"https://fcm.googleapis.com"`) {
			t.Errorf("bad signature or claims %s", claims)
		}
	}
	if len(r.Header.Get("Topic")) != 32 || r.Header.Get("TTL") == "" {
		t.Error(r.Header)
	}

	// The key stays the same after a restart.
	again, err := New(t.Context(), f.Config)
	if err != nil || !again.key.Equal(f.key) {
		t.Error("another key", err)
	}
	// A blocked account hears nothing, nor does one that may not see all servers any more. A phone that is gone is forgotten.
	for i, change := range []string{`role = 'limited'`, `role = 'viewer', disabled_at = now()`} {
		f.exec(t, `UPDATE users SET `+change)
		f.state(t, games, []string{"crashed", "running"}[i])
		f.watch(t.Context(), f.now)
		var n int
		if f.pool.QueryRow(t.Context(), `SELECT count(*) FROM alert_messages`).Scan(&n); n != 0 {
			t.Errorf("%d messages after %s", n, change)
		}
	}
	f.out.status = 410
	viewer.Fails(t, "alert_not_sent", "POST", path+"/test", nil)
	if _, err := one(t.Context(), f.pool, selectChannels, scanChannel); err != pgx.ErrNoRows {
		t.Errorf("the phone is still there, %v", err)
	}
}

// The example of RFC 8291, appendix A.
func TestEncryptionFollowsTheStandard(t *testing.T) {
	raw := func(s string) []byte {
		b, err := b64.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	once, err := ecdh.P256().NewPrivateKey(raw("yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	if err != nil {
		t.Fatal(err)
	}
	d := device{P256dh: "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4", Auth: "BTBZMqHH6r4Tts7J_aSIgg"}
	got, err := encrypt([]byte("When I grow up, I want to be a watermelon"), d, once, raw("DGv6ra1nlYgDCS1FRnbzlw"))
	if err != nil {
		t.Fatal(err)
	}
	const want = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
	if b64.EncodeToString(got) != want {
		t.Errorf("got %s", b64.EncodeToString(got))
	}
}

func TestSettings(t *testing.T) {
	f := setup(t)
	admin := f.as(t, "admin")
	admin.Fails(t, "invalid_request", "PUT", "/alert-settings", map[string]any{"cpu_percent": 10, "memory_percent": 90, "disk_percent": 90, "min_tps": 15, "minutes": 5})
	admin.Must(t, "PUT", "/alert-settings", map[string]any{"cpu_percent": 80, "memory_percent": 90, "disk_percent": 95, "min_tps": 12, "minutes": 10})
	if got := admin.Must(t, "GET", "/alert-settings", nil); got["disk_percent"] != 95.0 || got["min_tps"] != 12.0 {
		t.Error(got)
	}
	f.state(t, lobby, "crashed")
	f.after(t, 0)
	if list := admin.Must(t, "GET", "/alerts", nil)["items"].([]any); len(list) != 1 {
		t.Error(list)
	}
}
