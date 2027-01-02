package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"craftmatrix/internal/hosts"
	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/hosts/hoststest"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/apitest"
	"craftmatrix/internal/platform/db/dbtest"
	"craftmatrix/internal/platform/events"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/platform/secrets"
	"craftmatrix/pkg/enroll"

	"github.com/jackc/pgx/v5"
)

// fixture is a control plane without M1, with M3, a real mock agent and
// stand-ins for the three sites.
type fixture struct {
	*apitest.Client
	*Service
	sites     *standIn
	agent     *hoststest.Agent
	host      string
	servers   *lifecycle.Service
	templates map[string]string // by software
}

func setup(t *testing.T) *fixture {
	t.Helper()
	t.Parallel()
	pool, hub := dbtest.New(t), events.NewHub()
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
		PollEvery: 100 * time.Millisecond, EnrollEvery: 100 * time.Millisecond, OfflineAfter: 10 * time.Second})
	must(err)
	user := httpapi.User{Name: "root", Role: "admin"}
	must(pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, role) VALUES ('root', 'x', 'admin') RETURNING id`).Scan(&user.ID))
	auth := apitest.Auth{User: user}
	runner, err := jobs.New(jobs.Config{Pool: pool, Hub: hub, Agents: inventory, Auth: auth, RetryEvery: 50 * time.Millisecond, OfflineAfter: 10 * time.Second})
	must(err)
	f := &fixture{sites: newStandIn(t), templates: map[string]string{}}
	f.Service, err = New(Config{Pool: pool, Box: box, Hub: hub, Runner: runner, Agents: inventory, Dir: t.TempDir(), UserAgent: "CraftMatrix/test", PlayerURL: "http://panel.example"})
	must(err)
	f.sites.use(f.Service)
	servers := lifecycle.New(lifecycle.Config{Pool: pool, Box: box, Hub: hub, Runner: runner, Agents: inventory, Mods: f.Service, Plugins: f.Service, Started: f.Started, CheckEvery: time.Hour,
		Versions: fakeVersions{}, Modpacks: f.Service})
	f.servers, f.Servers, f.Settings = servers, servers, servers
	inventory.OnRemove(runner.HostRemoved)
	inventory.OnRemove(servers.HostRemoved)
	inventory.Observe(servers.Observe)
	inventory.Observe(f.Observe)
	inventory.OnOnline(runner.HostOnline)
	srv, err := httpapi.New(httpapi.Config{Auth: auth})
	must(err)
	for _, h := range []map[string]httpapi.Handler{inventory.Handlers(), runner.Handlers(), servers.Handlers(), f.Handlers()} {
		srv.Handle(h)
	}
	for _, streams := range []map[string]httpapi.Stream{f.Streams(), servers.Streams()} {
		for op, h := range streams {
			srv.HandleStream(op, h)
		}
	}
	h, err := srv.Build()
	must(err)
	f.Client = apitest.Serve(t, h).Client()
	var wg sync.WaitGroup
	for _, run := range []func(context.Context){inventory.Run, hub.Run, servers.Run, func(ctx context.Context) {
		if err := runner.Run(ctx); err != nil {
			t.Error(err)
		}
	}} {
		wg.Go(func() { run(ctx) })
	}
	t.Cleanup(func() { cancel(); wg.Wait() })

	hoststest.Eventually(t, "first templates", func() bool { return len(f.list(t, "/templates")) == 3 })
	for _, x := range f.list(t, "/templates") {
		if x["kind"] == "proxy" {
			f.templates["velocity"] = x["id"].(string)
			continue
		}
		if x["software"] == "bedrock" {
			f.templates["bedrock"] = x["id"].(string)
			continue
		}
		for _, software := range []string{"paper", "fabric", "forge", "neoforge"} {
			f.templates[software] = f.Must(t, "POST", "/templates", obj{"name": software, "kind": "server", "software": software, "minecraft_version": mc,
				"image_id": x["image_id"], "memory_mb": 1024})["id"].(string)
		}
	}
	port := hoststest.FreePort(t)
	out := f.Must(t, "POST", "/hosts", obj{"name": "one", "agent_address": "127.0.0.1", "agent_port": port, "network_mode": "shared", "private_address": "10.0.0.1"})
	f.host = out["host"].(obj)["id"].(string)
	f.agent = hoststest.Start(t, port, out["token"].(string))
	hoststest.Eventually(t, "host to be online", func() bool { return f.sql(t, `SELECT status FROM hosts WHERE id = $1`, f.host) == "online" })
	return f
}

func (f *fixture) list(t *testing.T, path string) (out []obj) {
	t.Helper()
	for _, x := range f.Must(t, "GET", path, nil)["items"].([]any) {
		out = append(out, x.(obj))
	}
	return out
}

func (f *fixture) sql(t *testing.T, sql string, args ...any) (s string) {
	t.Helper()
	if err := f.Pool.QueryRow(context.Background(), sql, args...).Scan(&s); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return s
}

func (f *fixture) deploy(t *testing.T, name, software string, more obj) string {
	t.Helper()
	b := obj{"name": name, "template_id": f.templates[software], "host_id": f.host, "exposure": "proxy_only", "eula_accepted": true, "memory_mb": 1024}
	for k, v := range more {
		b[k] = v
	}
	out := f.Must(t, "POST", "/instances", b)
	if out["batch"] != nil {
		check(t, "deploy "+name, f.batch(t, out["batch"]), "succeeded")
	} else {
		check(t, "deploy "+name, f.job(t, out["job"]), "succeeded")
	}
	id := out["instance"].(obj)["id"].(string)
	f.state(t, id, "running")
	return id
}

// state waits until the host has reported a state after the last job. A report
// from during the job can still be stored right after its end.
func (f *fixture) state(t *testing.T, id, state string) {
	t.Helper()
	hoststest.Eventually(t, "instance to be "+state, func() bool {
		return f.Must(t, "GET", "/instances/"+id, nil)["state"] == state && f.sql(t, `SELECT (observed_at > coalesce(
			(SELECT max(finished_at) FROM jobs WHERE instance_id = $1), '-infinity'))::text FROM instances WHERE id = $1`, id) == "true"
	})
}

func (f *fixture) job(t *testing.T, j any) (out string) {
	t.Helper()
	hoststest.Eventually(t, "job to end", func() bool {
		out = f.sql(t, `SELECT concat_ws(' ', CASE WHEN finished_at IS NULL THEN '...' END, state, error_code) FROM jobs WHERE id = $1`, j.(obj)["id"])
		return !strings.HasPrefix(out, "...")
	})
	return out
}

func (f *fixture) batch(t *testing.T, b any) (out string) {
	t.Helper()
	hoststest.Eventually(t, "batch to end", func() bool {
		out = f.sql(t, `SELECT concat_ws(' ', state, rollback) FROM job_batches WHERE id = $1`, b.(obj)["id"])
		return !strings.HasPrefix(out, "running")
	})
	return out
}

func (f *fixture) do(t *testing.T, want, method, path string, body any) {
	t.Helper()
	check(t, method+" "+path, f.job(t, f.Must(t, method, path, body)), want)
}

func check[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if a, b := fmt.Sprint(got), fmt.Sprint(want); a != b {
		t.Fatalf("%s:\n got %s\nwant %s", what, a, b)
	}
}

func change1(action, source, project, version string) obj {
	o := obj{"action": action, "source": source, "project_id": project}
	if version != "" {
		o["version_id"] = version
	}
	return o
}

func changes(list ...obj) obj { return obj{"changes": list} }

func now(o obj) obj { o["restart"] = true; return o }

// text shows a list as "name version", with marks for off (-), locked (!) and
// an available update (>).
func text(list any) string {
	out := []string{}
	for _, x := range list.([]any) {
		p := x.(obj)
		s := fmt.Sprint(p["name"], " ", p["version_id"])
		if p["enabled"] == false {
			s = "-" + s
		}
		if p["locked"] == true {
			s += "!"
		}
		if p["update"] != nil {
			s += ">" + p["update"].(obj)["version_id"].(string)
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}

// plugins shows what runs, and after a bar what is staged or failed.
func (f *fixture) plugins(t *testing.T, id string) string {
	t.Helper()
	v := f.Must(t, "GET", "/instances/"+id+"/plugins", nil)
	s := text(v["items"])
	if p, ok := v["staged"].(obj); ok {
		s += " | " + p["state"].(string) + ": " + text(p["items"])
	}
	return s
}

// onHost lists the files that the agent uses now.
func (f *fixture) onHost(t *testing.T, id string) string {
	t.Helper()
	c, err := f.Agents.Client(context.Background(), f.host)
	if err != nil {
		t.Fatal(err)
	}
	var in struct {
		Items []struct {
			Name string `json:"file_name"`
		} `json:"items"`
	}
	if err := c.Call(context.Background(), "GET", "/instances/"+id+"/plugin-files", nil, &in); err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, i := range in.Items {
		out = append(out, i.Name)
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

func (f *fixture) key(t *testing.T) {
	t.Helper()
	f.Must(t, "PUT", "/plugin-sources/curseforge", obj{"enabled": true, "api_key": goodKey})
}

func names(list any) string {
	out := []string{}
	for _, x := range list.([]any) {
		out = append(out, x.(obj)["name"].(string))
	}
	return strings.Join(out, " ")
}

func TestBrowse(t *testing.T) {
	f := setup(t)
	f.key(t)
	id := f.deploy(t, "lobby", "paper", nil)
	at := "/instances/" + id + "/plugins/search"
	// all reads every page, and counts them.
	all := func(query string) (found string, pages int) {
		t.Helper()
		var out []string
		for cursor := ""; ; {
			r := f.Must(t, "GET", at+"?"+query+cursor, nil)
			pages++
			if s := names(r["items"]); s != "" {
				out = append(out, s)
			}
			next, ok := r["next_cursor"].(string)
			if !ok {
				return strings.Join(out, " "), pages
			}
			if pages > 20 {
				t.Fatal("the pages do not end")
			}
			cursor = "&cursor=" + next
		}
	}
	const byDownload = "ViaVersion WorldEdit LuckPerms ViaBackwards NoTools WorldGuard Elsewhere Rival"
	found, pages := all("")
	check(t, "most downloaded", found, byDownload)
	check(t, "pages", pages, 1)
	check(t, "relevance without a text", names(f.Must(t, "GET", at+"?sort=relevance", nil)["items"]), byDownload)
	check(t, "last updated", names(f.Must(t, "GET", at+"?sort=updated", nil)["items"]),
		"ViaBackwards Rival NoTools WorldGuard Elsewhere LuckPerms ViaVersion WorldEdit")
	check(t, "sorted search", names(f.Must(t, "GET", at+"?q=l&sort=downloads", nil)["items"]), "WorldEdit LuckPerms NoTools WorldGuard Elsewhere Rival")
	first := f.Must(t, "GET", at+"?sort=updated", nil)["items"].([]any)[0].(obj)
	check(t, "date", fmt.Sprint(first["updated_at"]), "2026-02-09T00:00:00Z")

	// The order holds across pages, and nothing is lost or shown twice.
	f.sites.set(func() { f.sites.page = 1 })
	for _, w := range []*web{f.hangar.web, f.modrinth.web} {
		w.mu.Lock()
		clear(w.saved)
		w.mu.Unlock()
	}
	found, pages = all("sort=downloads")
	check(t, "in pages", found, byDownload)
	if pages < 3 {
		t.Error("pages:", pages)
	}
	f.sites.set(func() { f.sites.page = 0 })

	r := f.Must(t, "GET", at+"?category=admin-tools", nil)
	check(t, "admin", names(r["items"]), "LuckPerms NoTools Elsewhere Rival")
	check(t, "unavailable", len(r["unavailable"].([]any)), 0)
	r = f.Must(t, "GET", at+"?category=protection", nil)
	check(t, "protection", names(r["items"]), "WorldGuard")
	check(t, "unavailable", fmt.Sprint(r["unavailable"]), "[map[reason:no_category source:modrinth]]")
	check(t, "world", names(f.Must(t, "GET", at+"?category=world-generation&source=curseforge", nil)["items"]), "WorldEdit")
	r = f.Must(t, "GET", at+"?category=performance&source=hangar", nil)
	check(t, "performance", fmt.Sprint(r["items"], r["unavailable"]), "[] [map[reason:no_category source:hangar]]")
	f.Fails(t, "invalid_request", "GET", at+"?category=nonsense", nil)
	f.Fails(t, "invalid_request", "GET", at+"?sort=nonsense", nil)
}

func TestBrowseWithoutServer(t *testing.T) {
	f := setup(t)
	f.key(t)
	found := func(query string) string {
		t.Helper()
		return names(f.Must(t, "GET", "/projects?"+query, nil)["items"])
	}
	check(t, "plugins", found("kind=plugin"), "ViaVersion WorldEdit LuckPerms ViaBackwards NoTools WorldGuard Elsewhere Rival")
	check(t, "for a proxy", found("kind=plugin&software=velocity&source=hangar&minecraft_version="+mc), "ViaVersion ViaBackwards Elsewhere")
	check(t, "one version", found("kind=plugin&q=worldg&minecraft_version="+mc), "WorldGuard")
	check(t, "mods are not on Hangar", found("kind=mod&source=hangar"), "")
	check(t, "data packs", found("kind=data_pack"), "Tree Feller Terralith")
	check(t, "resource packs", found("kind=resource_pack"), "Faithful Fresh Animations")
	check(t, "shaders", found("kind=shader"), "Complementary")
	check(t, "shaders with bloom", found("kind=shader&category=bloom"), "Complementary")
	check(t, "shaders without it", found("kind=shader&category=pbr"), "")
	// CurseForge only tells the ids of its other kinds when asked.
	check(t, "customization", found("kind=customization"), "Better Recipes")
	check(t, "recipes", found("kind=customization&category=recipes"), "Better Recipes")
	check(t, "scripts", found("kind=customization&category=scripts"), "")
	r := f.Must(t, "GET", "/projects?kind=shader&category=bloom", nil)
	check(t, "unavailable", fmt.Sprint(r["unavailable"]), "[map[reason:no_category source:curseforge]]")

	first := f.Must(t, "GET", "/project-categories?kind=plugin", nil)["items"].([]any)[0].(obj)
	check(t, "a category", fmt.Sprint(first), "map[curseforge_url:https://www.curseforge.com/minecraft/search?categories=admin-tools&class=bukkit-plugins group:<nil> id:admin-tools mcpedl_url:<nil> name:Admin tools sources:[hangar modrinth curseforge]]")
	for _, query := range []string{"", "kind=world", "kind=mod&category=protection", "kind=shader&software=paper", "kind=mod&software=paper", "kind=plugin&software=fabric", "kind=plugin&software=bedrock", "kind=data_pack&software=paper", "kind=mod&minecraft_version=new"} {
		f.Fails(t, "invalid_request", "GET", "/projects?"+query, nil)
	}
}

// left counts files that were not deleted. The directory of the pictures stays.
func (f *fixture) left() (n int) {
	all, _ := os.ReadDir(f.Dir)
	for _, x := range all {
		if !x.IsDir() {
			n++
		}
	}
	return n
}

func TestPictures(t *testing.T) {
	f := setup(t)
	f.key(t)
	id := f.deploy(t, "lobby", "paper", nil)
	picture := func(name string) string {
		t.Helper()
		for _, x := range f.Must(t, "GET", "/instances/"+id+"/plugins/search", nil)["items"].([]any) {
			if x.(obj)["name"] == name {
				s, _ := x.(obj)["picture_url"].(string)
				return strings.TrimPrefix(s, "/api/v1")
			}
		}
		t.Fatal("no", name)
		return ""
	}
	at := func(address string) string { return "/plugin-pictures?" + url.Values{"address": {address}}.Encode() }
	check(t, "without a picture", picture("LuckPerms"), "")

	hangar := picture("ViaVersion")
	for range 2 {
		r := f.Do(t, "GET", hangar, nil)
		check(t, "status", r.Status, 200)
		check(t, "type", r.Header.Get("Content-Type"), "image/png")
		check(t, "browser", r.Header.Get("Cache-Control"), "private, max-age=604800")
	}
	check(t, "asked once", f.sites.count("pictures"), 1)
	f.sites.set(func() { f.sites.pictures["ok.png"] = nil })
	check(t, "kept when the site is down", f.Do(t, "GET", hangar, nil).Status, 200)

	// Nothing of CurseForge may be kept.
	curse := picture("WorldEdit")
	f.Fails(t, "not_found", "GET", curse, nil)
	f.sites.set(func() { f.sites.pictures["ok.png"] = []byte("GIF89a picture") })
	r := f.Do(t, "GET", curse, nil)
	check(t, "type", r.Header.Get("Content-Type"), "image/gif")
	check(t, "browser", r.Header.Get("Cache-Control"), "no-store")
	kept := func() int { all, _ := os.ReadDir(f.files.pictures()); return len(all) }
	check(t, "kept", kept(), 1)

	f.Fails(t, "not_found", "GET", at(f.sites.URL+"/pictures/bad.svg"), nil)
	f.Fails(t, "not_found", "GET", at(f.sites.URL+"/pictures/big.png"), nil)
	before := f.sites.count("")
	for _, address := range []string{"http://10.0.0.1/ok.png", "http://127.0.0.1.example/ok.png", "file:///etc/passwd", "https://example.com/ok.png", "x"} {
		f.Fails(t, "invalid_request", "GET", at(address), nil)
	}
	check(t, "requests", f.sites.count(""), before)

	// Old pictures go first when there are too many.
	if err := f.files.keepPicture(f.files.pictures()+"/old", make([]byte, 100)); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(f.files.pictures()+"/old", time.Time{}, time.Now().Add(-time.Hour))
	f.files.cleanPictures(time.Now().Add(-2*time.Hour), 1000)
	check(t, "kept", kept(), 2)
	f.files.cleanPictures(time.Now().Add(-2*time.Hour), 100)
	check(t, "kept", kept(), 1)
	f.files.cleanPictures(time.Now().Add(time.Hour), 1000)
	check(t, "kept", kept(), 0)
}

func TestSourcesAndSearch(t *testing.T) {
	f := setup(t)
	id := f.deploy(t, "lobby", "paper", nil)
	search := "/instances/" + id + "/plugins/search?q="

	// CurseForge asks for a key, and only a good one is saved.
	r := f.Must(t, "GET", search+"l", nil)
	check(t, "found", names(r["items"]), "Elsewhere LuckPerms Rival")
	check(t, "without a key", fmt.Sprint(r["unavailable"]), "[map[reason:key_missing source:curseforge]]")
	f.Fails(t, "source_key_missing", "GET", search+"world&source=curseforge", nil)
	f.Fails(t, "source_key_missing", "GET", "/instances/"+id+"/plugins/versions?source=curseforge&project_id=21", nil)
	f.Fails(t, "source_key_rejected", "PUT", "/plugin-sources/curseforge", obj{"enabled": true, "api_key": "bad"})
	f.Fails(t, "source_key_rejected", "PUT", "/plugin-sources/curseforge", obj{"enabled": true, "api_key": "a\nb"})
	f.Fails(t, "invalid_request", "PUT", "/plugin-sources/hangar", obj{"enabled": true, "api_key": "x"})
	check(t, "key", fmt.Sprint(f.list(t, "/plugin-sources")[2]["key_set"]), "false")
	for key, want := range map[string]string{
		"12345678-aaaa-4bbb-8ccc-123456789012":          "site for authors",
		"$2a$10$short":                                  "this one has 12",
		"$2a$10$" + strings.Repeat("aB3./", 10) + "xyz": "looks complete",
	} {
		out := f.Fails(t, "source_key_rejected", "PUT", "/plugin-sources/curseforge", obj{"enabled": true, "api_key": key}).Body
		if text := fmt.Sprint(out); !strings.Contains(text, want) || strings.Contains(text, key) {
			t.Errorf("%s: %v", key, out)
		}
	}
	for _, key := range []string{"\"" + goodKey + "\"", " '" + goodKey + "'\n", strings.ReplaceAll(goodKey, "$", "$$"), strings.ReplaceAll(goodKey, "$", `\$`)} {
		f.Must(t, "PUT", "/plugin-sources/curseforge", obj{"enabled": true, "api_key": key})
	}
	// CurseForge can know a key and still refuse to search with it.
	f.sites.set(func() { f.sites.noSearch = true })
	if out := f.Fails(t, "source_key_rejected", "PUT", "/plugin-sources/curseforge", obj{"enabled": true, "api_key": goodKey}).Body; !strings.Contains(fmt.Sprint(out), "refuses to search") {
		t.Error("a key that may not search:", out)
	}
	f.sites.set(func() { f.sites.noSearch = false })
	f.key(t)
	check(t, "key", fmt.Sprint(f.list(t, "/plugin-sources")[2]["key_set"]), "true")
	check(t, "key in clear text", f.sql(t, `SELECT (SELECT count(*) FROM plugin_sources WHERE position($1::bytea IN api_key_enc) > 0) + (SELECT count(*) FROM audit_events WHERE details::text LIKE '%' || $2 || '%')`,
		[]byte(goodKey), goodKey), "0")
	tried := f.sites.count("curseforge /mods/search")
	check(t, "found", names(f.Must(t, "GET", search+"world&source=curseforge", nil)["items"]), "WorldEdit WorldGuard")
	f.Must(t, "GET", search+"world&source=curseforge", nil)
	if n := f.sites.count("curseforge /mods/search") - tried; n != 2 {
		t.Error("CurseForge answers must not be cached, but there were requests:", n)
	}
	f.Must(t, "GET", search+"luck&source=modrinth", nil)
	f.Must(t, "GET", search+"luck&source=modrinth", nil)
	if n := f.sites.count("modrinth /search"); n != 2 { // one of them above
		t.Error("requests to Modrinth:", n)
	}

	// A key that stopped working, and a source that is down or turned off.
	f.sites.set(func() { f.sites.key = "changed" })
	f.Fails(t, "source_key_rejected", "GET", search+"world&source=curseforge", nil)
	f.sites.set(func() { f.sites.down["hangar"] = 500 })
	r = f.Must(t, "GET", search+"i", nil)
	check(t, "unavailable", fmt.Sprint(r["unavailable"]), "[map[reason:no_answer source:hangar] map[reason:key_rejected source:curseforge]]")
	f.Fails(t, "source_unavailable", "GET", search+"via2&source=hangar", nil)
	f.Must(t, "PUT", "/plugin-sources/hangar", obj{"enabled": false})
	f.Fails(t, "source_unavailable", "GET", search+"via&source=hangar", nil)
	check(t, "unavailable", len(f.Must(t, "GET", search+"i", nil)["unavailable"].([]any)), 1)

	// Told to slow down, we do not ask again before the time is over.
	f.sites.set(func() { f.sites.down["modrinth"], f.sites.header = 429, http.Header{"X-Ratelimit-Reset": {"40"}} })
	res := f.Fails(t, "rate_limited", "GET", search+"new&source=modrinth", nil)
	if s := res.Header.Get("Retry-After"); s != "40" {
		t.Error("Retry-After:", s)
	}
	before := f.sites.count("modrinth")
	f.sites.set(func() { delete(f.sites.down, "modrinth") })
	f.Fails(t, "rate_limited", "GET", search+"newer&source=modrinth", nil)
	check(t, "requests while paused", f.sites.count("modrinth"), before)
	f.sites.set(func() {
		if len(f.sites.agents) != 1 || !f.sites.agents["CraftMatrix/test"] || f.sites.leaked {
			t.Error("user agents", f.sites.agents, "key sent elsewhere", f.sites.leaked)
		}
	})
}

func TestVersions(t *testing.T) {
	f := setup(t)
	f.key(t)
	id := f.deploy(t, "lobby", "paper", nil)
	show := func(source, project string) string {
		out := []string{}
		for _, v := range f.list(t, "/instances/"+id+"/plugins/versions?source="+source+"&project_id="+project) {
			s := fmt.Sprint(v["version_id"], " ", v["channel"])
			if v["manual_url"] != nil {
				s += " " + v["manual_url"].(string)
			}
			for _, d := range v["dependencies"].([]any) {
				s += fmt.Sprint(" needs ", d.(obj)["name"], " ", d.(obj)["installed"])
			}
			out = append(out, s)
		}
		return strings.Join(out, ", ")
	}
	check(t, "Hangar", show("hangar", "11"), "5.2-SNAPSHOT beta, 5.1 release, 5.0 release")
	check(t, "needs", show("hangar", "12"), "5.1 release needs ViaVersion false")
	check(t, "outside link", show("hangar", "13"), "1.0 release https://author.example/get")
	if s := show("hangar", "14"); !strings.HasSuffix(s, "b1 beta, 1.0 release") {
		t.Error("30 builds after the last release: ", s)
	}
	check(t, "Modrinth", show("modrinth", "LuckPerm"), "luckbare release, luck0002 release, luck0001 release")
	check(t, "no distribution", show("curseforge", "22"), "2201 release https://www.curseforge.com/minecraft/bukkit-plugins/22/files/2201")
	check(t, "CurseForge", show("curseforge", "23"), "2301 release needs WorldEdit false")
	for _, id := range []string{"../x", "0", "99"} {
		f.Fails(t, "not_found", "GET", "/instances/"+f.sql(t, `SELECT id FROM instances`)+"/plugins/versions?source=hangar&project_id="+url.QueryEscape(id), nil)
	}
}

func TestInstallUpdateRemove(t *testing.T) {
	f := setup(t)
	f.key(t)
	id := f.deploy(t, "lobby", "paper", nil)
	path := "/instances/" + id
	post := path + "/plugin-changes"

	// One from each source, staged until the next restart from any cause.
	check(t, "empty", f.plugins(t, id), "")
	f.do(t, "succeeded", "POST", post, changes(change1("install", "hangar", "11", "5.0"), change1("install", "modrinth", "LuckPerm", "luck0001"), change1("install", "curseforge", "21", "2101")))
	all := "LuckPerms luck0001>luck0002, ViaVersion 5.0>5.1, WorldEdit 2101>2102"
	check(t, "staged", f.plugins(t, id), " | staged: "+all)
	check(t, "on the host", f.onHost(t, id), "")
	f.do(t, "succeeded", "POST", path+"/restart", obj{})
	check(t, "active", f.plugins(t, id), all)
	check(t, "on the host", f.onHost(t, id), "LuckPerms-luck0001-.jar ViaVersion-5.0-.jar WorldEdit-2101-.jar")
	check(t, "stored from CurseForge", f.sql(t, `SELECT concat_ws(' ', project_id, version_id, file_name, project_name, version_name, project_url) FROM volume_plugins WHERE source = 'curseforge'`),
		"21 2101 WorldEdit-2101-.jar")
	if s := f.sql(t, `SELECT string_agg(details::text, ' ') FROM audit_events WHERE action = 'changePlugins'`); !strings.Contains(s, "2101") || strings.Contains(s, "WorldEdit") {
		t.Error("audit log:", s)
	}
	check(t, "downloads that were kept", f.left(), 0)

	// Now, with a new change on top of a staged one.
	f.do(t, "succeeded", "POST", post, changes(change1("update", "hangar", "11", "5.1")))
	f.do(t, "succeeded", "POST", post, now(changes(change1("disable", "modrinth", "LuckPerm", ""), change1("remove", "curseforge", "21", ""))))
	check(t, "active", f.plugins(t, id), "-LuckPerms luck0001>luck0002, ViaVersion 5.1")

	// A change that is taken back leaves nothing behind.
	f.state(t, id, "running")
	f.do(t, "succeeded", "POST", post, changes(change1("enable", "modrinth", "LuckPerm", "")))
	f.do(t, "succeeded", "DELETE", post, nil)
	check(t, "discarded", f.plugins(t, id), "-LuckPerms luck0001>luck0002, ViaVersion 5.1")
	f.Fails(t, "wrong_state", "DELETE", post, nil)
	f.do(t, "succeeded", "POST", path+"/restart", obj{})
	check(t, "revision", f.sql(t, `SELECT concat_ws(' ', state, revision - applied_revision) FROM plugin_syncs`), "applied 0")

	// A stopped server gets the files at once.
	f.state(t, id, "running")
	f.do(t, "succeeded", "POST", path+"/stop", obj{})
	f.state(t, id, "stopped")
	f.do(t, "succeeded", "POST", post, changes(change1("remove", "hangar", "11", "")))
	check(t, "active", f.plugins(t, id), "-LuckPerms luck0001>luck0002")

	// The list still works without the sources, with less detail.
	f.sites.set(func() { f.sites.down["modrinth"] = 503 })
	clear(f.modrinth.saved)
	check(t, "without Modrinth", f.plugins(t, id), "-LuckPerms luck0001")
}

func TestRefusedChanges(t *testing.T) {
	f := setup(t)
	f.key(t)
	id := f.deploy(t, "lobby", "paper", nil)
	post := "/instances/" + id + "/plugin-changes"
	install := func(source, project, version string) obj {
		return changes(change1("install", source, project, version))
	}
	f.sites.set(func() { f.sites.damaged["luck0001"] = true })

	for _, c := range []struct {
		code string
		body obj
	}{
		{"download_mismatch", install("modrinth", "LuckPerm", "luck0001")}, // the content is wrong
		{"download_mismatch", install("modrinth", "LuckPerm", "luckbare")}, // no checksum
		{"plugin_incompatible", install("modrinth", "LuckPerm", "luck0003")},
		{"plugin_incompatible", install("modrinth", "8dI2tmqs", "fabprox1")},
		{"plugin_incompatible", changes(change1("install", "modrinth", "Rivalxxx", "rival001"), change1("install", "modrinth", "LuckPerm", "luck0002"))},
		{"plugin_manual_download", install("hangar", "13", "1.0")},
		{"plugin_manual_download", install("curseforge", "22", "2201")},
		{"missing_dependency", install("hangar", "12", "5.1")},
		{"missing_dependency", install("curseforge", "23", "2301")},
		{"not_found", install("modrinth", "LuckPerm", "rival001")}, // of another project
		{"not_found", install("hangar", "11", "9")},
		{"not_found", install("manual", "x.jar", strings.Repeat("a", 64))},
		{"not_found", install("manual", "../x.jar", strings.Repeat("a", 64))},
		{"invalid_request", install("hangar", "11", "")},
		{"invalid_request", changes(change1("install", "hangar", "11", "5.0"), change1("install", "hangar", "11", "5.1"))},
		{"wrong_state", changes(change1("remove", "hangar", "11", ""))},
	} {
		f.Fails(t, c.code, "POST", post, c.body)
	}
	check(t, "jobs", f.sql(t, `SELECT count(*) FROM jobs WHERE type = 'sync_plugins'`), "0")
	check(t, "files left", f.left(), 0)

	// Installed together, both are needed.
	f.do(t, "succeeded", "POST", post, now(changes(change1("install", "hangar", "12", "5.1"), change1("install", "hangar", "11", "5.1"))))
	f.state(t, id, "running")
	f.Fails(t, "missing_dependency", "POST", post, changes(change1("remove", "hangar", "11", "")))
	f.Fails(t, "missing_dependency", "POST", post, changes(change1("disable", "hangar", "11", "")))
	v := f.Must(t, "GET", "/instances/"+id+"/plugins", nil)["items"].([]any)
	check(t, "needed by", fmt.Sprint(v[1].(obj)["name"], v[1].(obj)["required_by"]), "ViaVersion[ViaBackwards]")

	// A refusal by the host leaves the earlier staged change as it was.
	f.do(t, "succeeded", "POST", post, install("modrinth", "LuckPerm", "luck0002"))
	before := f.plugins(t, id)
	f.agent.Control(t, "fail-next", obj{"action": "sync_plugins", "code": "plugin_file_conflict"})
	f.do(t, "failed plugin_file_conflict", "POST", post, install("curseforge", "21", "2101"))
	check(t, "after the refusal", f.plugins(t, id), before)

	// The server does not start with the change.
	f.agent.Control(t, "fail-next", obj{"action": "restart", "code": "config_rolled_back"})
	f.do(t, "failed config_rolled_back", "POST", "/instances/"+id+"/restart", obj{})
	check(t, "after the failed start", f.plugins(t, id), "ViaBackwards 5.1, ViaVersion 5.1 | failed: LuckPerms luck0002, ViaBackwards 5.1, ViaVersion 5.1")
	f.agent.Control(t, "fail-next", obj{"action": "sync_plugins", "code": "config_rolled_back"})
	f.do(t, "failed config_rolled_back", "POST", post, now(install("curseforge", "21", "2101")))
	check(t, "a failed change is no base", f.plugins(t, id), "ViaBackwards 5.1, ViaVersion 5.1 | failed: ViaBackwards 5.1, ViaVersion 5.1, WorldEdit 2101>2102")
	f.do(t, "succeeded", "DELETE", post, nil)
	check(t, "discarded", f.plugins(t, id), "ViaBackwards 5.1, ViaVersion 5.1")
}

func (f *fixture) upload(t *testing.T, name string, body []byte) (int, obj) {
	t.Helper()
	res, err := http.Post(f.API.URL+"/plugin-uploads?file_name="+url.QueryEscape(name), "application/octet-stream", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out obj
	json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func TestUploads(t *testing.T) {
	f := setup(t)
	f.key(t)
	id := f.deploy(t, "lobby", "paper", nil)
	post := "/instances/" + id + "/plugin-changes"
	for name, body := range map[string][]byte{"a.jar": []byte("text"), "../a.jar": jar("x"), "a.zip": jar("x")} {
		if code, out := f.upload(t, name, body); code != 400 {
			t.Error(name, code, out)
		}
	}
	if code, _ := f.upload(t, "big.jar", make([]byte, maxFile+1)); code != 413 {
		t.Error("too large:", code)
	}
	code, one := f.upload(t, "worldedit-7.jar", jar("one"))
	check(t, "upload", code, 201)
	_, two := f.upload(t, "worldedit-7.jar", jar("two"))
	version := func(o obj) string { return o["version_id"].(string) }

	// An upload counts as the project that others need.
	f.do(t, "succeeded", "POST", post, now(changes(change1("install", "manual", "worldedit-7.jar", version(one)), change1("install", "curseforge", "23", "2301"))))
	f.state(t, id, "running")
	f.do(t, "succeeded", "POST", post, now(changes(change1("update", "manual", "worldedit-7.jar", version(two)))))
	check(t, "installed", f.plugins(t, id), "WorldGuard 2301, worldedit-7.jar "+version(two))
	f.state(t, id, "running")
	f.Fails(t, "wrong_state", "POST", post, changes(change1("install", "manual", "worldedit-7.jar", version(one))))

	// Uploads end after a day, and so does what a stop left of an add-on.
	left := filepath.Join(f.files.dir, "addon-123")
	if err := errors.Join(os.Mkdir(left, 0o700), os.WriteFile(filepath.Join(left, "1.zip"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	if err := f.files.clean(time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(left); !os.IsNotExist(err) {
		t.Error("the folder is still there")
	}
	f.Fails(t, "not_found", "POST", post, changes(change1("update", "manual", "worldedit-7.jar", version(one))))
}

// After a reboot, a host starts with the staged files by itself.
func TestStartedByTheHost(t *testing.T) {
	f := setup(t)
	id := f.deploy(t, "lobby", "paper", nil)
	f.do(t, "succeeded", "POST", "/instances/"+id+"/plugin-changes", changes(change1("install", "hangar", "11", "5.1")))
	report := func(revision int) {
		t.Helper()
		if err := pgx.BeginFunc(context.Background(), f.Pool, func(tx pgx.Tx) error {
			return f.Observe(context.Background(), tx, hosts.Report{HostID: f.host, Status: &agentapi.Status{Instances: []agentapi.InstanceStatus{{InstanceID: id, PluginsRevision: revision}}}})
		}); err != nil {
			t.Fatal(err)
		}
	}
	report(0)
	report(7)
	check(t, "before", f.plugins(t, id), " | staged: ViaVersion 5.1")
	report(1)
	check(t, "after", f.plugins(t, id), "ViaVersion 5.1")
}

func TestVelocityPlugins(t *testing.T) {
	f := setup(t)
	f.key(t)
	id := f.deploy(t, "main", "velocity", obj{"exposure": "direct", "host_port": 25565})
	r := f.Must(t, "GET", "/instances/"+id+"/plugins/search?q=l", nil)
	check(t, "unavailable", len(r["unavailable"].([]any)), 0)
	check(t, "CurseForge", len(f.list(t, "/instances/"+id+"/plugins/versions?source=curseforge&project_id=21")), 0)
	f.Fails(t, "plugin_incompatible", "POST", "/instances/"+id+"/plugin-changes", changes(change1("install", "curseforge", "21", "2101")))
	f.do(t, "succeeded", "POST", "/instances/"+id+"/plugin-changes", now(changes(change1("install", "hangar", "11", "5.1"), change1("install", "modrinth", "LuckPerm", "luck0002"))))
	check(t, "installed", f.plugins(t, id), "LuckPerms luck0002, ViaVersion 5.1")
}

func TestForwardingMods(t *testing.T) {
	f := setup(t)
	main := f.deploy(t, "main", "velocity", obj{"exposure": "direct", "host_port": 25565})
	behind := func(alias string) obj {
		return obj{"proxy": obj{"proxy_id": main, "alias": alias, "landing": true, "confirm_restarts": true}}
	}
	const mods = "Fabric API fabapi01, FabricProxy-Lite fabprox1"
	const onDisk = "craftmatrix-Fabric-API-fabapi01-.jar craftmatrix-FabricProxy-Lite-fabprox1-.jar"

	// A new server gets the mod and what it needs before its first start.
	sky := f.deploy(t, "sky", "fabric", behind("sky"))
	check(t, "new server", f.plugins(t, sky), mods+"!")
	check(t, "on the host", f.onHost(t, sky), onDisk)
	post := "/instances/" + sky + "/plugin-changes"
	f.Fails(t, "plugin_locked", "POST", post, changes(change1("disable", "modrinth", "8dI2tmqs", "")))
	f.Fails(t, "missing_dependency", "POST", post, changes(change1("remove", "modrinth", "P7dR8mSH", "")))
	f.do(t, "succeeded", "POST", post, now(changes(change1("install", "modrinth", "LuckPerm", "luck0002"))))
	f.state(t, sky, "running")

	// There is none for Forge here, so nothing starts.
	f.Fails(t, "missing_dependency", "POST", "/instances", obj{"name": "tech", "template_id": f.templates["forge"], "host_id": f.host, "exposure": "proxy_only",
		"eula_accepted": true, "memory_mb": 1024, "proxy": behind("tech")["proxy"]})

	// An existing server gets it when it joins, on top of a staged change.
	free := f.deploy(t, "free", "fabric", obj{"exposure": "direct", "host_port": 25580})
	f.do(t, "succeeded", "POST", "/instances/"+free+"/plugin-changes", changes(change1("install", "modrinth", "LuckPerm", "luck0002")))
	const staged = " | staged: LuckPerms luck0002"
	check(t, "before", f.plugins(t, free), staged)
	path := "/instances/" + main + "/proxy"
	assign := func(servers []obj, removed []obj) any {
		t.Helper()
		for _, id := range []string{main, sky, free} {
			f.state(t, id, "running")
		}
		n := f.Must(t, "GET", path, nil)["revision"]
		if removed == nil {
			removed = []obj{}
		}
		return f.Must(t, "PUT", path, obj{"based_on": n, "backends": servers, "landing": []string{}, "forced_hosts": []obj{}, "removed": removed,
			"confirm_moves": true, "confirm_restarts": true})
	}
	both := []obj{{"alias": "sky", "server_id": sky}, {"alias": "free", "server_id": free}}

	// If joining fails, the staged change is what it was before.
	f.agent.Control(t, "fail-next", obj{"action": "configure_instance", "code": "engine_error"})
	check(t, "failed assignment", f.batch(t, assign(both, nil)), "failed succeeded")
	hoststest.Eventually(t, "the server to run", func() bool { return f.sql(t, `SELECT observed_state FROM instances WHERE id = $1`, free) == "running" })
	if s := f.plugins(t, free); strings.Contains(s, "FabricProxy") || strings.Contains(s, "Fabric API") {
		t.Fatal("the mod stayed: ", s)
	}

	check(t, "assignment", f.batch(t, assign(both, nil)), "succeeded")
	check(t, "after joining", f.plugins(t, free), mods+"!, LuckPerms luck0002")

	// It is turned off when the server leaves, and on when that is undone.
	leave := []obj{{"server_id": free, "exposure": "direct", "host_port": 25580}}
	f.agent.Control(t, "fail-next", obj{"action": "configure_instance", "code": "engine_error"})
	check(t, "failed removal", f.batch(t, assign(both[:1], leave)), "failed succeeded")
	check(t, "still behind the proxy", f.plugins(t, free), mods+"!, LuckPerms luck0002")
	check(t, "removal", f.batch(t, assign(both[:1], leave)), "succeeded")
	check(t, "after leaving", f.plugins(t, free), "-FabricProxy-Lite fabprox1, Fabric API fabapi01, LuckPerms luck0002")
	check(t, "joining again", f.batch(t, assign(both, nil)), "succeeded")
	check(t, "after joining again", f.plugins(t, free), mods+"!, LuckPerms luck0002")

	// Data that is used again without the proxy has the mod turned off, too.
	f.state(t, sky, "running")
	f.state(t, main, "running")
	volume := f.sql(t, `SELECT volume_id FROM instances WHERE id = $1`, sky)
	check(t, "remove", f.batch(t, f.Must(t, "DELETE", "/instances/"+sky+"?confirm_name=sky&confirm_restarts=true", nil)["batch"]), "succeeded")
	again := f.deploy(t, "again", "fabric", obj{"exposure": "direct", "host_port": 25581, "volume_id": volume})
	check(t, "reused data", f.plugins(t, again), "-FabricProxy-Lite fabprox1, Fabric API fabapi01, LuckPerms luck0002")
	if n := f.sites.count("modrinth /file/8dI2tmqs"); n != 1 {
		t.Error("the mod was downloaded more than once:", n)
	}

	// The hourly cleanup may take the file before a deployment needs it.
	f.files.clean(time.Now().Add(time.Minute))
	f.state(t, main, "running")
	last := f.deploy(t, "last", "fabric", behind("last"))
	check(t, "last", f.plugins(t, last), mods+"!")
}

func TestFailedDeploymentKeepsRecord(t *testing.T) {
	f := setup(t)
	id := f.deploy(t, "lobby", "fabric", nil)
	f.do(t, "succeeded", "POST", "/instances/"+id+"/plugin-changes", now(changes(change1("install", "modrinth", "LuckPerm", "luck0001"))))
	f.state(t, id, "running")
	// This one is lost with the server, because it never reached the volume.
	f.do(t, "succeeded", "POST", "/instances/"+id+"/plugin-changes", changes(change1("update", "modrinth", "LuckPerm", "luck0002")))
	volume := f.sql(t, `SELECT volume_id FROM instances WHERE id = $1`, id)
	check(t, "remove", f.job(t, f.Must(t, "DELETE", "/instances/"+id+"?confirm_name=lobby", nil)["job"]), "succeeded")
	main := f.deploy(t, "main", "velocity", obj{"exposure": "direct", "host_port": 25565})
	body := obj{"name": "sky", "template_id": f.templates["fabric"], "host_id": f.host, "exposure": "proxy_only", "eula_accepted": true, "memory_mb": 1024, "volume_id": volume,
		"proxy": obj{"proxy_id": main, "alias": "sky", "landing": true, "confirm_restarts": true}}
	f.agent.Control(t, "fail-next", obj{"action": "deploy", "code": "image_pull_failed"})
	check(t, "deploy", f.batch(t, f.Must(t, "POST", "/instances", body)["batch"]), "failed")
	check(t, "record", f.sql(t, `SELECT s.state || ' ' || string_agg(p.version_id, ',') FROM plugin_syncs s JOIN volume_plugins p USING (volume_id) WHERE volume_id = $1 GROUP BY s.state`, volume), "applied luck0001")
	again := f.deploy(t, "again", "fabric", obj{"volume_id": volume})
	check(t, "reused data", f.plugins(t, again), "LuckPerms luck0001>luck0002")
}

func TestBackupsKeepTheList(t *testing.T) {
	f := setup(t)
	id := f.deploy(t, "lobby", "fabric", obj{"exposure": "direct", "host_port": 25580})
	path := "/instances/" + id
	backup := func() string {
		t.Helper()
		f.state(t, id, "running")
		f.do(t, "succeeded", "POST", path+"/backups", obj{})
		return "/backups/" + f.list(t, "/backups")[0]["id"].(string) + "/restore"
	}
	body := obj{"instance_id": id, "confirm_name": "lobby", "backup_first": false}
	f.do(t, "succeeded", "POST", path+"/plugin-changes", now(changes(change1("install", "modrinth", "LuckPerm", "luck0002"))))
	direct := backup()
	f.do(t, "succeeded", "POST", path+"/plugin-changes", now(changes(change1("remove", "modrinth", "LuckPerm", ""))))
	check(t, "removed", f.plugins(t, id), "")
	none := backup()
	f.do(t, "succeeded", "POST", path+"/plugin-changes", changes(change1("install", "modrinth", "P7dR8mSH", "fabapi01")))

	// What waits for a restart stays after a failure, and goes with a success.
	f.state(t, id, "running")
	f.agent.Control(t, "fail-next", obj{"action": "restore_backup", "code": "archive_invalid"})
	check(t, "failed restore", f.batch(t, f.Must(t, "POST", direct, body)), "failed")
	check(t, "after a failure", f.plugins(t, id), " | staged: Fabric API fabapi01")
	f.state(t, id, "running")
	check(t, "restore", f.batch(t, f.Must(t, "POST", direct, body)), "succeeded")
	check(t, "after the restore", f.plugins(t, id), "LuckPerms luck0002")
	f.state(t, id, "running")
	f.do(t, "succeeded", "POST", path+"/plugin-changes", now(changes(change1("disable", "modrinth", "LuckPerm", ""))))
	check(t, "a change after it", f.plugins(t, id), "-LuckPerms luck0002")
	f.state(t, id, "running")
	check(t, "restore", f.batch(t, f.Must(t, "POST", none, body)), "succeeded")
	check(t, "without plugins", f.plugins(t, id), "")

	// Behind a proxy, nobody could join without the mod, and the other way round.
	main := f.deploy(t, "main", "velocity", obj{"exposure": "direct", "host_port": 25565})
	sky := f.deploy(t, "sky", "fabric", obj{"proxy": obj{"proxy_id": main, "alias": "sky", "landing": true, "confirm_restarts": true}})
	f.do(t, "succeeded", "POST", "/instances/"+sky+"/backups", obj{})
	behind := "/backups/" + f.list(t, "/backups")[0]["id"].(string) + "/restore"
	f.state(t, id, "running")
	f.Fails(t, "wrong_state", "POST", behind, body)
	body["instance_id"], body["confirm_name"] = sky, "sky"
	f.state(t, sky, "running")
	f.Fails(t, "missing_dependency", "POST", direct, body)
	check(t, "restore", f.batch(t, f.Must(t, "POST", behind, body)), "succeeded")
	check(t, "behind the proxy", f.plugins(t, sky), "Fabric API fabapi01, FabricProxy-Lite fabprox1!")
}

// Plugins can change while a group job has not reached the server yet.
func TestChangeWhileGroupJobWaits(t *testing.T) {
	f := setup(t)
	id := f.deploy(t, "lobby", "paper", nil)
	for _, kind := range []string{"group_restart", "group_backup", "group_start", "group_stop"} {
		batch := f.sql(t, `INSERT INTO job_batches (kind, label, requester_name) VALUES ($1, 'All', 'Night') RETURNING id::text`, kind)
		f.sql(t, `INSERT INTO jobs (type, host_id, instance_id, batch_id, batch_position, requester_name, state)
			SELECT 'restart', host_id, id, $1, 1, 'Night', 'waiting' FROM instances WHERE id = $2 RETURNING id::text`, batch, id)
		if x, err := getServer(t.Context(), f.Pool, id); err != nil || x.Busy {
			t.Errorf("%s: busy %v, %v", kind, x.Busy, err)
		}
		f.sql(t, `DELETE FROM jobs WHERE batch_id = $1 RETURNING id::text`, batch)
	}
}
