package imports

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"craftmatrix/contracts"
	"craftmatrix/internal/agent/unpack"
	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/platform/apitest"
	"craftmatrix/internal/platform/db/dbtest"
	"craftmatrix/internal/platform/events"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/speccheck"

	"github.com/jackc/pgx/v5"
)

// fixture is the import API with the agent's real import code behind it.
type fixture struct {
	*testing.T
	*Service
	*apitest.Client
	agent    *unpack.Store
	client   *agentapi.Client
	down     atomic.Bool
	deployed Imported
	host     string
	folder   string
	replaced NewWorld
	worlds   fakeWorlds
}

// fakeWorlds stands in for module M9.
type fakeWorlds struct {
	file    atomic.Pointer[[]byte]
	err     atomic.Pointer[error]
	fetched atomic.Int32
	left    atomic.Pointer[string] // where the last download went
	hold    chan struct{}          // makes a download wait, if set
}

func (w *fakeWorlds) FindWorld(_ context.Context, project, version string) (string, int64, error) {
	if project != "7" {
		return "", 0, httpapi.NotFound("project")
	}
	return "Castle " + version + ".zip", int64(len(*w.file.Load())), nil
}

func (w *fakeWorlds) FetchWorld(ctx context.Context, _, _ string) (string, error) {
	w.fetched.Add(1)
	if w.hold != nil {
		select {
		case <-w.hold:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if err := w.err.Load(); err != nil {
		return "", *err
	}
	f, err := os.CreateTemp("", "world")
	if err != nil {
		return "", err
	}
	defer f.Close()
	name := f.Name()
	w.left.Store(&name)
	_, err = f.Write(*w.file.Load())
	return name, err
}

type agents struct{ f *fixture }

func (a agents) Client(context.Context, string) (*agentapi.Client, error) { return a.f.client, nil }

func start(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{T: t, folder: t.TempDir()}
	pool := dbtest.New(t)

	var err error
	if f.agent, err = unpack.Open(unpack.Config{StateDir: t.TempDir(), ImportDir: f.folder}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.agent.Close)
	mux := http.NewServeMux()
	f.agent.Register(mux)
	spec, err := speccheck.New(contracts.Agent)
	if err != nil {
		t.Fatal(err)
	}
	checked := spec.Wrap(mux)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.down.Load() {
			panic(http.ErrAbortHandler)
		}
		checked.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	f.client = agentapi.New(srv.Listener.Addr().String(), &tls.Config{RootCAs: roots, ServerName: "example.com"})
	t.Cleanup(f.client.Close)

	user := f.insert(pool, `INSERT INTO users (username, password_hash, role) VALUES ('dana', 'x', 'admin') RETURNING id`)
	f.host = f.insert(pool, `INSERT INTO hosts (name, agent_address, status) VALUES ('h', '127.0.0.1', 'online') RETURNING id`)
	f.Service = New(Config{Pool: pool, Hub: events.NewHub(), Agents: agents{f}, Deployer: f, Worlds: &f.worlds, PollEvery: 10 * time.Millisecond})
	api, err := httpapi.New(httpapi.Config{Auth: apitest.Auth{User: httpapi.User{ID: user, Name: "dana", Role: "admin"}}})
	if err != nil {
		t.Fatal(err)
	}
	api.Handle(f.Handlers())
	for op, h := range f.Streams() {
		api.HandleStream(op, h)
	}
	h, err := api.Build()
	if err != nil {
		t.Fatal(err)
	}
	f.Client = apitest.Serve(t, h).Client()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { f.Service.Run(ctx); close(done) }()
	t.Cleanup(func() { stop(); <-done })
	return f
}

type queryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (f *fixture) insert(q queryer, sql string, args ...any) (id string) {
	f.Helper()
	if err := q.QueryRow(context.Background(), sql, args...).Scan(&id); err != nil {
		f.Fatal(err)
	}
	return id
}

// CreateImported stands in for module M3.
func (f *fixture) CreateImported(ctx context.Context, tx pgx.Tx, q *httpapi.Request, in Imported) (any, string, error) {
	f.deployed = in
	var body struct {
		Name       string `json:"name"`
		TemplateID string `json:"template_id"`
	}
	json.Unmarshal(in.Request, &body)
	if in.Image != "" {
		body.TemplateID = f.template("paper", *in.WorldVersion)
	}
	if body.Name == "refused" {
		return nil, "", httpapi.Conflict("name_taken", "refused")
	}
	volume := f.insert(tx, `INSERT INTO volumes (host_id, engine_name, label) VALUES ($1, gen_random_uuid(), 'x') RETURNING id`, in.HostID)
	id := f.insert(tx, `INSERT INTO instances (host_id, template_id, volume_id, name, kind, software, image_reference, source, eula_accepted_at)
		SELECT $1, id, $3, $4, kind, software, 'x', 'imported', now() FROM templates WHERE id = $2 RETURNING id`, in.HostID, body.TemplateID, volume, body.Name)
	return map[string]any{"instance_id": id}, id, nil
}

func (f *fixture) AfterCommit(any) {}

func (f *fixture) OwnImage(_ context.Context, version string) (string, error) {
	if version == "1.7" {
		return "", httpapi.Conflict("unsupported_software", "too old")
	}
	return "image-" + version, nil
}

func (f *fixture) Newest(context.Context, string) (*string, error) { return new("1.26.71.1"), nil }

func (f *fixture) ReplaceWorld(_ context.Context, _ pgx.Tx, _ *httpapi.Request, in NewWorld) (any, error) {
	f.replaced = in
	software, version := "paper", "1.21.4"
	if in.ConfirmName == "island" {
		software, version = "bedrock", "1.26.71.1"
	}
	return map[string]any{"id": in.InstanceID}, in.Check(software, &version)
}

func (f *fixture) template(software, version string) string {
	kind := "server"
	if software == "velocity" {
		kind = "proxy"
	}
	image := f.insert(f.Pool, `INSERT INTO approved_images (reference, kind) VALUES (gen_random_uuid(), $1) RETURNING id`, kind)
	return f.insert(f.Pool, `INSERT INTO templates (name, kind, software, minecraft_version, image_id, memory_mb)
		VALUES (gen_random_uuid(), $1, $2, nullif($3, ''), $4, 1024) RETURNING id`, kind, software, version, image)
}

func (f *fixture) patch(id string, at int, body io.Reader) (*http.Response, error) {
	r, _ := http.NewRequest("PATCH", f.API.URL+"/uploads/"+id, body)
	r.Header.Set("Content-Type", "application/offset+octet-stream")
	r.Header.Set("Tus-Resumable", "1.0.0")
	r.Header.Set("Upload-Offset", fmt.Sprint(at))
	res, err := http.DefaultClient.Do(r)
	if err == nil {
		res.Body.Close()
	}
	return res, err
}

func (f *fixture) head(id string) (int, string) {
	f.Helper()
	r, _ := http.NewRequest("HEAD", f.API.URL+"/uploads/"+id, nil)
	r.Header.Set("Tus-Resumable", "1.0.0")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		f.Fatal(err)
	}
	return res.StatusCode, res.Header.Get("Upload-Offset")
}

func (f *fixture) wait(id, state string) map[string]any {
	f.Helper()
	var out map[string]any
	for range 500 {
		if out = f.Must(f.T, "GET", "/imports/"+id, nil); out["state"] == state {
			return out
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.Fatalf("still not %s: %v", state, out)
	return nil
}

func (f *fixture) create(content string, size int) string {
	f.Helper()
	return f.Must(f.T, "POST", "/imports", map[string]any{"host_id": f.host, "content": content, "filename": "a.zip", "size_bytes": size})["id"].(string)
}

func (f *fixture) upload(content string, files map[string]string) string {
	f.Helper()
	b := zipOf(files)
	id := f.create(content, len(b))
	if res, err := f.patch(id, 0, bytes.NewReader(b)); err != nil || res.StatusCode != 204 {
		f.Fatal(res, err)
	}
	f.wait(id, "ready")
	return id
}

func zipOf(files map[string]string) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, text := range files {
		w, _ := z.Create(name)
		io.WriteString(w, text)
	}
	z.Close()
	return b.Bytes()
}

// level is a level.dat without compression.
func level(version string) string {
	text := func(s string) string { return string([]byte{0, byte(len(s))}) + s }
	return "\x0a" + text("") + "\x0a" + text("Data") + "\x0a" + text("Version") + "\x08" + text("Name") + text(version) + "\x00\x00\x00"
}

func TestUploadAndDeploy(t *testing.T) {
	f := start(t)
	noise := make([]byte, 3<<20)
	for i := range noise {
		noise[i] = byte(rand.Uint32())
	}
	b := zipOf(map[string]string{"w/level.dat": level("1.20.4"), "w/region/r.0.0.mca": string(noise)})
	id := f.create("world", len(b))
	if at, n := f.head(id); at != 200 || n != "0" {
		t.Fatal(at, n)
	}
	if res, err := f.patch(id, 0, bytes.NewReader(b[:1<<20])); err != nil || res.StatusCode != 204 || res.Header.Get("Upload-Offset") != "1048576" {
		t.Fatal(res, err)
	}
	if got := f.Must(t, "GET", "/imports/"+id, nil); got["received_bytes"] != float64(1<<20) {
		t.Error(got)
	}

	// The browser disappears in the middle of a part.
	pr, pw := io.Pipe()
	go func() {
		pw.Write(b[1<<20 : 2<<20])
		time.Sleep(100 * time.Millisecond)
		pw.CloseWithError(errors.New("lost"))
	}()
	if _, err := f.patch(id, 1<<20, pr); err == nil {
		t.Error("the broken request succeeded")
	}
	// The host is gone for a while.
	f.down.Store(true)
	if status, _ := f.head(id); status != 502 {
		t.Error("offset without a host:", status)
	}
	f.down.Store(false)
	if res, _ := f.patch(id, 0, bytes.NewReader(b)); res.StatusCode != 409 {
		t.Error("wrong offset:", res.StatusCode)
	}
	at := 0
	for range 100 { // until the agent has noticed the lost connection
		_, n := f.head(id)
		fmt.Sscan(n, &at)
		if res, err := f.patch(id, at, bytes.NewReader(b[at:])); err == nil && res.StatusCode == 204 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if at < 1<<20 {
		t.Error("the first part was lost:", at)
	}
	got := f.wait(id, "ready")
	if w := got["inspection"].(map[string]any)["worlds"].([]any); len(w) != 1 || w[0].(map[string]any)["minecraft_version"] != "1.20.4" {
		t.Error(got)
	}

	body := map[string]any{"name": "survival", "template_id": f.template("paper", "1.20.4"), "exposure": "proxy_only", "eula_accepted": true}
	path := "/imports/" + id + "/deploy"
	post := func(change map[string]any) (int, string) {
		in := map[string]any{}
		for _, m := range []map[string]any{body, change} {
			for k, v := range m {
				in[k] = v
			}
		}
		b, _ := json.Marshal(in)
		res, err := http.Post(f.API.URL+path, "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var e struct{ Code string }
		json.NewDecoder(res.Body).Decode(&e)
		return res.StatusCode, e.Code
	}
	for code, change := range map[string]map[string]any{
		"world_downgrade":             {"template_id": f.template("paper", "1.19"), "accept_world_upgrade": true},
		"world_upgrade_not_confirmed": {"template_id": f.template("paper", "26.1")},
		"wrong_state":                 {"template_id": f.template("velocity", "")},
		"invalid_request":             {"world": "other"},
		"not_found":                   {"template_id": id},
		"name_taken":                  {"name": "refused"}, // from M3
	} {
		if _, got := post(change); got != code {
			t.Errorf("got %s, want %s", got, code)
		}
	}
	f.wait(id, "ready")
	if status, code := post(nil); status != 202 {
		t.Fatal(status, code)
	}
	if d := f.deployed; *d.World != "w" || *d.WorldVersion != "1.20.4" || d.DiskMB < 3 || d.UploadID != id {
		t.Errorf("%+v", d)
	}
	if _, code := post(nil); code != "wrong_state" {
		t.Error("deployed twice:", code)
	}
	f.Fails(t, "wrong_state", "DELETE", "/imports/"+id, nil)
	if items := f.Must(t, "GET", "/imports", nil)["items"].([]any); len(items) != 0 {
		t.Error(items)
	}

	// The import fails on the host, so the Admin tries again.
	done := func(ok bool) {
		if err := pgx.BeginFunc(context.Background(), f.Pool, func(tx pgx.Tx) error {
			return f.ImportDone(context.Background(), tx, id, ok)
		}); err != nil {
			t.Fatal(err)
		}
	}
	done(false)
	f.wait(id, "ready")
	if status, code := post(map[string]any{"name": "again", "template_id": f.template("paper", "26.1"), "accept_world_upgrade": true}); status != 202 {
		t.Error(status, code)
	}
	done(true)
	f.wait(id, "consumed")
}

func TestCreateRules(t *testing.T) {
	f := start(t)
	in := func(m map[string]any) map[string]any {
		m["host_id"] = f.host
		return m
	}
	f.Fails(t, "too_large", "POST", "/imports", in(map[string]any{"content": "world", "filename": "a.zip", "size_bytes": 4<<30 + 1}))
	f.Fails(t, "too_large", "POST", "/imports", in(map[string]any{"content": "server", "filename": "a.zip", "size_bytes": 20<<30 + 1}))
	f.Fails(t, "invalid_request", "POST", "/imports", in(map[string]any{"content": "server", "filename": "a.rar", "size_bytes": 1}))
	f.Fails(t, "invalid_request", "POST", "/imports", in(map[string]any{"content": "server"}))
	f.Fails(t, "invalid_request", "POST", "/imports", in(map[string]any{"content": "server", "folder_item": "a", "filename": "a.zip", "size_bytes": 1}))
	f.Fails(t, "invalid_request", "POST", "/imports", in(map[string]any{"content": "server", "folder_item": ".."}))
	f.Fails(t, "not_found", "POST", "/imports", in(map[string]any{"content": "server", "folder_item": "nothing"}))
	id := f.create("world", 100)
	if res, _ := f.patch(id, 0, bytes.NewReader(make([]byte, 101))); res.StatusCode != 413 {
		t.Error(res.StatusCode)
	}
	f.Pool.Exec(context.Background(), `UPDATE hosts SET status = 'offline'`)
	f.Fails(t, "host_offline", "POST", "/imports", in(map[string]any{"content": "server", "folder_item": "a"}))
	f.Fails(t, "host_offline", "GET", "/hosts/"+f.host+"/import-folder", nil)
	if n := f.insert(f.Pool, `SELECT count(*)::text FROM imports`); n != "1" {
		t.Error("refused imports are left:", n)
	}
}

func TestCleaningUp(t *testing.T) {
	f := start(t)
	ctx := context.Background()
	gone := func(id string) {
		t.Helper()
		for range 500 {
			if f.Do(t, "GET", "/imports/"+id, nil).Status == 404 {
				if err := f.client.Call(ctx, "GET", "/uploads/"+id, nil, nil); !agentapi.HasCode(err, "not_found") {
					t.Error("the host still has it:", err)
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("not deleted")
	}
	wake := func() { f.wake <- struct{}{} }

	id := f.create("world", 100)
	f.Must(t, "DELETE", "/imports/"+id, nil)
	gone(id)

	// The host is offline when the import is canceled.
	id = f.create("world", 100)
	f.Pool.Exec(ctx, `UPDATE hosts SET status = 'offline'`)
	f.Must(t, "DELETE", "/imports/"+id, nil)
	time.Sleep(50 * time.Millisecond)
	if items := f.Must(t, "GET", "/imports", nil)["items"].([]any); len(items) != 0 {
		t.Error("a canceled import is listed", items)
	}
	f.Pool.Exec(ctx, `UPDATE hosts SET status = 'online'`)
	wake()
	gone(id)

	// It expires.
	id = f.create("world", 100)
	f.Pool.Exec(ctx, `UPDATE imports SET expires_at = now() - interval '1 second' WHERE id = $1`, id)
	if _, err := f.due(ctx, true); err != nil {
		t.Fatal(err)
	}
	gone(id)

	// The host lost it.
	id = f.create("world", 100)
	f.agent.Delete(id)
	if status, _ := f.head(id); status != 404 {
		t.Error(status)
	}
	if got := f.wait(id, "rejected"); got["error"].(map[string]any)["message"] == "" {
		t.Error(got)
	}
	if err := pgx.BeginFunc(ctx, f.Pool, func(tx pgx.Tx) error { _, err := f.HostRemoved(ctx, tx, f.host, false); return err }); err != nil {
		t.Error(err)
	}
	f.Fails(t, "not_found", "GET", "/imports/"+id, nil)
}

func TestProxyFromImportFolder(t *testing.T) {
	f := start(t)
	add := func(dir, mode string) {
		os.Mkdir(filepath.Join(f.folder, dir), 0o755)
		os.WriteFile(filepath.Join(f.folder, dir, "forwarding.secret"), []byte("abcdefghijkl"), 0o644)
		os.WriteFile(filepath.Join(f.folder, dir, "velocity.toml"), []byte("player-info-forwarding-mode = \""+mode+
			"\"\n[servers]\nlobby = \"localhost:25566\"\nsky = \"192.0.2.1:25565\"\ntry = [\"lobby\"]\n[forced-hosts]\n\"sky.example.com\" = [\"sky\"]\n"), 0o644)
	}
	add("modern", "modern")
	add("legacy", "legacy")
	if items := f.Must(t, "GET", "/hosts/"+f.host+"/import-folder", nil)["items"].([]any); len(items) != 2 {
		t.Error(items)
	}
	tpl := f.template("velocity", "")
	deploy := func(dir string, accept bool) (string, int) {
		id := f.Must(t, "POST", "/imports", map[string]any{"host_id": f.host, "content": "proxy", "folder_item": dir})["id"].(string)
		if got := f.wait(id, "ready"); strings.Contains(fmt.Sprint(got), "abcdefghijkl") || got["upload_url"] != nil {
			t.Error("bad answer", got)
		}
		b, _ := json.Marshal(map[string]any{"name": dir, "template_id": tpl, "exposure": "direct", "host_port": 25565, "eula_accepted": false, "accept_forwarding_change": accept})
		res, err := http.Post(f.API.URL+"/imports/"+id+"/deploy", "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var e struct{ Code string }
		json.NewDecoder(res.Body).Decode(&e)
		return e.Code, res.StatusCode
	}
	if code, status := deploy("modern", false); status != 202 {
		t.Fatal(status, code)
	}
	if d := f.deployed; d.Secret != "abcdefghijkl" || len(d.Proxy.Backends) != 2 || d.Proxy.Landing[0] != "lobby" || d.Proxy.ForcedHosts[0].Aliases[0] != "sky" {
		t.Errorf("%+v", d)
	}
	if code, _ := deploy("legacy", false); code != "forwarding_change_not_confirmed" {
		t.Error(code)
	}
	if code, status := deploy("legacy", true); status != 202 || f.deployed.Secret != "" {
		t.Error(status, code, f.deployed.Secret)
	}
}

// server adds an instance to the database, for the reference to it.
func (f *fixture) server(name string) string {
	f.Helper()
	volume := f.insert(f.Pool, `INSERT INTO volumes (host_id, engine_name, label) VALUES ($1, gen_random_uuid(), 'x') RETURNING id`, f.host)
	return f.insert(f.Pool, `INSERT INTO instances (host_id, template_id, volume_id, name, kind, software, image_reference, source, eula_accepted_at)
		SELECT $1, id, $3, $4, kind, software, 'x', 'new', now() FROM templates WHERE id = $2 RETURNING id`, f.host, f.template("paper", "1.21.4"), volume, name)
}

// refused returns the code of an error, or nothing. Answers of the stand-in for
// module M3 do not match the contract.
func (f *fixture) refused(path string, in map[string]any) string {
	f.Helper()
	b, _ := json.Marshal(in)
	res, err := http.Post(f.API.URL+path, "application/json", bytes.NewReader(b))
	if err != nil {
		f.Fatal(err)
	}
	defer res.Body.Close()
	var e struct{ Code string }
	json.NewDecoder(res.Body).Decode(&e)
	return e.Code
}

func TestReplaceWorld(t *testing.T) {
	f := start(t)
	server := f.server("lobby")
	id := f.upload("world", map[string]string{"a/level.dat": level("1.20.4"), "b/level.dat": level("26.1")})
	path := "/imports/" + id + "/replace-world"
	in := func(more map[string]any) map[string]any {
		out := map[string]any{"instance_id": server, "confirm_name": "lobby", "world": "a", "accept_world_upgrade": true}
		for k, v := range more {
			out[k] = v
		}
		return out
	}
	for name, x := range map[string]struct {
		code string
		more map[string]any
	}{
		"no such world":   {"invalid_request", map[string]any{"world": "c"}},
		"which world":     {"invalid_request", map[string]any{"world": nil}},
		"newer world":     {"world_downgrade", map[string]any{"world": "b"}},
		"older world":     {"world_upgrade_not_confirmed", map[string]any{"accept_world_upgrade": false}},
		"an unknown word": {"invalid_request", map[string]any{"HostID": "x"}},
	} {
		if got := f.refused(path, in(x.more)); got != x.code {
			t.Errorf("%s: %q, want %s", name, got, x.code)
		}
	}
	f.wait(id, "ready")
	if got := f.refused(path, in(map[string]any{"message": "New map"})); got != "" {
		t.Fatal(got)
	}
	if r := f.replaced; r.UploadID != id || r.HostID != f.host || r.World != "a" || *r.WorldVersion != "1.20.4" || !r.BackupFirst || r.WarningSeconds != 30 || *r.Message != "New map" {
		t.Errorf("%+v", r)
	}
	if got := f.wait(id, "consumed"); got["instance_id"] != server {
		t.Error(got)
	}
	f.Fails(t, "wrong_state", "POST", path, in(nil))

	// It did not work, or was canceled.
	if err := pgx.BeginFunc(context.Background(), f.Pool, func(tx pgx.Tx) error { return f.ImportDone(context.Background(), tx, id, false) }); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "ready")
}

// bedrockLevel is the level.dat of a world that this version saved last.
func bedrockLevel(major, minor, patch byte) string {
	const name = "lastOpenedWithVersion"
	b := "\x0a\x00\x00" + "\x09" + string([]byte{byte(len(name)), 0}) + name + "\x03\x05\x00\x00\x00"
	for _, n := range []byte{major, minor, patch, 1, 0} {
		b += string([]byte{n, 0, 0, 0})
	}
	b += "\x00"
	return "\x0a\x00\x00\x00" + string([]byte{byte(len(b)), 0, 0, 0}) + b
}

func TestBedrockWorld(t *testing.T) {
	f := start(t)
	send := func(version string) string {
		t.Helper()
		b := zipOf(map[string]string{"level.dat": version, "db/CURRENT": "MANIFEST-000001"})
		id := f.Must(t, "POST", "/imports", map[string]any{"host_id": f.host, "content": "world", "filename": "My island.mcworld", "size_bytes": len(b)})["id"].(string)
		if res, err := f.patch(id, 0, bytes.NewReader(b)); err != nil || res.StatusCode != 204 {
			t.Fatal(res, err)
		}
		return id
	}
	same, old, newer := send(bedrockLevel(1, 26, 72)), send(bedrockLevel(1, 21, 50)), send(bedrockLevel(1, 27, 0))
	got := f.wait(same, "ready")["inspection"].(map[string]any)["worlds"].([]any)[0].(map[string]any)
	if got["edition"] != "bedrock" || got["minecraft_version"] != "1.26.72" || got["path"] != "." {
		t.Error(got)
	}
	f.wait(old, "ready")
	f.wait(newer, "ready")
	java := f.upload("world", map[string]string{"level.dat": level("1.20.4")})
	whole := f.upload("server", map[string]string{"server.properties": "", "world/level.dat": level("1.20.4")})
	empty := f.upload("server", map[string]string{"server.properties": ""})

	// The template leaves the version open, so the server gets 1.26.71.1.
	bedrock, paper := f.template("bedrock", ""), f.template("paper", "1.20.4")
	deploy := func(id, template string, more map[string]any) string {
		t.Helper()
		in := map[string]any{"name": "isle", "exposure": "direct", "host_port": 19132, "eula_accepted": true}
		if template != "" {
			in["template_id"] = template
		}
		for k, v := range more {
			in[k] = v
		}
		return f.refused("/imports/"+id+"/deploy", in)
	}
	accept := map[string]any{"accept_world_upgrade": true}
	for name, x := range map[string]struct {
		id, template string
		more         map[string]any
		code         string
	}{
		"a Java server":          {same, paper, accept, "unsupported_software"},
		"no template":            {same, "", nil, "invalid_request"},
		"a newer release":        {newer, bedrock, accept, "world_downgrade"},
		"an older release":       {old, bedrock, nil, "world_upgrade_not_confirmed"},
		"a Java world":           {java, bedrock, accept, "unsupported_software"},
		"a Java server's world":  {whole, bedrock, accept, "unsupported_software"},
		"a server without world": {empty, bedrock, accept, "unsupported_software"},
	} {
		if got := deploy(x.id, x.template, x.more); got != x.code {
			t.Errorf("%s: %q, want %s", name, got, x.code)
		}
	}
	// A correction of the same release is no other version.
	if got := deploy(same, bedrock, nil); got != "" {
		t.Error(got)
	}
	if d := f.deployed; *d.World != "." || *d.Newest != "1.26.71.1" || d.Image != "" {
		t.Errorf("%+v", d)
	}

	server, island := f.server("lobby"), f.server("island")
	replace := func(id, server, name string, accepted bool) string {
		t.Helper()
		return f.refused("/imports/"+id+"/replace-world", map[string]any{"instance_id": server, "confirm_name": name, "accept_world_upgrade": accepted})
	}
	for _, x := range []struct{ id, server, name, code string }{
		{old, server, "lobby", "unsupported_software"}, {java, island, "island", "unsupported_software"}, {newer, island, "island", "world_downgrade"}, {old, island, "island", ""},
	} {
		if got := replace(x.id, x.server, x.name, true); got != x.code {
			t.Errorf("%s: %q, want %s", x.name, got, x.code)
		}
	}

	// An agent from before this feature does not know the file.
	f.AgentOutdated = func(*string) bool { return true }
	f.Fails(t, "agent_outdated", "POST", "/imports", map[string]any{"host_id": f.host, "content": "world", "filename": "a.mcworld", "size_bytes": 10})
}

func TestWorldFromCurseForge(t *testing.T) {
	f := start(t)
	noise := make([]byte, 40<<20) // more than one part
	for i := range noise {
		noise[i] = byte(rand.Uint32())
	}
	b := zipOf(map[string]string{"w/level.dat": level("1.20.4"), "w/region/r.0.0.mca": string(noise)})
	f.worlds.file.Store(&b)
	body := func(project string) map[string]any {
		return map[string]any{"host_id": f.host, "content": "world", "curseforge": map[string]any{"project_id": project, "version_id": "8"}}
	}
	f.Fails(t, "not_found", "POST", "/imports", body("6"))
	bad := body("7")
	bad["content"] = "server"
	f.Fails(t, "invalid_request", "POST", "/imports", bad)

	got := f.Must(t, "POST", "/imports", body("7"))
	id := got["id"].(string)
	if got["source"] != "curseforge" || got["filename"] != "Castle 8.zip" || got["upload_url"] != nil || got["size_bytes"] != float64(len(b)) {
		t.Error(got)
	}
	if status, _ := f.head(id); status != 404 {
		t.Error("the browser can write to it:", status)
	}
	f.wait(id, "ready")
	gone := func() {
		t.Helper()
		for range 200 {
			if _, err := os.Stat(*f.worlds.left.Load()); os.IsNotExist(err) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Error("the download is still here")
	}
	gone()

	// The server runs the version of the world.
	deploy := map[string]any{"name": "castle", "exposure": "proxy_only", "eula_accepted": true}
	if got := f.refused("/imports/"+id+"/deploy", deploy); got != "" {
		t.Fatal(got)
	}
	if f.deployed.Image != "image-1.20.4" || *f.deployed.World != "w" {
		t.Errorf("%+v", f.deployed)
	}
	for version, code := range map[string]string{"1.7": "unsupported_software", "24w03a": "unsupported_software"} {
		id := f.upload("world", map[string]string{"level.dat": level(version)})
		if got := f.refused("/imports/"+id+"/deploy", deploy); got != code {
			t.Errorf("%s: %q", version, got)
		}
	}
	whole := f.upload("server", map[string]string{"server.properties": "", "world/level.dat": level("1.20.4")})
	if got := f.refused("/imports/"+whole+"/deploy", deploy); got != "invalid_request" {
		t.Error("a whole server without a template:", got)
	}

	// The download fails.
	err := httpapi.Conflict("source_unavailable", "CurseForge does not answer")
	f.worlds.err.Store(new(error(err)))
	id = f.Must(t, "POST", "/imports", body("7"))["id"].(string)
	if e := f.wait(id, "rejected")["error"].(map[string]any); e["code"] != "source_unavailable" {
		t.Error(e)
	}
	f.worlds.err.Store(nil)

	// The host is away for a moment.
	f.worlds.hold = make(chan struct{})
	id = f.Must(t, "POST", "/imports", body("7"))["id"].(string)
	f.down.Store(true)
	f.worlds.hold <- struct{}{}
	time.Sleep(100 * time.Millisecond)
	f.down.Store(false)
	f.wait(id, "ready")
	gone()

	// Somebody cancels it.
	n := f.worlds.fetched.Load()
	id = f.Must(t, "POST", "/imports", body("7"))["id"].(string)
	for f.worlds.fetched.Load() == n {
		time.Sleep(5 * time.Millisecond)
	}
	f.Must(t, "DELETE", "/imports/"+id, nil)
	for range 500 {
		if f.Do(t, "GET", "/imports/"+id, nil).Status == 404 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("not deleted")
}

func TestVersions(t *testing.T) {
	s := func(v string) *string { return &v }
	for _, tt := range []struct {
		world    *string
		template string
		accept   bool
		want     string
	}{
		{s("1.21"), "1.21", false, ""}, {s("1.21.0"), "1.21", false, ""}, {s("1.9.4"), "1.21", false, "world_upgrade_not_confirmed"},
		{s("1.21.4"), "26.1", false, "world_upgrade_not_confirmed"}, {s("26.1"), "1.21.11", true, "world_downgrade"},
		{s("1.21.10"), "1.21.9", true, "world_downgrade"}, {nil, "1.21", false, "world_upgrade_not_confirmed"}, {nil, "1.21", true, ""},
		{s("24w14a"), "1.21", false, "world_upgrade_not_confirmed"}, {s("1.21.4 Pre-Release 1"), "1.21.4", false, "world_upgrade_not_confirmed"},
	} {
		err := world{Path: "w", Version: tt.world}.loads(&tt.template, tt.accept, "the template")
		if (tt.want == "") != (err == nil) || err != nil && !hasCode(err, tt.want) {
			t.Errorf("%v on %s: %v", tt.world, tt.template, err)
		}
	}
}

// TestLargeWorld sends a world of almost 4 GB, the limit. It needs 4 GB of disk space:
//
//	CRAFTMATRIX_LARGE_TEST=1 go test -run TestLargeWorld -v ./internal/imports
func TestLargeWorld(t *testing.T) {
	if os.Getenv("CRAFTMATRIX_LARGE_TEST") == "" {
		t.Skip("CRAFTMATRIX_LARGE_TEST is not set")
	}
	f := start(t)
	const regions, region = 511, 8 << 20
	file, err := os.Create(filepath.Join(t.TempDir(), "world.zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	z := zip.NewWriter(file)
	w, _ := z.Create("world/level.dat")
	io.WriteString(w, level("1.21.4"))
	noise := make([]byte, region)
	for i := range noise {
		noise[i] = byte(rand.Uint32())
	}
	for i := range regions {
		w, _ := z.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("world/region/r.%d.0.mca", i), Method: zip.Store})
		w.Write(noise)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	size, _ := file.Seek(0, io.SeekEnd)
	id := f.create("world", int(size))

	begin := time.Now()
	parts, at := 0, int64(0)
	for at < size {
		var body io.Reader = io.NewSectionReader(file, at, size-at)
		if parts++; parts <= 3 { // the connection breaks after about 700 MB
			r, w := io.Pipe()
			go func(at int64) {
				io.Copy(w, io.NewSectionReader(file, at, 700<<20+12345))
				w.CloseWithError(errors.New("lost"))
			}(at)
			body = r
		}
		if parts > 100 {
			t.Fatal("no progress")
		}
		f.patch(id, int(at), body)
		status, n := f.head(id)
		if status != 200 {
			t.Fatal(status)
		}
		fmt.Sscan(n, &at)
	}
	t.Logf("uploaded %d MB in %d parts, %s", size>>20, parts, time.Since(begin).Round(time.Second))
	begin = time.Now()
	for f.Must(t, "GET", "/imports/"+id, nil)["state"] == "inspecting" {
		time.Sleep(100 * time.Millisecond)
	}
	f.wait(id, "ready")
	t.Logf("inspected in %s", time.Since(begin).Round(time.Second))
	begin = time.Now()
	n := counter(0)
	if err := f.agent.WriteTar(context.Background(), unpack.Request{UploadID: id, Software: "paper"}, &n); err != nil {
		t.Fatal(err)
	}
	if n < regions*region {
		t.Error("too few bytes:", n)
	}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	t.Logf("unpacked %d MB in %s, with %d MB of memory in all", n>>20, time.Since(begin).Round(time.Second), m.Sys>>20)
	if m.Sys > 200<<20 {
		t.Error("the archive seems to be held in memory")
	}
}

type counter int64

func (c *counter) Write(p []byte) (int, error) { *c += counter(len(p)); return len(p), nil }
