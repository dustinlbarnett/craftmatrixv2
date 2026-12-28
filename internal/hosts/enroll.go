package hosts

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/pkg/enroll"

	"github.com/jackc/pgx/v5"
)

const (
	tokenLife     = time.Hour
	enrollTimeout = 15 * time.Second
)

func tokenPlace(hostID string) string { return "host_enrollment_tokens.secret_enc/" + hostID }

// newToken replaces a host's token and returns the HostEnrollment.
func (s *Service) newToken(q *httpapi.Request, tx pgx.Tx, hostID string) (obj, error) {
	ctx := q.Context()
	t := enroll.NewToken(hostID, s.CA.Cert)
	expires := time.Now().Add(tokenLife)
	if _, err := tx.Exec(ctx, `DELETE FROM host_enrollment_tokens WHERE host_id = $1 AND used_at IS NULL`, hostID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO host_enrollment_tokens (host_id, secret_enc, expires_at, created_by) VALUES ($1, $2, $3, $4)`,
		hostID, s.Box.Seal(tokenPlace(hostID), t.Secret), expires, q.User.ID); err != nil {
		return nil, err
	}
	host, err := s.view(ctx, tx, hostID)
	if err != nil {
		return nil, err
	}
	command, err := s.commandFor(q, tx, hostID)
	return obj{"host": host, "token": t.String(), "expires_at": expires.UTC(), "install": command}, err
}

func (s *Service) renewEnrollmentToken(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	var out obj
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `SELECT name FROM hosts WHERE id = $1 AND removed_at IS NULL FOR NO KEY UPDATE`, q.ID()).Scan(&name)
		if db.NotFound(err) {
			return httpapi.NotFound("host")
		}
		if err != nil {
			return err
		}
		if out, err = s.newToken(q, tx, q.ID()); err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).On("host", q.ID(), name).Write(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	s.Hub.Changed("host", q.ID())
	return out, nil
}

func (s *Service) enrollHost(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	h, err := s.view(ctx, s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	if h["status"] != "online" {
		if err := s.tryEnroll(ctx, q.ID(), audit.By(q, audit.Succeeded)); err != nil {
			return nil, err
		}
	}
	return s.view(ctx, s.Pool, q.ID())
}

// enrollAll tries every host that waits, at the same time.
func (s *Service) enrollAll(ctx context.Context) {
	rows, err := s.Pool.Query(ctx, `SELECT h.id::text, t.expires_at FROM hosts h JOIN host_enrollment_tokens t ON t.host_id = h.id
		WHERE t.used_at IS NULL AND h.status <> 'online' AND h.removed_at IS NULL AND t.expires_at > $1`, s.lastTick)
	var id string
	var expires time.Time
	now := time.Now()
	if err == nil {
		_, err = pgx.ForEachRow(rows, []any{&id, &expires}, func() error {
			if expires.Before(now) {
				s.Hub.Changed("host", id) // the token expired since the last round
				return nil
			}
			id := id
			s.background(func(ctx context.Context) {
				err := s.tryEnroll(ctx, id, audit.System("enrollHost", audit.Succeeded))
				var expected *httpapi.Error
				if err != nil && !errors.As(err, &expected) && ctx.Err() == nil {
					slog.Error("enrolling a host", "host", id, "error", err)
				}
			})
			return nil
		})
	}
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("finding hosts to enroll", "error", err)
		}
		return
	}
	s.lastTick = now
}

func (s *Service) enrollLock(hostID string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.enrolls[hostID]
	if m == nil {
		m = &sync.Mutex{}
		s.enrolls[hostID] = m
	}
	return m
}

// tryEnroll makes one attempt. by is the audit event for a success.
func (s *Service) tryEnroll(ctx context.Context, hostID string, by audit.Event) error {
	lock := s.enrollLock(hostID)
	if !lock.TryLock() {
		return httpapi.Conflict("agent_unreachable", "A connection attempt is already running")
	}
	defer lock.Unlock()

	var address, tokenID, status string
	var port int
	var firewalled bool
	var secret []byte
	var expires time.Time
	err := s.Pool.QueryRow(ctx, `SELECT `+agentAt+`, h.agent_port, h.behind_firewall, h.status, t.id, t.secret_enc, t.expires_at
		FROM hosts h JOIN host_enrollment_tokens t ON t.host_id = h.id
		WHERE h.id = $1 AND h.removed_at IS NULL AND t.used_at IS NULL`, hostID).Scan(&address, &port, &firewalled, &status, &tokenID, &secret, &expires)
	if db.NotFound(err) {
		return httpapi.Conflict("enrollment_failed", "This host has no enrollment token. Create a new one")
	}
	if err != nil {
		return err
	}
	if status == "online" {
		return nil
	}
	if time.Now().After(expires) {
		return httpapi.Conflict("enrollment_failed", "The enrollment token has expired. Create a new one")
	}
	if secret, err = s.Box.Unseal(tokenPlace(hostID), secret); err != nil {
		return err
	}
	own, err := s.conns.ownCert()
	if err != nil {
		return err
	}
	ca := sha256.Sum256(s.CA.Cert.Raw)
	addr := net.JoinHostPort(address, strconv.Itoa(port))
	try, cancel := context.WithTimeout(ctx, enrollTimeout)
	defer cancel()
	var internal error // our own fault, not the agent's
	_, err = enroll.EnrollThrough(try, s.conns.dialer(firewalled), s.CA, own, addr, enroll.Token{HostID: hostID, Secret: secret, CASHA256: ca[:]}, func(der []byte, key string) error {
		internal = s.signed(ctx, hostID, tokenID, der, key)
		return internal
	})
	if internal != nil {
		return internal
	}
	unreachable := errors.Is(err, enroll.ErrUnreachable) || errors.Is(err, context.DeadlineExceeded)
	if err != nil && !unreachable {
		// The agent refuses a second enrollment. If the last one was cut off
		// before we knew that it worked, the new certificate proves it now.
		if done, checkErr := s.alreadyEnrolled(try, hostID, tokenID); checkErr != nil {
			return checkErr
		} else if done {
			err = nil
		}
	}
	if err != nil {
		var message *string
		out := httpapi.Conflict("agent_unreachable", "Nothing answers at "+addr+" yet")
		if firewalled {
			out = httpapi.Conflict("agent_unreachable", "The host has not connected to the control plane through WireGuard yet")
		}
		if !unreachable {
			text := fmt.Sprintf("Something answered at %s but did not pass the checks: %s", addr, shorten(err.Error(), 300))
			message = &text
			out = httpapi.Conflict("enrollment_failed", text)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := s.Pool.Exec(ctx, `UPDATE host_enrollment_tokens SET last_tried_at = now(), last_error = $2 WHERE id = $1`, tokenID, message); err != nil {
			return err
		}
		s.Hub.Changed("host", hostID)
		return out
	}
	if err := s.pollNow(ctx, hostID, &by); err != nil {
		slog.Warn("reading the status of a host that was just enrolled", "host", hostID, "error", err)
		return httpapi.Conflict("agent_unreachable", "The host is enrolled but did not report yet. It is tried again")
	}
	return nil
}

// signed stores a new certificate and the WireGuard key before the agent gets
// the certificate, so that nothing is lost if we stop right after.
func (s *Service) signed(ctx context.Context, hostID, tokenID string, der []byte, key string) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		// The token can have been replaced, or the host removed, in the meantime.
		var mode string
		err := tx.QueryRow(ctx, `SELECT h.network_mode FROM hosts h JOIN host_enrollment_tokens t ON t.host_id = h.id
			WHERE t.id = $1 AND t.used_at IS NULL AND h.removed_at IS NULL FOR NO KEY UPDATE`, tokenID).Scan(&mode)
		if db.NotFound(err) {
			return httpapi.Conflict("enrollment_failed", "The enrollment token was replaced")
		}
		if err != nil {
			return err
		}
		if mode == "wireguard" {
			if key == "" {
				return s.refuse(ctx, tokenID, "The host was installed without WireGuard. Run the install command from the console again")
			}
			// A host behind a firewall named its key before, and this answer came
			// through the connection that uses it.
			_, err := tx.Exec(ctx, `UPDATE hosts SET wireguard_public_key = $2 WHERE id = $1 AND NOT behind_firewall`, hostID, key)
			if db.IsUnique(err, "hosts_wireguard_key") {
				return s.refuse(ctx, tokenID, "Another host already uses this WireGuard key. Was the machine copied?")
			}
			if err != nil {
				return err
			}
		}
		return record(ctx, tx, hostID, der)
	})
}

// refuse stores why an enrollment failed, outside the transaction that is
// about to be undone.
func (s *Service) refuse(ctx context.Context, tokenID, message string) error {
	s.background(func(ctx context.Context) {
		if _, err := s.Pool.Exec(ctx, `UPDATE host_enrollment_tokens SET last_tried_at = now(), last_error = $2 WHERE id = $1`, tokenID, message); err != nil {
			slog.Error("storing an enrollment error", "error", err)
		}
	})
	return httpapi.Conflict("enrollment_failed", message)
}

// alreadyEnrolled reports whether the agent has a certificate that was signed
// for this token.
func (s *Service) alreadyEnrolled(ctx context.Context, hostID, tokenID string) (bool, error) {
	var signed bool
	if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM agent_certificates WHERE host_id = $1 AND revoked_at IS NULL)`, hostID).Scan(&signed); err != nil || !signed {
		return false, err
	}
	c, err := s.conns.get(ctx, hostID)
	if err != nil {
		return false, err
	}
	var st agentapi.Status
	if c.Call(ctx, "GET", "/status", nil, &st) != nil || c.peer() == nil {
		return false, nil
	}
	return signedFor(ctx, s.Pool, tokenID, c.peer())
}

