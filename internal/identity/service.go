// Package identity is module M1: accounts, sign-in, sessions and roles.
// See README.md.
package identity

import (
	"context"
	"crypto/rand"
	"log/slog"
	"time"

	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/platform/secrets"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Config struct {
	Pool *pgxpool.Pool
	Box  *secrets.Box
	// InsecureCookie drops the Secure flag of the session cookie. Only for
	// development over plain HTTP.
	InsecureCookie bool
	// Now is replaced in tests.
	Now func() time.Time
}

type Service struct {
	Config
	setupToken string
	dummyHash  string // checked when a user does not exist, to take the same time
}

// New prepares the module. If there is no account yet, it logs the setup token
// that creates the first admin.
func New(ctx context.Context, cfg Config) (*Service, error) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	s := &Service{Config: cfg, setupToken: rand.Text()}
	var err error
	if s.dummyHash, err = hashPassword(ctx, rand.Text()); err != nil {
		return nil, err
	}
	needed, err := setupNeeded(ctx, s.Pool)
	if err != nil {
		return nil, err
	}
	if needed {
		slog.Info("No account exists yet. Open the console and create the first admin with this setup token", "setup_token", s.setupToken)
	}
	return s, nil
}

// SetupToken is the token that New logged.
func (s *Service) SetupToken() string { return s.setupToken }

// Handlers returns the operations of this module.
func (s *Service) Handlers() map[string]httpapi.Handler {
	return map[string]httpapi.Handler{
		"getSetupStatus":       s.getSetupStatus,
		"createFirstAdmin":     s.createFirstAdmin,
		"login":                s.login,
		"verifyMfa":            s.verifyMfa,
		"startMfaEnrollment":   s.startMfaEnrollment,
		"confirmMfaEnrollment": s.confirmMfaEnrollment,
		"forgetTrustedDevices": s.forgetTrustedDevices,
		"getSession":           s.getSession,
		"logout":               s.logout,
		"changeOwnPassword":    s.changeOwnPassword,
		"listUsers":            s.listUsers,
		"createUser":           s.createUser,
		"updateUser":           s.updateUser,
		"deleteUser":           s.deleteUser,
		"resetUserCredentials": s.resetUserCredentials,
		"listAuditEvents":      s.listAuditEvents,
	}
}

// Run removes expired sessions, trusted devices and old throttle rows until ctx ends.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if err := s.cleanup(ctx); err != nil && ctx.Err() == nil {
			slog.Error("removing old sessions", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Service) cleanup(ctx context.Context) error {
	now := s.Now()
	if _, err := s.Pool.Exec(ctx, `DELETE FROM sessions WHERE expires_at < $1 OR last_used_at < $2`, now, now.Add(-idleLife)); err != nil {
		return err
	}
	if _, err := s.Pool.Exec(ctx, `DELETE FROM trusted_devices WHERE expires_at < $1`, now); err != nil {
		return err
	}
	_, err := s.Pool.Exec(ctx, `DELETE FROM login_throttles
		WHERE window_started_at < $1 AND coalesce(locked_until, $2) <= $2`, now.Add(-throttleWindow), now)
	return err
}

func setupNeeded(ctx context.Context, q db.Querier) (needed bool, err error) {
	err = q.QueryRow(ctx, `SELECT NOT EXISTS (SELECT FROM users)`).Scan(&needed)
	return needed, err
}
