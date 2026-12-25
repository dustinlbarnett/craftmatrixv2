package identity

import (
	"context"
	"net/netip"
	"strings"
	"time"

	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

const (
	throttleWindow = 15 * time.Minute
	userFailures   = 5  // then every further try waits longer
	ipFailures     = 30 // several people can share an address
	firstLock      = 30 * time.Second
	longestLock    = 15 * time.Minute
)

func userKey(username string) string { return "user:" + strings.ToLower(username) }

// ipKey groups IPv6 addresses by /64, because one person usually has them all.
func ipKey(ip netip.Addr) string {
	if ip.Is6() {
		p, _ := ip.Prefix(64)
		return "ip:" + p.String()
	}
	return "ip:" + ip.String()
}

// attempt counts a try before it is checked, so that many tries at once cannot
// pass together. A key over its limit is locked, and each further failure
// doubles the wait. It returns rate_limited while a key is locked.
func (s *Service) attempt(ctx context.Context, limits map[string]int) error {
	now := s.Now()
	var wait time.Duration
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		keys := []string{}
		for k := range limits {
			keys = append(keys, k)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO login_throttles (key, window_started_at)
			SELECT k, $2 FROM unnest($1::text[]) k ORDER BY k ON CONFLICT DO NOTHING`, keys, now); err != nil {
			return err
		}
		type row struct {
			Key      string
			Failures int
			Started  time.Time
			Locked   *time.Time
		}
		rows, err := tx.Query(ctx, `SELECT key, failures, window_started_at, locked_until FROM login_throttles
			WHERE key = ANY($1) ORDER BY key FOR UPDATE`, keys)
		if err != nil {
			return err
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
		if err != nil {
			return err
		}
		for _, r := range list {
			if r.Locked != nil && r.Locked.After(now) {
				wait = max(wait, r.Locked.Sub(now))
			}
		}
		if wait > 0 {
			return nil // a refused try does not make the lock longer
		}
		for _, r := range list {
			if now.Sub(r.Started) > throttleWindow && (r.Locked == nil || now.Sub(*r.Locked) > throttleWindow) {
				r.Failures, r.Started = 0, now
			}
			r.Failures++
			var until *time.Time
			if over := r.Failures - limits[r.Key]; over >= 0 {
				t := now.Add(min(firstLock<<min(over, 10), longestLock))
				until = &t
			}
			if _, err := tx.Exec(ctx, `UPDATE login_throttles SET failures = $2, window_started_at = $3, locked_until = $4 WHERE key = $1`,
				r.Key, r.Failures, r.Started, until); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if wait > 0 {
		e := httpapi.Fail(429, "rate_limited", "Too many failed tries. Wait a moment and try again")
		e.RetryAfter = wait
		return e
	}
	return nil
}

// takeBack undoes the count of a try that turned out to be right.
func (s *Service) takeBack(ctx context.Context, keys ...string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE login_throttles SET failures = greatest(failures - 1, 0),
		locked_until = CASE WHEN locked_until > $2 THEN $2 ELSE locked_until END WHERE key = ANY($1)`, keys, s.Now())
	return err
}

// unlock ends the lock of a right password but keeps the count, because the
// second factor is still missing. Otherwise a stolen password would allow
// endless guesses of the code.
func (s *Service) unlock(ctx context.Context, username string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE login_throttles SET locked_until = $2 WHERE key = $1 AND locked_until > $2`, userKey(username), s.Now())
	return err
}

// forget clears a user's failures after a complete sign-in.
func (s *Service) forget(ctx context.Context, username string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM login_throttles WHERE key = $1`, userKey(username))
	return err
}
