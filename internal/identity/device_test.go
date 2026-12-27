package identity

import (
	"context"
	"net/http"
	"testing"
	"time"

	"craftmatrix/internal/platform/apitest"
)

// trust signs in on a new device and trusts it.
func (f *fixture) trust(t *testing.T, name string, secret []byte) *apitest.Client {
	t.Helper()
	f.wait(totpPeriod * time.Second)
	c := f.api.Client()
	c.Must(t, "POST", "/auth/login", obj{"username": name, "password": password})
	c.Must(t, "POST", "/auth/mfa", obj{"code": f.code(secret), "trust_device": true})
	return c
}

// expectStep signs in with the password and checks what is asked next.
func expectStep(t *testing.T, c *apitest.Client, name, pw, want string) {
	t.Helper()
	if got := c.Must(t, "POST", "/auth/login", obj{"username": name, "password": pw})["next_step"]; got != want {
		t.Errorf("next step of %s is %v, want %s", name, got, want)
	}
}

func TestTrustedDevice(t *testing.T) {
	f := setup(t)
	admin, secret := f.firstAdmin(t)
	_, _, bobSecret := f.member(t, admin, "bob", "viewer")
	c := f.trust(t, "root", secret)

	c.Must(t, "DELETE", "/auth/session", nil)
	expectStep(t, c, "root", password, "none")
	c.Must(t, "GET", "/users", nil)
	c.Fails(t, "unauthenticated", "POST", "/auth/login", obj{"username": "root", "password": "wrong password"})
	expectStep(t, c, "bob", password, "enter_mfa") // trusted for root only
	expectStep(t, f.signIn(t, "root", secret), "root", password, "enter_mfa")

	// Signing in again does not extend the 30 days.
	f.wait(29 * 24 * time.Hour)
	expectStep(t, c, "root", password, "none")
	f.wait(24 * time.Hour)
	expectStep(t, c, "root", password, "enter_mfa")
	if err := f.cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
	var left int
	f.Pool.QueryRow(context.Background(), `SELECT count(*) FROM trusted_devices`).Scan(&left)
	if left != 0 {
		t.Errorf("%d expired devices are left", left)
	}

	// The browser belongs to the last account that trusted it.
	c = f.trust(t, "root", secret)
	c.Must(t, "POST", "/auth/login", obj{"username": "bob", "password": password})
	c.Must(t, "POST", "/auth/mfa", obj{"code": f.code(bobSecret), "trust_device": true})
	expectStep(t, c, "root", password, "enter_mfa")
	expectStep(t, c, "bob", password, "none")
}

func TestForgetTrustedDevices(t *testing.T) {
	f := setup(t)
	admin, _ := f.firstAdmin(t)
	_, _, secret := f.member(t, admin, "bob", "viewer")
	laptop, phone := f.trust(t, "bob", secret), f.trust(t, "bob", secret)

	// A new password keeps only the device where it was changed.
	const changed = "another password"
	laptop.Must(t, "PUT", "/auth/password", obj{"current_password": password, "new_password": changed})
	expectStep(t, phone, "bob", changed, "enter_mfa")
	phone.Fails(t, "mfa_required", "DELETE", "/auth/trusted-devices", nil)
	expectStep(t, laptop, "bob", changed, "none")

	laptop.Must(t, "DELETE", "/auth/trusted-devices", nil)
	expectStep(t, laptop, "bob", changed, "enter_mfa")
}

func TestAdminForgetsTrustedDevices(t *testing.T) {
	f := setup(t)
	admin, _ := f.firstAdmin(t)
	_, bobID, secret := f.member(t, admin, "bob", "viewer")

	c := f.trust(t, "bob", secret)
	admin.Must(t, "PATCH", "/users/"+bobID, obj{"disabled": true})
	admin.Must(t, "PATCH", "/users/"+bobID, obj{"disabled": false})
	expectStep(t, c, "bob", password, "enter_mfa")

	c = f.trust(t, "bob", secret)
	admin.Must(t, "PUT", "/users/"+bobID+"/credentials", obj{"temporary_password": "temporary password", "clear_mfa": false})
	expectStep(t, c, "bob", "temporary password", "enter_mfa")
}

func TestDeviceCookie(t *testing.T) {
	f := setup(t)
	_, secret := f.firstAdmin(t)
	f.wait(totpPeriod * time.Second)
	c := f.api.Client()
	c.Must(t, "POST", "/auth/login", obj{"username": "root", "password": password})
	r := c.Do(t, "POST", "/auth/mfa", obj{"code": f.code(secret), "trust_device": true})
	for _, line := range r.Header.Values("Set-Cookie") {
		k, err := http.ParseSetCookie(line)
		if err != nil || k.Name != deviceCookie {
			continue
		}
		if !k.HttpOnly || k.SameSite != http.SameSiteStrictMode || k.Path != "/api/v1/auth" {
			t.Errorf("got %+v", k)
		}
		var hashed bool
		f.Pool.QueryRow(context.Background(), `SELECT EXISTS (SELECT FROM trusted_devices WHERE token_hash = $1)`, hash(k.Value)).Scan(&hashed)
		if !hashed {
			t.Error("the hash of the cookie is not stored")
		}
		return
	}
	t.Error("no cookie")
}