// signedFor reports whether a certificate is newer than a token. Certificates
// carry the time of signing as their end minus their fixed life, in seconds.
func signedFor(ctx context.Context, q db.Querier, tokenID string, cert *x509.Certificate) (ok bool, err error) {
	err = q.QueryRow(ctx, `SELECT date_trunc('second', created_at) <= $2 FROM host_enrollment_tokens WHERE id = $1`,
		tokenID, cert.NotAfter.Add(-enroll.AgentCertLife)).Scan(&ok)
	return ok, err
}

// finishEnrollment uses up an open token if the host just answered with a
// certificate that was signed for it.
func (s *Service) finishEnrollment(ctx context.Context, tx pgx.Tx, hostID, name string, cert *x509.Certificate, by *audit.Event) (bool, error) {
	var tokenID string
	err := tx.QueryRow(ctx, `SELECT id FROM host_enrollment_tokens WHERE host_id = $1 AND used_at IS NULL`, hostID).Scan(&tokenID)
	if db.NotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if ok, err := signedFor(ctx, tx, tokenID, cert); err != nil || !ok {
		return false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE host_enrollment_tokens SET used_at = now(), last_tried_at = now(), last_error = NULL WHERE id = $1`, tokenID); err != nil {
		return false, err
	}
	if err := revokeOthers(ctx, tx, hostID, cert); err != nil {
		return false, err
	}
	e := audit.System("enrollHost", audit.Succeeded)
	if by != nil {
		e = *by
	}
	return true, e.On("host", hostID, name).Write(ctx, tx)
}

func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}
