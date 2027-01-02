package updates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"craftmatrix/internal/hosts"
	"craftmatrix/internal/hosts/hoststest"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/apitest"
	"craftmatrix/internal/platform/db/dbtest"
	"craftmatrix/internal/platform/events"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/platform/secrets"
	"craftmatrix/pkg/enroll"
)

type obj = map[string]any

// standIn answers like the sites. The answers have their real shape.
type standIn struct {
	*httptest.Server
	mu      sync.Mutex
	answers map[string]string
	agents  map[string]bool
}

func newStandIn(t *testing.T) *standIn {
	x := &standIn{agents: map[string]bool{}}
	x.Server = httptest.NewServer(x)
	t.Cleanup(x.Close)
	x.answers = map[string]string{
		"/paper/projects/paper/versions": `{"versions":[
			{"version":{"id":"26.5-pre1"},"builds":[1]},
			{"version":{"id":"26.4.1","java":{"version":{"minimum":25}}},"builds":[72,93]},
			{"version":{"id":"26.4"},"builds":[]},
			{"version":{"id":"26.3.1"},"builds":[5]},
			{"version":{"id":"26.3"},"builds":[270,278]},
			{"version":{"id":"1.21.4"},"builds":[232]}]}`,
		"/paper/projects/paper/versions/26.4.1/builds/latest":   `{"id":93,"channel":"BETA"}`,
		"/paper/projects/paper/versions/26.3.1/builds/latest":   `{"id":5,"channel":"STABLE"}`,
		"/paper/projects/paper/versions/26.3/builds/latest":     `{"id":278,"channel":"STABLE"}`,
		"/paper/projects/paper/versions/1.21.4/builds/latest":   `{"id":232,"channel":"STABLE"}`,
		"/paper/projects/velocity/versions":                     `{"versions":[{"version":{"id":"4.4.2-SNAPSHOT"},"builds":[3]},{"version":{"id":"4.4.1"},"builds":[1]},{"version":{"id":"4.4.0"},"builds":[9]}]}`,
		"/paper/projects/velocity/versions/4.4.1/builds/latest": `{"id":1,"channel":"STABLE"}`,
		"/fabric/versions/game":                                 `[{"version":"26.4.1","stable":true},{"version":"26w40a","stable":false},{"version":"1.21.4","stable":true}]`,
		"/fabric/versions/loader":                               `[{"version":"0.21.0-beta.1","stable":false},{"version":"0.20.1","stable":true},{"version":"0.19.5","stable":true}]`,
		"/forge/promotions_slim.json":                           `{"promos":{"1.21.4-latest":"54.1.6","1.21.4-recommended":"54.1.3","1.21.10-latest":"60.1.0","1.21.11-latest":"61.0.8","1.21.10-recommended":"60.1.0"}}`,
		"/neoforge/neoforge":                                    `{"isSnapshot":false,"versions":["20.2.3-beta","20.2.93","21.0.167","21.1.9","21.1.219","21.1.77","21.9.16-beta","21.11.36-beta","21.11.42","0.25w14craftmine.5-beta","26.1.0.1-beta","26.1.0.5","26.1.2.0-alpha.4+pre-1","26.1.2.40"]}`,
		"/neoforge/forge":                                       `{"isSnapshot":false,"versions":["1.20.1-47.1.5","1.20.1-47.1.106","1.20.1-47.1.79","47.1.3"]}`,
		"/mojang/version_manifest_v2.json":                      `{"versions":[{"id":"26.3.1","url":"` + x.URL + `/mojang/26.3.1.json"},{"id":"1.8","url":"` + x.URL + `/mojang/1.8.json"}]}`,
		"/mojang/26.3.1.json":                                   `{"javaVersion":{"majorVersion":25}}`,
		"/bedrock/links": `{"result":{"links":[{"downloadType":"serverBedrockWindows","downloadUrl":"https://www.minecraft.net/bedrockdedicatedserver/bin-win/bedrock-server-1.26.71.1.zip"},
			{"downloadType":"serverBedrockLinux","downloadUrl":"https://www.minecraft.net/bedrockdedicatedserver/bin-linux/bedrock-server-1.26.71.1.zip"},
			{"downloadType":"serverBedrockPreviewLinux","downloadUrl":"https://www.minecraft.net/bedrockdedicatedserver/bin-linux-preview/bedrock-server-1.26.80.20.zip"}]}}`,
		"/mojang/1.8.json": `{}`,
		"/ghcr/token":      `{"token":"open"}`,
		"/ghcr/v2/" + ownImage + "/manifests/latest":     `{"config":{"digest":"sha256:release"}}`,
		"/ghcr/v2/" + ownImage + "/blobs/sha256:release": `{"config":{"Labels":{"org.opencontainers.image.version":"0.1.0"}}}`,
		"/ghcr/v2/" + ownImage + "/manifests/edge":       `{"manifests":[{"digest":"sha256:other","platform":{"os":"unknown"}},{"digest":"sha256:one","platform":{"os":"linux"}}]}`,
		"/ghcr/v2/" + ownImage + "/manifests/sha256:one": `{"config":{"digest":"sha256:config"}}`,
		"/ghcr/v2/" + ownImage + "/blobs/sha256:config":  `{"config":{"Labels":{"org.opencontainers.image.version":"0.1.0-dev.110"}}}`,
	}
	return x
}

