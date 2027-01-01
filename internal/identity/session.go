package identity

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"time"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"
)

const (
	cookieName  = "cm_session"
	sessionLife = 12 * time.Hour
	idleLife    = 2 * time.Hour
	// signInLife is how long a session may wait for the second factor.
	signInLife = 15 * time.Minute
)

// Steps that a session can still need, in this order.
const (
	stepNone           = "none"
	stepEnterMFA       = "enter_mfa"
	stepChangePassword = "change_password"
	stepEnrollMFA      = "enroll_mfa"
)

// session is a row of sessions with its user.
type session struct {
	tokenHash []byte
	token     string
	mfaPassed bool
	expires   time.Time
	user      account
}

type account struct {
	id, name, role, passwordHash string
	mustChange                   bool
	mfaSecret                    []byte // encrypted
	mfaConfirmed                 *time.Time
	mfaLastStep                  *int64
	disabled                     *time.Time
	created                      time.Time
	servers                      []access
}

// access is a role on one server.
type access struct {
	InstanceID string `json:"instance_id"`
	Name       string `json:"name"`
	Role       string `json:"role"`
}

const accountColumns = `u.id, u.username, u.role, u.password_hash, u.must_change_password, u.mfa_secret_enc,
	u.mfa_confirmed_at, u.mfa_last_step, u.disabled_at, u.created_at,
	(SELECT coalesce(json_agg(json_build_object('instance_id', i.id, 'name', i.name, 'role', a.role) ORDER BY i.name), '[]')
		FROM server_access a JOIN instances i ON i.id = a.instance_id WHERE a.user_id = u.id AND i.removed_at IS NULL)`

func (a *account) fields() []any {
	return []any{&a.id, &a.name, &a.role, &a.passwordHash, &a.mustChange, &a.mfaSecret, &a.mfaConfirmed, &a.mfaLastStep, &a.disabled, &a.created, &a.servers}
}

// next is what the person must still do. The second factor comes first, so
// that a stolen password alone can change nothing.
func (x *session) next() string {
	switch {
	case x.user.mfaConfirmed != nil && !x.mfaPassed:
		return stepEnterMFA
	case x.user.mustChange:
		return stepChangePassword
	case x.user.mfaConfirmed == nil:
		return stepEnrollMFA
	}
	return stepNone
}

// csrfToken is derived from the session token, because getSession has to
// return it again after the page reloads and only its hash is stored.
func csrfToken(token string) string {
	m := hmac.New(sha256.New, []byte(token))
	m.Write([]byte("csrf"))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func hash(s string) []byte {
	sum := sha256.Sum256([]byte(s))
	return sum[:]
}

type sessionView struct {
	User      userView  `json:"user"`
	CSRFToken string    `json:"csrf_token"`
	NextStep  string    `json:"next_step"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (x *session) view() sessionView {
	return sessionView{x.user.view(), csrfToken(x.token), x.next(), x.expires.UTC()}
}

func (s *Service) startSession(ctx context.Context, tx db.Querier, q *httpapi.Request, a account) (*session, error) {
	b := make([]byte, 32)
	rand.Read(b)
	x := &session{token: base64.RawURLEncoding.EncodeToString(b), user: a}
	x.tokenHash = hash(x.token)
	now := s.Now()
	x.expires = now.Add(signInLife)
	var ip *netip.Addr
	if q.IP.IsValid() {
		ip = &q.IP
	}
	_, err := tx.Exec(ctx, `INSERT INTO sessions (token_hash, user_id, csrf_token_hash, source_ip, created_at, last_used_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $5, $6)`, x.tokenHash, a.id, hash(csrfToken(x.token)), ip, now, x.expires)
	return x, err
}

func (s *Service) setCookie(w http.ResponseWriter, token string, expires time.Time) {
	http.SetCookie(w, s.cookie(cookieName, token, expires))
}

// cookie makes one that scripts and other sites cannot use. An empty value removes it.
func (s *Service) cookie(name, value string, expires time.Time) *http.Cookie {
	c := &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: true, Secure: !s.InsecureCookie, SameSite: http.SameSiteStrictMode, Expires: expires}
	if value == "" {
		c.MaxAge = -1
	}
	return c
}

// find returns the session of a request, or nil. The role and the disabled
// flag are read each time, so that a change by an admin works at once.
func (s *Service) find(ctx context.Context, tx db.Querier, r *http.Request, lock string) (*session, error) {
	c, err := r.Cookie(cookieName)
	if err != nil || c.Value == "" {
		return nil, nil
	}
	now := s.Now()
	x := &session{token: c.Value, tokenHash: hash(c.Value)}
	err = tx.QueryRow(ctx, `SELECT s.mfa_passed, s.expires_at, `+accountColumns+`
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.expires_at > $2 AND s.last_used_at > $3 AND u.disabled_at IS NULL `+lock,
		x.tokenHash, now, now.Add(-idleLife)).Scan(append([]any{&x.mfaPassed, &x.expires}, x.user.fields()...)...)
	if db.NotFound(err) {
		return nil, nil
	}
	return x, err
}

// Authenticate is called for every request that needs a session.
func (s *Service) Authenticate(r *http.Request) (*httpapi.User, error) {
	x, err := s.find(r.Context(), s.Pool, r, "")
	if x == nil || err != nil {
		return nil, err
	}
	now := s.Now()
	if _, err := s.Pool.Exec(r.Context(), `UPDATE sessions SET last_used_at = $2 WHERE token_hash = $1 AND last_used_at < $3`,
		x.tokenHash, now, now.Add(-time.Minute)); err != nil {
		return nil, err
	}
	servers := map[string]string{}
	for _, a := range x.user.servers {
		servers[a.InstanceID] = a.Role
	}
	return &httpapi.User{ID: x.user.id, Name: x.user.name, Role: x.user.role, Servers: servers, Ready: x.next() == stepNone}, nil
}

// CheckCSRF compares the header with the token that belongs to the cookie.
func (s *Service) CheckCSRF(r *http.Request, token string) bool {
	c, err := r.Cookie(cookieName)
	return err == nil && subtle.ConstantTimeCompare([]byte(csrfToken(c.Value)), []byte(token)) == 1
}

// Denied records a refused operation.
func (s *Service) Denied(q *httpapi.Request) {
	e := audit.By(q, audit.Denied)
	if id := q.PathValue("id"); httpapi.IsUUID(id) {
		e.TargetID = q.ID()
	}
	if err := e.Write(context.WithoutCancel(q.Context()), s.Pool); err != nil {
		slog.Error("writing the audit log", "error", err)
	}
}

var errSignInAgain = httpapi.Fail(401, "unauthenticated", "Your session has ended. Sign in again")

// locked returns the session of a request and locks its user for a change.
func (s *Service) locked(q *httpapi.Request, tx db.Querier) (*session, error) {
	x, err := s.find(q.Context(), tx, q.Request, "FOR UPDATE OF u")
	if err == nil && x == nil {
		err = errSignInAgain
	}
	return x, err
}

// complete turns a waiting session into a full one, once nothing is left to do.
func (s *Service) complete(ctx context.Context, tx db.Querier, w http.ResponseWriter, x *session) error {
	if x.next() != stepNone {
		return nil
	}
	x.expires = s.Now().Add(sessionLife)
	if _, err := tx.Exec(ctx, `UPDATE sessions SET expires_at = $2 WHERE token_hash = $1`, x.tokenHash, x.expires); err != nil {
		return err
	}
	s.setCookie(w, x.token, x.expires)
	return nil
}

func isAPIError(err error) bool {
	var e *httpapi.Error
	return errors.As(err, &e)
}
