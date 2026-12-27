package identity

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"time"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

const (
	deviceCookie = "cm_trusted_device"
	// deviceLife counts from the code. Later sign-ins do not extend it.
	deviceLife = 30 * 24 * time.Hour
)

func (s *Service) setDeviceCookie(w http.ResponseWriter, token string, expires time.Time) {
	c := s.cookie(deviceCookie, token, expires)
	c.Path = "/api/v1/auth" // nothing else needs it
	http.SetCookie(w, c)
}

// deviceHash is the key of the browser's row, or nil without a cookie.
func deviceHash(r *http.Request) []byte {
	c, err := r.Cookie(deviceCookie)
	if err != nil || c.Value == "" {
		return nil
	}
	return hash(c.Value)
}

// trustDevice lets this browser skip the code from now on. A browser is
// trusted for one account, the last one that asked for it.
func (s *Service) trustDevice(ctx context.Context, tx db.Querier, q *httpapi.Request, userID string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM trusted_devices WHERE token_hash = $1`, deviceHash(q.Request)); err != nil {
		return err
	}
	b := make([]byte, 32)
	rand.Read(b)
	token := base64.RawURLEncoding.EncodeToString(b)
	now := s.Now()
	expires := now.Add(deviceLife)
	if _, err := tx.Exec(ctx, `INSERT INTO trusted_devices (token_hash, user_id, created_at, expires_at) VALUES ($1, $2, $3, $4)`,
		hash(token), userID, now, expires); err != nil {
		return err
	}
	s.setDeviceCookie(q.W, token, expires)
	return nil
}

func (s *Service) deviceTrusted(ctx context.Context, tx db.Querier, r *http.Request, userID string) (trusted bool, err error) {
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM trusted_devices WHERE token_hash = $1 AND user_id = $2 AND expires_at > $3)`,
		deviceHash(r), userID, s.Now()).Scan(&trusted)
	return trusted, err
}

// forgetDevices makes a user's browsers ask for a code again, except the given one.
func forgetDevices(ctx context.Context, tx pgx.Tx, userID string, except []byte) error {
	_, err := tx.Exec(ctx, `DELETE FROM trusted_devices WHERE user_id = $1 AND token_hash IS DISTINCT FROM $2`, userID, except)
	return err
}

func (s *Service) forgetTrustedDevices(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		x, err := s.locked(q, tx)
		if err != nil {
			return err
		}
		if err := forgetDevices(ctx, tx, x.user.id, nil); err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).On("user", x.user.id, x.user.name).Write(ctx, tx)
	})
	if err == nil {
		s.setDeviceCookie(q.W, "", time.Unix(1, 0))
	}
	return nil, err
}