func (x *standIn) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.agents[r.UserAgent()] = true
	a, ok := x.answers[r.URL.Path]
	switch {
	case !ok, strings.HasPrefix(r.URL.Path, "/ghcr/v2/") && r.Header.Get("Authorization") != "Bearer open":
		w.WriteHeader(404)
	case a == "":
		w.WriteHeader(503)
	default:
		fmt.Fprint(w, a)
	}
}

func (x *standIn) set(path, answer string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.answers[path] = answer
}

func (x *standIn) sites() Sites {
	return Sites{Paper: x.URL + "/paper", Fabric: x.URL + "/fabric", Forge: x.URL + "/forge", NeoForge: x.URL + "/neoforge", Mojang: x.URL + "/mojang", Bedrock: x.URL + "/bedrock", Registry: x.URL + "/ghcr"}
}

func show(t *testing.T, v any, err error) string {
	t.Helper()
	var e *httpapi.Error
	if errors.As(err, &e) {
		return e.Code
	}
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprint(v)
}

func check(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s:\n got %s\nwant %s", what, got, want)
	}
}

func TestSites(t *testing.T) {
	x := newStandIn(t)
	s, ctx := newSites(x.sites(), "CraftMatrix/test"), context.Background()
	for _, c := range []struct{ software, after, releases, newest string }{
		{"paper", "1.21.4", "[{26.4.1 false} {26.3.1 true} {26.3 true}]", "build 232"},
		{"paper", "26.3", "[{26.4.1 false} {26.3.1 true}]", "build 278"},
		{"fabric", "1.21.4", "[{26.4.1 true}]", "loader 0.20.1"},
		{"forge", "1.21.4", "[{1.21.11 false} {1.21.10 true}]", "54.1.3"},
		{"neoforge", "1.21", "[{26.1.2 true} {26.1 true} {1.21.11 true} {1.21.1 true}]", "21.0.167"},
		{"neoforge", "1.21.1", "[{26.1.2 true} {26.1 true} {1.21.11 true}]", "21.1.219"},
		{"neoforge", "26.1", "[{26.1.2 true}]", "26.1.0.5"},
		{"neoforge", "1.21.9", "[{26.1.2 true} {26.1 true} {1.21.11 true}]", ""},
		{"neoforge", "1.20.1", "[{26.1.2 true} {26.1 true} {1.21.11 true} {1.21.1 true} {1.21 true} {1.20.2 true}]", "47.1.106"},
		{"velocity", "", "[{4.4.1 true} {4.4.0 true}]", "4.4.1 build 1"},
		{"bedrock", "1.26.60.3", "[{1.26.71.1 true}]", ""},
		{"bedrock", "1.26.71.1", "[]", ""},
	} {
		all, err := s.releases(ctx, c.software, c.after)
		check(t, c.software+" releases", show(t, all, err), c.releases)
		b, _, err := s.newest(ctx, c.software, c.after)
		check(t, c.software+" newest", show(t, b.label(c.software), err), c.newest)
	}
	_, ok, err := s.newest(ctx, "paper", "1.2.3")
	check(t, "unknown version", show(t, ok, err), "false")
	n, err := s.java(ctx, "26.3.1")
	check(t, "java", show(t, n, err), "25")
	n, err = s.java(ctx, "1.8")
	check(t, "old java", show(t, n, err), "8")
	n, err = s.java(ctx, "99.1")
	check(t, "no such version", show(t, n, err), "unsupported_software")
	v, err := s.ownLatest(ctx, "0.1.0-dev.99")
	check(t, "own version on main", show(t, v, err), "0.1.0-dev.110")
	v, err = s.ownLatest(ctx, "0.0.9")
	check(t, "own release", show(t, v, err), "0.1.0")

	x.set("/fabric/versions/game", "")
	_, err = s.releases(ctx, "fabric", "")
	check(t, "remembered", show(t, "yes", err), "yes")
	s.forget()
	_, err = s.releases(ctx, "fabric", "")
	check(t, "silent", show(t, "", err), "source_unavailable")
	x.set("/fabric/versions/game", "<html>")
	_, err = s.releases(ctx, "fabric", "")
	check(t, "not JSON", show(t, "", err), "source_unavailable")
	check(t, "user agent", fmt.Sprint(x.agents), "map[CraftMatrix/test:true]")
}

