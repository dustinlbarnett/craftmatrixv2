package identity

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"craftmatrix/contracts"
	"craftmatrix/internal/platform/apitest"
	"craftmatrix/internal/platform/db/dbtest"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/platform/secrets"

	"github.com/getkin/kin-openapi/openapi3"
)

const password = "correct horse battery"

type obj = map[string]any

type fixture struct {
	*Service
	api *apitest.API
	mu  sync.Mutex
	now time.Time
}

func (f *fixture) clock() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fixture) wait(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

func setup(t *testing.T) *fixture {
	t.Parallel()
	pool := dbtest.New(t)
	box, _ := secrets.NewBox(make([]byte, 32))
	f := &fixture{now: time.Now()}
	var err error
	f.Service, err = New(context.Background(), Config{Pool: pool, Box: box, InsecureCookie: true, Now: f.clock})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := httpapi.New(httpapi.Config{Auth: f.Service})
	if err != nil {
		t.Fatal(err)
	}
	srv.Handle(f.Handlers())
	h, err := srv.Build()
	if err != nil {
		t.Fatal(err)
	}
	f.api = apitest.Serve(t, h)
	return f
}

// firstAdmin creates the admin "root" and signs in completely.
func (f *fixture) firstAdmin(t *testing.T) (*apitest.Client, []byte) {
	t.Helper()
	c := f.api.Client()
	c.Must(t, "POST", "/setup", obj{"setup_token": f.SetupToken(), "username": "root", "password": password})
	c.Must(t, "POST", "/auth/login", obj{"username": "root", "password": password})
	secret, _ := f.enroll(t, c)
	return c, secret
}

func (f *fixture) enroll(t *testing.T, c *apitest.Client) (secret []byte, recovery []any) {
	t.Helper()
	s := c.Must(t, "POST", "/auth/mfa/enrollment", nil)["secret"].(string)
	secret, err := b32.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	recovery = c.Must(t, "PUT", "/auth/mfa/enrollment", obj{"code": f.code(secret)})["recovery_codes"].([]any)
	return secret, recovery
}

func (f *fixture) code(secret []byte) string { return totpCode(secret, f.clock().Unix()/totpPeriod) }

// member creates a user with a role and signs in completely.
func (f *fixture) member(t *testing.T, admin *apitest.Client, name, role string) (c *apitest.Client, id string, secret []byte) {
	t.Helper()
	id = admin.Must(t, "POST", "/users", obj{"username": name, "role": role, "temporary_password": "temporary password"})["id"].(string)
	c = f.api.Client()
	if next := c.Must(t, "POST", "/auth/login", obj{"username": name, "password": "temporary password"})["next_step"]; next != "change_password" {
		t.Fatalf("next step is %v", next)
	}
	c.Must(t, "PUT", "/auth/password", obj{"current_password": "temporary password", "new_password": password})
	secret, _ = f.enroll(t, c)
	return c, id, secret
}

func (f *fixture) signIn(t *testing.T, name string, secret []byte) *apitest.Client {
	t.Helper()
	f.wait(totpPeriod * time.Second) // each code works once
	c := f.api.Client()
	c.Must(t, "POST", "/auth/login", obj{"username": name, "password": password})
	if next := c.Must(t, "POST", "/auth/mfa", obj{"code": f.code(secret)})["next_step"]; next != "none" {
		t.Fatalf("next step is %v", next)
	}
	return c
}

func TestFirstAdmin(t *testing.T) {
	f := setup(t)
	c := f.api.Client()
	if c.Must(t, "GET", "/setup", nil)["needed"] != true {
		t.Error("setup is not needed on an empty database")
	}
	c.Fails(t, "forbidden", "POST", "/setup", obj{"setup_token": "wrong", "username": "root", "password": password})
	c.Fails(t, "invalid_request", "POST", "/setup", obj{"setup_token": f.SetupToken(), "username": "root", "password": "short"})
	c.Must(t, "POST", "/setup", obj{"setup_token": f.SetupToken(), "username": "root", "password": password})
	if c.Must(t, "GET", "/setup", nil)["needed"] != false {
		t.Error("setup is still needed")
	}
	c.Fails(t, "conflict", "POST", "/setup", obj{"setup_token": f.SetupToken(), "username": "other", "password": password})

	if s := c.Must(t, "POST", "/auth/login", obj{"username": "ROOT", "password": password}); s["next_step"] != "enroll_mfa" {
		t.Errorf("next step is %v", s["next_step"])
	}
	c.Fails(t, "mfa_required", "GET", "/users", nil)
	f.enroll(t, c)
	c.Must(t, "GET", "/users", nil)
	c.Fails(t, "wrong_state", "POST", "/auth/mfa/enrollment", nil)
}

func TestSignInWithSecondFactor(t *testing.T) {
	f := setup(t)
	_, secret := f.firstAdmin(t)
	f.wait(totpPeriod * time.Second)

	c := f.api.Client()
	if s := c.Must(t, "POST", "/auth/login", obj{"username": "root", "password": password}); s["next_step"] != "enter_mfa" {
		t.Fatalf("next step is %v", s["next_step"])
	}
	// A stolen password alone reaches nothing.
	c.Fails(t, "mfa_required", "GET", "/users", nil)
	c.Fails(t, "wrong_state", "POST", "/auth/mfa/enrollment", nil)
	c.Fails(t, "wrong_state", "PUT", "/auth/mfa/enrollment", obj{"code": f.code(secret)})
	c.Fails(t, "mfa_required", "PUT", "/auth/password", obj{"current_password": password, "new_password": "another password"})
	c.Fails(t, "unauthenticated", "POST", "/auth/mfa", obj{"code": "abcdef"})

	code := f.code(secret)
	c.Must(t, "POST", "/auth/mfa", obj{"code": code})
	c.Must(t, "GET", "/users", nil)

	again := f.api.Client()
	again.Must(t, "POST", "/auth/login", obj{"username": "root", "password": password})
	again.Fails(t, "unauthenticated", "POST", "/auth/mfa", obj{"code": code})
}

func TestRecoveryCodeWorksOnce(t *testing.T) {
	f := setup(t)
	c := f.api.Client()
	c.Must(t, "POST", "/setup", obj{"setup_token": f.SetupToken(), "username": "root", "password": password})
	c.Must(t, "POST", "/auth/login", obj{"username": "root", "password": password})
	_, codes := f.enroll(t, c)
	if len(codes) != recoveryCodeCount {
		t.Fatalf("got %d codes", len(codes))
	}
	code := strings.ToUpper(codes[0].(string)) // as typed from paper
	c.Must(t, "POST", "/auth/login", obj{"username": "root", "password": password})
	c.Must(t, "POST", "/auth/mfa", obj{"code": code})
	c.Must(t, "POST", "/auth/login", obj{"username": "root", "password": password})
	c.Fails(t, "unauthenticated", "POST", "/auth/mfa", obj{"code": code})
}

func TestSessionRules(t *testing.T) {
	f := setup(t)
	c, secret := f.firstAdmin(t)

	token := c.CSRF
	c.CSRF = "wrong"
	c.Fails(t, "csrf_failed", "POST", "/users", obj{"username": "bob", "role": "viewer", "temporary_password": password})
	if got := c.Must(t, "GET", "/auth/session", nil)["csrf_token"]; got != token {
		t.Error("a reloaded page got another CSRF token")
	}

	other := f.signIn(t, "root", secret)
	c.Must(t, "PUT", "/auth/password", obj{"current_password": password, "new_password": password + "2"})
	c.Must(t, "GET", "/users", nil)
	other.Fails(t, "unauthenticated", "GET", "/users", nil)

	c.Must(t, "DELETE", "/auth/session", nil)
	c.Fails(t, "unauthenticated", "GET", "/auth/session", nil)
}

func TestSessionsExpire(t *testing.T) {
	f := setup(t)
	_, secret := f.firstAdmin(t)

	idle := f.signIn(t, "root", secret)
	f.wait(idleLife + time.Minute)
	idle.Fails(t, "unauthenticated", "GET", "/users", nil)

	busy := f.signIn(t, "root", secret)
	for range 11 {
		f.wait(time.Hour)
		busy.Must(t, "GET", "/users", nil)
	}
	f.wait(time.Hour + time.Minute)
	busy.Fails(t, "unauthenticated", "GET", "/users", nil)

	waiting := f.api.Client()
	waiting.Must(t, "POST", "/auth/login", obj{"username": "root", "password": password})
	f.wait(signInLife + time.Second)
	waiting.Fails(t, "unauthenticated", "POST", "/auth/mfa", obj{"code": f.code(secret)})

	if err := f.cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
	var n int
	f.Pool.QueryRow(context.Background(), `SELECT count(*) FROM sessions`).Scan(&n)
	if n != 0 {
		t.Errorf("%d sessions are left", n)
	}
}

func TestThrottle(t *testing.T) {
	f := setup(t)
	_, secret := f.firstAdmin(t)
	f.wait(time.Minute)
	c := f.api.Client()
	for range userFailures {
		c.Fails(t, "unauthenticated", "POST", "/auth/login", obj{"username": "root", "password": "wrong"})
	}
	r := c.Fails(t, "rate_limited", "POST", "/auth/login", obj{"username": "Root", "password": password})
	if r.Status != 429 || r.Header.Get("Retry-After") != "30" {
		t.Errorf("got %d, Retry-After %q", r.Status, r.Header.Get("Retry-After"))
	}
	f.wait(firstLock)
	c.Fails(t, "unauthenticated", "POST", "/auth/login", obj{"username": "root", "password": "wrong"})
	if r := c.Fails(t, "rate_limited", "POST", "/auth/login", obj{"username": "root", "password": password}); r.Header.Get("Retry-After") != "60" {
		t.Errorf("the second lock is %q", r.Header.Get("Retry-After"))
	}
	f.wait(time.Minute)
	f.signIn(t, "root", secret)
	c.Fails(t, "unauthenticated", "POST", "/auth/login", obj{"username": "root", "password": "wrong"})
	f.signIn(t, "root", secret) // the count started again
}

// Someone with the password must not get endless guesses by signing in again.
func TestThrottleOfCodes(t *testing.T) {
	f := setup(t)
	f.firstAdmin(t)
	f.wait(time.Minute)
	c := f.api.Client()
	guesses := 0
	for range 10 {
		if c.Do(t, "POST", "/auth/login", obj{"username": "root", "password": password}).Status != 200 {
			break
		}
		if c.Do(t, "POST", "/auth/mfa", obj{"code": "abcdef"}).Code() == "rate_limited" {
			break
		}
		guesses++
	}
	if guesses > 3 {
		t.Errorf("%d guesses were possible", guesses)
	}
	// Over a whole day, waiting out every lock.
	guesses = 0
	for end := f.clock().Add(24 * time.Hour); f.clock().Before(end); f.wait(time.Second) {
		r := c.Do(t, "POST", "/auth/login", obj{"username": "root", "password": password})
		if r.Status == 200 {
			r = c.Do(t, "POST", "/auth/mfa", obj{"code": "abcdef"})
		}
		if r.Code() == "unauthenticated" {
			guesses++
		} else if wait, err := time.ParseDuration(r.Header.Get("Retry-After") + "s"); err == nil {
			f.wait(wait)
		} else {
			t.Fatal(r)
		}
	}
	if guesses > 110 {
		t.Errorf("%d guesses were possible in a day", guesses)
	}
}

func TestThrottleAtOnce(t *testing.T) {
	f := setup(t)
	f.firstAdmin(t)
	f.wait(time.Minute)
	var wg sync.WaitGroup
	var mu sync.Mutex
	count := map[string]int{}
	for range 12 {
		wg.Go(func() {
			code := f.api.Client().Do(t, "POST", "/auth/login", obj{"username": "root", "password": "wrong"}).Code()
			mu.Lock()
			defer mu.Unlock()
			count[code]++
		})
	}
	wg.Wait()
	if count["unauthenticated"] != userFailures || count["rate_limited"] != 12-userFailures {
		t.Errorf("got %v", count)
	}
}

func TestManageUsers(t *testing.T) {
	f := setup(t)
	admin, _ := f.firstAdmin(t)
	bob, bobID, bobSecret := f.member(t, admin, "bob", "operator")
	admin.Fails(t, "name_taken", "POST", "/users", obj{"username": "BOB", "role": "viewer", "temporary_password": password})

	bob.Fails(t, "forbidden", "GET", "/users", nil)
	admin.Must(t, "PATCH", "/users/"+bobID, obj{"role": "admin"})
	bob.Must(t, "GET", "/users", nil) // at once, in the same session

	admin.Must(t, "PATCH", "/users/"+bobID, obj{"disabled": true})
	bob.Fails(t, "unauthenticated", "GET", "/users", nil)
	bob.Fails(t, "unauthenticated", "POST", "/auth/login", obj{"username": "bob", "password": password})
	admin.Must(t, "PATCH", "/users/"+bobID, obj{"disabled": false})
	bob = f.signIn(t, "bob", bobSecret)

	admin.Must(t, "PUT", "/users/"+bobID+"/credentials", obj{"temporary_password": "temporary password", "clear_mfa": false})
	bob.Fails(t, "unauthenticated", "GET", "/auth/session", nil)
	f.wait(totpPeriod * time.Second)
	bob.Must(t, "POST", "/auth/login", obj{"username": "bob", "password": "temporary password"})
	if s := bob.Must(t, "POST", "/auth/mfa", obj{"code": f.code(bobSecret)}); s["next_step"] != "change_password" {
		t.Errorf("next step is %v", s["next_step"])
	}
	bob.Fails(t, "mfa_required", "GET", "/users", nil)
	bob.Must(t, "PUT", "/auth/password", obj{"current_password": "temporary password", "new_password": password})
	bob.Must(t, "GET", "/users", nil)

	admin.Must(t, "PUT", "/users/"+bobID+"/credentials", obj{"temporary_password": "temporary password", "clear_mfa": true})
	bob.Must(t, "POST", "/auth/login", obj{"username": "bob", "password": "temporary password"})
	bob.Must(t, "PUT", "/auth/password", obj{"current_password": "temporary password", "new_password": password})
	f.enroll(t, bob)

	admin.Must(t, "DELETE", "/users/"+bobID, nil)
	bob.Fails(t, "unauthenticated", "GET", "/users", nil)
	admin.Fails(t, "not_found", "DELETE", "/users/"+bobID, nil)
	events := admin.Must(t, "GET", "/audit-events?action=deleteUser", nil)["items"].([]any)
	if len(events) != 1 || events[0].(obj)["target_name"] != "bob" {
		t.Errorf("got %v", events)
	}
}

func TestLastAdmin(t *testing.T) {
	f := setup(t)
	admin, _ := f.firstAdmin(t)
	var id string
	f.Pool.QueryRow(context.Background(), `SELECT id FROM users`).Scan(&id)
	admin.Fails(t, "last_admin", "DELETE", "/users/"+id, nil)
	admin.Fails(t, "last_admin", "PATCH", "/users/"+id, obj{"role": "viewer"})
	admin.Fails(t, "last_admin", "PATCH", "/users/"+id, obj{"disabled": true})
	admin.Must(t, "PATCH", "/users/"+id, obj{"role": "admin"})

	// Two admins who demote each other at the same time.
	bob, bobID, _ := f.member(t, admin, "bob", "admin")
	var wg sync.WaitGroup
	wg.Go(func() { admin.Do(t, "PATCH", "/users/"+bobID, obj{"role": "viewer"}) })
	wg.Go(func() { bob.Do(t, "PATCH", "/users/"+id, obj{"role": "viewer"}) })
	wg.Wait()
	var admins int
	f.Pool.QueryRow(context.Background(), `SELECT count(*) FROM users WHERE role = 'admin'`).Scan(&admins)
	if admins != 1 {
		t.Errorf("%d admins are left", admins)
	}
}

// Every operation of the contract, for every role, also those of other modules.
func TestRolesOfEveryOperation(t *testing.T) {
	f := setup(t)
	admin, _ := f.firstAdmin(t)
	clients := map[string]*apitest.Client{"admin": admin, "": f.api.Client()}
	clients["operator"], _, _ = f.member(t, admin, "oscar", "operator")
	clients["viewer"], _, _ = f.member(t, admin, "vera", "viewer")
	level := map[string]int{"": 0, "viewer": 1, "operator": 2, "admin": 3}

	doc, err := openapi3.NewLoader().LoadFromData(contracts.API)
	if err != nil {
		t.Fatal(err)
	}
	denied := 0
	for path, item := range doc.Paths.Map() {
		for method, op := range item.Operations() {
			need := op.Extensions["x-min-role"].(string)
			if need == "public" || need == "session" {
				continue
			}
			url := strings.NewReplacer("{id}", "00000000-0000-4000-8000-000000000000", "{source}", "hangar").Replace(path)
			for role, c := range clients {
				if op.OperationID == "streamEvents" || op.OperationID == "streamLogs" {
					if level[role] >= level[need] {
						continue
					}
				}
				r := c.Do(t, method, url, nil)
				code := r.Code()
				if method == "HEAD" { // has no body
					code = map[int]string{401: "unauthenticated", 403: "forbidden"}[r.Status]
				}
				switch {
				case role == "":
					if code != "unauthenticated" {
						t.Errorf("%s without a session: %q", op.OperationID, code)
					}
				case level[role] < level[need]:
					denied++
					if code != "forbidden" {
						t.Errorf("%s as %s: %q", op.OperationID, role, code)
					}
				case code == "forbidden" || code == "unauthenticated" || code == "mfa_required" || code == "csrf_failed":
					t.Errorf("%s as %s: %q", op.OperationID, role, code)
				}
			}
		}
	}
	var logged int
	f.Pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_events WHERE outcome = 'denied'`).Scan(&logged)
	if logged != denied || denied == 0 {
		t.Errorf("%d of %d refusals are in the audit log", logged, denied)
	}
}

func TestAuditLog(t *testing.T) {
	f := setup(t)
	admin, _ := f.firstAdmin(t)
	admin.Fails(t, "unauthenticated", "PUT", "/auth/password", obj{"current_password": "not this one", "new_password": password})
	f.api.Client().Fails(t, "unauthenticated", "POST", "/auth/login", obj{"username": "my secret password", "password": "x"})
	f.api.Client().Fails(t, "unauthenticated", "POST", "/auth/login", obj{"username": "root", "password": "hunter2hunter2"})
	_, bobID, _ := f.member(t, admin, "bob", "viewer")
	admin.Must(t, "PATCH", "/users/"+bobID, obj{"role": "operator"})

	// Page by page, newest first.
	var all []obj
	next := ""
	for {
		p := admin.Must(t, "GET", "/audit-events?limit=2&cursor="+url.QueryEscape(next), nil)
		for _, e := range p["items"].([]any) {
			all = append(all, e.(obj))
		}
		if p["next_cursor"] == nil {
			break
		}
		next = p["next_cursor"].(string)
	}
	var got []string
	for _, e := range all {
		got = append(got, fmt.Sprintf("%s %s %s", e["actor_name"], e["action"], e["outcome"]))
	}
	want := []string{
		"root updateUser succeeded",
		"bob confirmMfaEnrollment succeeded", "bob startMfaEnrollment succeeded", "bob changeOwnPassword succeeded", "bob login succeeded",
		"root createUser succeeded", "root login failed", "unknown login failed", "root changeOwnPassword failed",
		"root confirmMfaEnrollment succeeded", "root startMfaEnrollment succeeded", "root login succeeded", "root createFirstAdmin succeeded",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s", strings.Join(got, "\n"))
	}
	b, _ := json.Marshal(all)
	for _, secret := range []string{password, "my secret password", "hunter2", "temporary password", "not this one", f.SetupToken()} {
		if strings.Contains(string(b), secret) {
			t.Errorf("the audit log holds %q", secret)
		}
	}
	if ip := all[0]["source_ip"]; ip != "127.0.0.1" {
		t.Errorf("source_ip is %v", ip)
	}

	for query, want := range map[string]int{
		"target_id=" + strings.ToUpper(bobID):                                      5,
		"actor_id=" + bobID:                                                        4,
		"actor_id=" + bobID + "&action=login":                                      1,
		"to=" + url.QueryEscape(time.Now().Add(-time.Hour).Format(time.RFC3339)):   0,
		"from=" + url.QueryEscape(time.Now().Add(-time.Hour).Format(time.RFC3339)): len(all),
	} {
		if n := len(admin.Must(t, "GET", "/audit-events?"+query, nil)["items"].([]any)); n != want {
			t.Errorf("%s: %d events, want %d", query, n, want)
		}
	}
	admin.Fails(t, "invalid_request", "GET", "/audit-events?cursor=x", nil)
	admin.Fails(t, "invalid_request", "GET", "/audit-events?actor_id=x", nil)
}

func TestStoredSecretsAreNotReadable(t *testing.T) {
	f := setup(t)
	c, secret := f.firstAdmin(t)
	u, _ := url.Parse(f.api.URL)
	token := c.HTTP.Jar.Cookies(u)[0].Value
	ctx := context.Background()
	for what, v := range map[string]string{"password": password, "secret": string(secret), "session": token, "csrf": c.CSRF} {
		var found bool
		err := f.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM users u WHERE position($1::bytea IN u.mfa_secret_enc) > 0 OR position($1::bytea IN u.password_hash::bytea) > 0)
			OR EXISTS (SELECT FROM sessions s WHERE position($1::bytea IN s.token_hash) > 0 OR position($1::bytea IN s.csrf_token_hash) > 0)`, []byte(v)).Scan(&found)
		if err != nil || found {
			t.Errorf("%s: found %v, %v", what, found, err)
		}
	}
}