func TestManifests(t *testing.T) {
	for _, c := range [][3]string{
		{"paper", `{"@type":"x","timestamp":"2026-12-01T00:00:00Z","files":["a.jar"],"minecraftVersion":"26.3","project":"paper","build":278}`, "26.3 build 278"},
		{"fabric", `{"origin":{"game":"26.3","loader":"0.20.1","installer":"2.0.1"},"launcherPath":"x"}`, "26.3 loader 0.20.1"},
		{"forge", `{"minecraftVersion":"1.20.1","forgeVersion":"47.4.0"}`, "1.20.1 47.4.0"},
		{"forge", `{"minecraftVersion":"1.20.1","forgeVersion":"1.20.1-47.4.0"}`, "1.20.1 47.4.0"},
		{"neoforge", `{"minecraftVersion":"1.21.1","forgeVersion":"21.1.219","serverEntry":"run.sh"}`, "1.21.1 21.1.219"},
		{"paper", `{"minecraftVersion":"26.3"}`, ""},
		{"paper", `nonsense`, ""},
	} {
		b, ok := readManifest(c[0], []byte(c[1]))
		got := ""
		if ok {
			got = b.Version + " " + b.label(c[0])
		}
		check(t, c[1], got, c[2])
	}
}

func TestOwnVersion(t *testing.T) {
	for _, c := range []struct {
		latest, installed string
		want              bool
	}{
		{"0.1.0-dev.110", "0.1.0-dev.99", true}, {"0.1.0-dev.99", "0.1.0-dev.110", false}, {"0.1.0", "0.1.0-dev.110", true},
		{"0.1.0", "0.1.0", false}, {"", "0.1.0", false}, {"0.2.0", "dev", false}, {"0.0.0", "0.1.0", false},
	} {
		if newerThan(c.latest, c.installed) != c.want {
			t.Error(c)
		}
	}
}

// fakePlugins stands in for M9. Every server has two updates, except done.
type fakePlugins struct {
	mu     sync.Mutex
	done   string
	silent []string
	pack   string // the newest version of every modpack, if there is a newer one
}

func (p *fakePlugins) Updates(_ context.Context, id string) (int, []string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if id == p.done || len(p.silent) > 0 {
		return 0, p.silent, nil
	}
	return 2, nil, nil
}

func (p *fakePlugins) ModpackUpdate(context.Context, string) (*lifecycle.PluginUpdate, string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.silent) > 0 {
		return nil, p.silent[0], nil
	}
	if p.pack == "" {
		return nil, "", nil
	}
	return &lifecycle.PluginUpdate{VersionID: "two", VersionName: p.pack}, "", nil
}

func (p *fakePlugins) set(done string, silent ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done, p.silent = done, silent
}

func (p *fakePlugins) setPack(version string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pack = version
}

func TestUpdates(t *testing.T) {
	t.Parallel()
	pool, hub, x := dbtest.New(t), events.NewHub(), newStandIn(t)
	ctx, cancel := context.WithCancel(context.Background())
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	box, _ := secrets.NewBox(make([]byte, 32))
	ca, err := enroll.NewCA()
	must(err)
	inventory, err := hosts.New(hosts.Config{Pool: pool, Box: box, CA: ca, Hub: hub, PublicURL: "https://panel.example", Install: hoststest.Files(),
		PollEvery: 100 * time.Millisecond, EnrollEvery: 100 * time.Millisecond, OfflineAfter: 3 * time.Second})
	must(err)
	user := httpapi.User{Name: "root", Role: "admin"}
	must(pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, role) VALUES ('root', 'x', 'admin') RETURNING id`).Scan(&user.ID))
	auth := apitest.Auth{User: user}
	runner, err := jobs.New(jobs.Config{Pool: pool, Hub: hub, Agents: inventory, Auth: auth, RetryEvery: 50 * time.Millisecond, OfflineAfter: time.Second})
	must(err)
	addons := &fakePlugins{}
	s := New(Config{Pool: pool, Hub: hub, Agents: inventory, Plugins: addons, Version: "0.1.0-dev.100", UserAgent: "CraftMatrix/test", Sites: x.sites(),
		FirstAfter: time.Hour, Tick: 100 * time.Millisecond})
	servers := lifecycle.New(lifecycle.Config{Pool: pool, Box: box, Hub: hub, Runner: runner, Agents: inventory, Versions: s, CheckEvery: time.Hour})
	inventory.Observe(servers.Observe)
	inventory.OnOnline(runner.HostOnline)
	srv, err := httpapi.New(httpapi.Config{Auth: auth})
	must(err)
	for _, h := range []map[string]httpapi.Handler{inventory.Handlers(), runner.Handlers(), servers.Handlers(), s.Handlers()} {
		srv.Handle(h)
	}
	h, err := srv.Build()
	must(err)
	c := apitest.Serve(t, h).Client()
	var wg sync.WaitGroup
	for _, run := range []func(context.Context){inventory.Run, hub.Run, servers.Run, s.Run, func(ctx context.Context) {
		if err := runner.Run(ctx); err != nil {
			t.Error(err)
		}
	}} {
		wg.Go(func() { run(ctx) })
	}
	t.Cleanup(func() { cancel(); wg.Wait() })

	port := hoststest.FreePort(t)
	out := c.Must(t, "POST", "/hosts", obj{"name": "one", "agent_address": "127.0.0.1", "agent_port": port, "network_mode": "shared", "private_address": "10.0.0.1"})
	host := out["host"].(obj)["id"].(string)
	agent := hoststest.Start(t, port, out["token"].(string))
	read := func(sql, id string) (out string) {
		must(pool.QueryRow(ctx, sql, id).Scan(&out))
		return out
	}
	hoststest.Eventually(t, "host to be online", func() bool { return read(`SELECT status FROM hosts WHERE id = $1`, host) == "online" })
	names := map[string]string{}
	ended := func(j any) {
		t.Helper()
		hoststest.Eventually(t, "job to succeed", func() bool {
			return read(`SELECT state FROM jobs WHERE id = $1`, j.(obj)["id"].(string)) == "succeeded"
		})
	}
	var lobby string
	hoststest.Eventually(t, "first templates", func() bool { return len(c.Must(t, "GET", "/templates", nil)["items"].([]any)) == 3 })
	for _, x := range c.Must(t, "GET", "/templates", nil)["items"].([]any) {
		body := obj{"name": "lobby", "template_id": x.(obj)["id"], "host_id": host, "exposure": "proxy_only", "eula_accepted": true, "memory_mb": 1024}
		if x.(obj)["kind"] == "proxy" {
			body["name"], body["exposure"], body["host_port"] = "proxy", "direct", 25565
		} else if x.(obj)["software"] == "bedrock" { // it has the newest version, and nothing else to update
			body["name"], body["exposure"], body["host_port"] = "pocket", "direct", 19132
		}
		out := c.Must(t, "POST", "/instances", body)
		ended(out["job"])
		id := out["instance"].(obj)["id"].(string)
		names[id] = body["name"].(string)
		if names[id] == "lobby" {
			lobby = id
		}
	}

	// text shows the list as "lobby 26.3.1 (build 270 > build 278) 2".
	text := func(v obj) string {
		list := []string{}
		for _, x := range v["instances"].([]any) {
			i := x.(obj)
			s := names[i["instance_id"].(string)]
			if i["minecraft_version"] != nil {
				s += " " + i["minecraft_version"].(string)
			}
			if b, ok := i["software"].(obj); ok {
				s += fmt.Sprintf(" (%s > %s)", b["current"], b["latest"])
			}
			if p, ok := i["modpack"].(obj); ok {
				s += fmt.Sprint(" pack ", p["version_name"])
			}
			list = append(list, fmt.Sprint(s, " ", i["plugins"]))
		}
		own := v["control_plane"].(obj)
		return fmt.Sprintf("%s; %v %v; %v", strings.Join(list, ", "), own["version"], own["latest"], v["unavailable"])
	}
	v := c.Must(t, "GET", "/updates", nil)
	check(t, "before the first check", text(v)+fmt.Sprint(v["checked_at"], v["checking"]), "; 0.1.0-dev.100 <nil>; []<nil> false")
	feed, stop := hub.Subscribe()
	defer stop()
	recheck := func() string {
		t.Helper()
		before := c.Must(t, "GET", "/updates", nil)["checked_at"]
		if v := c.Must(t, "POST", "/updates/check", nil); v["checking"] != true && v["checked_at"] == before { // it can be over already
			t.Error("not checking")
		}
		hoststest.Eventually(t, "check to end", func() bool {
			v = c.Must(t, "GET", "/updates", nil)
			return v["checking"] == false && v["checked_at"] != before
		})
		return text(v)
	}
	check(t, "first check", recheck(), "lobby 26.3.1 (build 270 > build 278) 2, proxy (4.4.0 build 9 > 4.4.1 build 1) 2; 0.1.0-dev.100 0.1.0-dev.110; []")
	hoststest.Eventually(t, "event", func() bool {
		for {
			select {
			case e := <-feed:
				var in obj
				if e.Name == "updates" && json.Unmarshal(e.Data, &in) == nil && in["checked_at"] != nil {
					return true
				}
			default:
				return false
			}
		}
	})

	versions := func(id string) string {
		return fmt.Sprint(c.Must(t, "GET", "/instances/"+id+"/versions", nil)["items"])
	}
	check(t, "versions", versions(lobby), "[map[stable:false version:26.4.1] map[stable:true version:26.3.1]]")
	for id, name := range names {
		if name == "proxy" {
			check(t, "versions of a proxy", versions(id), "[]")
		}
	}

	// A server from a modpack keeps its versions.
	_, err = pool.Exec(ctx, `INSERT INTO volume_modpacks (volume_id, source, project_id, version_id, loader_version)
		SELECT volume_id, 'modrinth', 'a', 'b', '1' FROM instances WHERE id = $1`, lobby)
	must(err)
	check(t, "versions of a modpack", versions(lobby), "[]")
	check(t, "updates of a modpack", text(c.Must(t, "GET", "/updates", nil)), "lobby 2, proxy (4.4.0 build 9 > 4.4.1 build 1) 2; 0.1.0-dev.100 0.1.0-dev.110; []")
	addons.setPack("2.0")
	check(t, "a newer modpack", recheck(), "lobby pack 2.0 2, proxy (4.4.0 build 9 > 4.4.1 build 1) 2; 0.1.0-dev.100 0.1.0-dev.110; []")
	addons.setPack("") // first, because servers are also checked in the background
	_, err = pool.Exec(ctx, `UPDATE volume_modpacks SET version_id = 'two'`)
	must(err)
	check(t, "after its update", text(c.Must(t, "GET", "/updates", nil)), "lobby 2, proxy (4.4.0 build 9 > 4.4.1 build 1) 2; 0.1.0-dev.100 0.1.0-dev.110; []")
	_, err = pool.Exec(ctx, `DELETE FROM volume_modpacks`)
	must(err)

	// A restart installs the build, and a version change the version.
	addons.set(lobby)
	ended(c.Must(t, "POST", "/instances/"+lobby+"/restart", obj{"warning_seconds": 0}))
	after := func(want string) {
		t.Helper()
		got := ""
		defer func() {
			if t.Failed() {
				t.Log("got ", got)
			}
		}()
		hoststest.Eventually(t, want, func() bool {
			got = text(c.Must(t, "GET", "/updates", nil))
			return strings.HasPrefix(got, want+";")
		})
	}
	after("lobby 26.3.1 0, proxy (4.4.0 build 9 > 4.4.1 build 1) 2")
	// The host reports the end of the restart a moment after its job.
	hoststest.Eventually(t, "lobby to run", func() bool { return c.Must(t, "GET", "/instances/"+lobby, nil)["state"] == "running" })
	c.Must(t, "PUT", "/instances/"+lobby+"/version", obj{"minecraft_version": "26.3.1", "accept_world_upgrade": true, "warning_seconds": 0})
	after("proxy (4.4.0 build 9 > 4.4.1 build 1) 2")

	// What was known stays when a site or a host does not answer.
	addons.set(lobby, "Hangar")
	x.set("/paper/projects/velocity/versions", "")
	x.set("/ghcr/token", "")
	agent.Stop()
	hoststest.Eventually(t, "host to be offline", func() bool { return read(`SELECT status FROM hosts WHERE id = $1`, host) == "offline" })
	check(t, "silent sites", recheck(), "proxy (4.4.0 build 9 > 4.4.1 build 1) 2; 0.1.0-dev.100 0.1.0-dev.110; [CraftMatrix Hangar PaperMC]")
}