func TestCookieIsSecure(t *testing.T) {
	f := setup(t)
	f.firstAdmin(t)
	f.InsecureCookie = false
	r := f.api.Client().Do(t, "POST", "/auth/login", obj{"username": "root", "password": password})
	c, err := http.ParseSetCookie(r.Header.Get("Set-Cookie"))
	if err != nil || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Name != "cm_session" {
		t.Errorf("got %+v, %v", c, err)
	}
}

// The log only grows, so what came of an accepted request is looked up.
func TestAuditResults(t *testing.T) {
	f := setup(t)
	admin, _ := f.firstAdmin(t)
	ctx := context.Background()
	exec := func(sql string) {
		t.Helper()
		if _, err := f.Pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	const host, inst = `'00000000-0000-4000-8000-0000000000a1'`, `'00000000-0000-4000-8000-0000000000b1'`
	const batch, backup = `'00000000-0000-4000-8000-0000000000c1'`, `'00000000-0000-4000-8000-0000000000d1'`
	exec(`WITH h AS (INSERT INTO hosts (id, name, agent_address, network_mode, private_address) VALUES (` + host + `, 'one', '127.0.0.1', 'shared', '10.0.0.1') RETURNING id),
		img AS (INSERT INTO approved_images (reference, kind) VALUES ('img', 'server') RETURNING id),
		tpl AS (INSERT INTO templates (name, kind, software, minecraft_version, image_id, memory_mb) SELECT 'paper', 'server', 'paper', '1.21.4', id, 2048 FROM img RETURNING id),
		vol AS (INSERT INTO volumes (host_id, engine_name, label) SELECT id, 'v1', 'lobby' FROM h RETURNING id)
		INSERT INTO instances (id, host_id, template_id, volume_id, name, kind, software, image_reference, source, eula_accepted_at)
		SELECT ` + inst + `, h.id, tpl.id, vol.id, 'lobby', 'server', 'paper', 'img', 'new', now() FROM h, tpl, vol`)
	job := func(state, more string) string {
		finished, code := "NULL", "NULL"
		if state == "succeeded" || state == "failed" || state == "canceled" || state == "skipped" {
			finished = "now()"
		}
		if state == "failed" {
			code = "'x'"
		}
		return `INSERT INTO jobs (type, host_id, instance_id, requester_name, state, finished_at, error_code, batch_id, batch_position)
			SELECT 'restart', ` + host + `, ` + inst + `, 'root', '` + state + `', ` + finished + `, ` + code + `, ` + more
	}
	event := func(action, kind, target, job, details string) string {
		return `INSERT INTO audit_events (actor_type, actor_name, action, target_type, target_id, outcome, job_id, details)
			SELECT 'user', 'root', '` + action + `', '` + kind + `', ` + target + `, 'accepted', ` + job + `, ` + details
	}
	result := func(action string, want any) {
		t.Helper()
		e := admin.Must(t, "GET", "/audit-events?action="+action, nil)["items"].([]any)[0].(obj)
		if e["outcome"] != "accepted" || e["result"] != want {
			t.Errorf("%s: got %v %v, want %v", action, e["outcome"], e["result"], want)
		}
	}

	// By the job, also after it ends.
	for state, want := range map[string]string{"succeeded": "succeeded", "failed": "failed", "canceled": "canceled", "running": "running"} {
		exec(`WITH j AS (` + job(state, `NULL, NULL`) + ` RETURNING id) ` + event("job-"+state, "instance", inst, "j.id", `'{}'`) + ` FROM j`)
		result("job-"+state, want)
	}
	exec(`UPDATE jobs SET state = 'succeeded', finished_at = now() WHERE state = 'running'`)
	result("job-running", "succeeded")

	// By the batch, whose first job can be done long before it.
	exec(`INSERT INTO job_batches (id, kind, label, requester_name) VALUES (` + batch + `, 'group_restart', 'All', 'root')`)
	exec(event("batch", "group", `'x'`, "NULL", `jsonb_build_object('batch_id', `+batch+`)`))
	result("batch", "running")

	// Without any link, by the same transaction. Its batch counts, not the job.
	exec(`WITH j AS (` + job("succeeded", batch+`, 0`) + `) ` + event("import", "instance", inst, "NULL", `'{}'`))
	result("import", "running")
	exec(`UPDATE job_batches SET state = 'failed', finished_at = now()`)
	result("batch", "failed")
	result("import", "failed")
	exec(event("no-job", "volume", `'x'`, "NULL", `'{}'`))
	result("no-job", nil)

	// By the state of a copy, and only for the last request.
	exec(`INSERT INTO backup_storage (id, name, provider, endpoint, region, bucket, access_key_id, secret_key_enc) VALUES (` + batch + `, 's', 'other', 'https://s.example', 'r', 'b', 'k', 'x')`)
	exec(`INSERT INTO backups (id, host_id, instance_id, volume_id, name, kind, software, origin, requester_name, storage_id, copy_state)
		SELECT ` + backup + `, host_id, id, volume_id, name, kind, software, 'manual', 'root', ` + batch + `, 'waiting' FROM instances`)
	exec(event("copyBackup", "backup", backup, "NULL", `'{}'`))
	result("copyBackup", "running")
	exec(`UPDATE backups SET copy_state = 'failed'`)
	result("copyBackup", "failed")

	// By the next event of an agent update, or by the host while it runs.
	exec(`WITH h AS (UPDATE hosts SET agent_update = jsonb_build_object('state', 'running', 'started_at', now())) ` + event("updateAgent", "host", host, "NULL", `'{}'`))
	result("updateAgent", "running")
	exec(`UPDATE hosts SET agent_update = NULL`)
	result("updateAgent", nil)
	exec(`INSERT INTO audit_events (actor_type, actor_name, action, target_type, target_id, outcome) VALUES ('system', 'system', 'updateAgent', 'host', ` + host + `, 'succeeded')`)
	events := admin.Must(t, "GET", "/audit-events?action=updateAgent", nil)["items"].([]any)
	if e := events[1].(obj); e["outcome"] != "accepted" || e["result"] != "succeeded" {
		t.Errorf("got %v", e)
	}
	if e := events[0].(obj); e["result"] != nil {
		t.Errorf("a result has a result: %v", e)
	}
}
