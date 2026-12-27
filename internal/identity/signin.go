package identity

import (
	"context"
	"crypto/subtle"
	"net/http"
	"time"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

func wrongState(message string) error { return httpapi.Conflict("wrong_state", message) }

func (s *Service) getSetupStatus(q *httpapi.Request) (any, error) {
	needed, err := setupNeeded(q.Context(), s.Pool)
	return map[string]bool{"needed": needed}, err
}

func (s *Service) createFirstAdmin(q *httpapi.Request) (any, error) {
	var in struct {
		SetupToken string `json:"setup_token"`
		Username   string `json:"username"`
		Password   string `json:"password"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	if needed, err := setupNeeded(ctx, s.Pool); err != nil {
		return nil, err
	} else if !needed {
		return nil, httpapi.Conflict("conflict", "An admin already exists. Sign in instead")
	}
	if err := s.attempt(ctx, map[string]int{ipKey(q.IP): ipFailures}); err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(in.SetupToken), []byte(s.setupToken)) != 1 {
		return nil, httpapi.Fail(403, "forbidden", "That is not the setup token. The API log shows the current one")
	}
	hash, err := hashPassword(ctx, in.Password)
	if err != nil {
		return nil, err
	}
	var a account
	err = s.changeAccounts(ctx, func(tx pgx.Tx) error {
		if needed, err := setupNeeded(ctx, tx); err != nil {
			return err
		} else if !needed {
			return httpapi.Conflict("conflict", "An admin already exists. Sign in instead")
		}
		if err := insertUser(ctx, tx, &a, in.Username, hash, "admin", false); err != nil {
			return err
		}
		e := audit.By(q, audit.Succeeded).On("user", a.id, a.name)
		e.ActorID, e.ActorName = a.id, a.name
		return e.Write(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	return a.view(), s.takeBack(ctx, ipKey(q.IP))
}

func (s *Service) login(q *httpapi.Request) (any, error) {
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	// Names that cannot exist all count as one, so that they cannot fill the table.
	key := "user:"
	if len(in.Username) <= 32 {
		key = userKey(in.Username)
	}
	if err := s.attempt(ctx, map[string]int{key: userFailures, ipKey(q.IP): ipFailures}); err != nil {
		return nil, err
	}

	var a account
	err := s.Pool.QueryRow(ctx, `SELECT `+accountColumns+` FROM users u WHERE lower(u.username) = lower($1)`, in.Username).Scan(a.fields()...)
	known := err == nil
	if err != nil && !db.NotFound(err) {
		return nil, err
	}
	stored := s.dummyHash
	if known {
		stored = a.passwordHash
	}
	right, err := checkPassword(ctx, stored, in.Password)
	if err != nil {
		return nil, err
	}
	if !known || !right || a.disabled != nil {
		e := audit.By(q, audit.Failed)
		if known {
			e.ActorID, e.ActorName = a.id, a.name
		} // The typed name is not recorded, because people type passwords there.
		if err := e.Write(ctx, s.Pool); err != nil {
			return nil, err
		}
		return nil, httpapi.Fail(401, "unauthenticated", "Wrong user name or password")
	}

	var x *session
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		// Read again with a lock: the account can have changed during the hash.
		var now account
		err := tx.QueryRow(ctx, `SELECT `+accountColumns+` FROM users u WHERE u.id = $1 FOR UPDATE`, a.id).Scan(now.fields()...)
		if db.NotFound(err) || err == nil && (now.passwordHash != a.passwordHash || now.disabled != nil) {
			return httpapi.Fail(401, "unauthenticated", "Wrong user name or password")
		}
		if err != nil {
			return err
		}
		if x, err = s.startSession(ctx, tx, q, now); err != nil {
			return err
		}
		trusted := false
		if now.mfaConfirmed != nil {
			if trusted, err = s.deviceTrusted(ctx, tx, q.Request, now.id); err != nil || !trusted {
				return err // verifyMfa records the sign-in
			}
			if err := s.passMFA(ctx, tx, q.W, x); err != nil {
				return err
			}
		}
		e := audit.By(q, audit.Succeeded).With("next_step", x.next()).With("trusted_device", trusted)
		e.ActorID, e.ActorName = now.id, now.name
		return e.Write(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	s.setCookie(q.W, x.token, x.expires)
	if err := s.takeBack(ctx, ipKey(q.IP)); err != nil {
		return nil, err
	}
	finish := s.forget
	if x.next() == stepEnterMFA {
		finish = s.unlock
	}
	if err := finish(ctx, x.user.name); err != nil {
		return nil, err
	}
	return x.view(), nil
}

func (s *Service) verifyMfa(q *httpapi.Request) (any, error) {
	var in struct {
		Code  string `json:"code"`
		Trust bool   `json:"trust_device"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	return s.withCode(q, in.Code, func(tx pgx.Tx, x *session, code string) (any, bool, error) {
		ctx := q.Context()
		if x.next() != stepEnterMFA {
			return nil, false, wrongState("This session does not wait for a code")
		}
		recovery := false
		ok, err := s.useTOTP(q, tx, x, code)
		if err != nil {
			return nil, false, err
		}
		if !ok {
			tag, err := tx.Exec(ctx, `UPDATE user_recovery_codes SET used_at = $3 WHERE user_id = $1 AND code_hash = $2 AND used_at IS NULL`,
				x.user.id, hashRecoveryCode(code), s.Now())
			if err != nil {
				return nil, false, err
			}
			recovery = tag.RowsAffected() == 1
			ok = recovery
		}
		if !ok {
			return nil, false, nil
		}
		if err := s.passMFA(ctx, tx, q.W, x); err != nil {
			return nil, false, err
		}
		if in.Trust {
			if err := s.trustDevice(ctx, tx, q, x.user.id); err != nil {
				return nil, false, err
			}
		}
		e := audit.By(q, audit.Succeeded).With("recovery_code", recovery).With("trust_device", in.Trust)
		e.Action = "login"
		return x.view(), true, e.Write(ctx, tx)
	})
}

func (s *Service) startMfaEnrollment(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	var out map[string]string
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		x, err := s.locked(q, tx)
		if err != nil {
			return err
		}
		if err := mayEnroll(x); err != nil {
			return err
		}
		secret := newTOTPSecret()
		if _, err := tx.Exec(ctx, `UPDATE users SET mfa_secret_enc = $2, mfa_last_step = NULL, updated_at = now() WHERE id = $1`,
			x.user.id, s.Box.Seal(mfaPlace(x.user.id), secret)); err != nil {
			return err
		}
		out = map[string]string{"secret": b32.EncodeToString(secret), "otpauth_uri": otpauthURI(x.user.name, secret)}
		return audit.By(q, audit.Succeeded).On("user", x.user.id, x.user.name).Write(ctx, tx)
	})
	return out, err
}

func (s *Service) confirmMfaEnrollment(q *httpapi.Request) (any, error) {
	var in struct {
		Code string `json:"code"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	return s.withCode(q, in.Code, func(tx pgx.Tx, x *session, code string) (any, bool, error) {
		ctx := q.Context()
		if err := mayEnroll(x); err != nil {
			return nil, false, err
		}
		if x.user.mfaSecret == nil {
			return nil, false, wrongState("Get a secret first")
		}
		if ok, err := s.useTOTP(q, tx, x, code); err != nil || !ok {
			return nil, false, err
		}
		now := s.Now()
		if _, err := tx.Exec(ctx, `UPDATE users SET mfa_confirmed_at = $2, updated_at = now() WHERE id = $1`, x.user.id, now); err != nil {
			return nil, false, err
		}
		x.user.mfaConfirmed = &now
		codes, hashes := newRecoveryCodes()
		if _, err := tx.Exec(ctx, `DELETE FROM user_recovery_codes WHERE user_id = $1`, x.user.id); err != nil {
			return nil, false, err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO user_recovery_codes (user_id, code_hash) SELECT $1, unnest($2::bytea[])`, x.user.id, hashes); err != nil {
			return nil, false, err
		}
		if err := s.passMFA(ctx, tx, q.W, x); err != nil {
			return nil, false, err
		}
		if err := endSessions(ctx, tx, x.user.id, x.tokenHash); err != nil {
			return nil, false, err
		}
		return map[string]any{"recovery_codes": codes}, true, audit.By(q, audit.Succeeded).On("user", x.user.id, x.user.name).Write(ctx, tx)
	})
}

func mfaPlace(userID string) string { return "users.mfa_secret_enc/" + userID }

func mayEnroll(x *session) error {
	switch x.next() {
	case stepEnrollMFA:
		return nil
	case stepChangePassword:
		return wrongState("Change your password first")
	}
	return wrongState("Multi-factor authentication is already set up. An admin can reset it")
}

// withCode throttles and runs a check of a code. check reports whether the
// code was right, and its changes are kept only then.
func (s *Service) withCode(q *httpapi.Request, code string, check func(tx pgx.Tx, x *session, code string) (any, bool, error)) (any, error) {
	ctx := q.Context()
	keys := map[string]int{userKey(q.User.Name): userFailures, ipKey(q.IP): ipFailures}
	if err := s.attempt(ctx, keys); err != nil {
		return nil, err
	}
	var out any
	right := false
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		x, err := s.locked(q, tx)
		if err != nil {
			return err
		}
		out, right, err = check(tx, x, code)
		return err
	})
	if err != nil {
		if isAPIError(err) { // the code was never checked
			s.takeBack(ctx, userKey(q.User.Name), ipKey(q.IP))
		}
		return nil, err
	}
	if !right {
		e := audit.By(q, audit.Failed)
		if err := e.Write(ctx, s.Pool); err != nil {
			return nil, err
		}
		return nil, httpapi.Fail(401, "unauthenticated", "Wrong code")
	}
	if err := s.takeBack(ctx, ipKey(q.IP)); err != nil {
		return nil, err
	}
	return out, s.forget(ctx, q.User.Name)
}

// useTOTP checks a code and makes it unusable from then on.
func (s *Service) useTOTP(q *httpapi.Request, tx pgx.Tx, x *session, code string) (bool, error) {
	secret, err := s.Box.Unseal(mfaPlace(x.user.id), x.user.mfaSecret)
	if err != nil {
		return false, err
	}
	last := int64(0)
	if x.user.mfaLastStep != nil {
		last = *x.user.mfaLastStep
	}
	step, ok := matchTOTP(secret, code, s.Now(), last)
	if !ok {
		return false, nil
	}
	_, err = tx.Exec(q.Context(), `UPDATE users SET mfa_last_step = $2 WHERE id = $1`, x.user.id, step)
	return err == nil, err
}

func (s *Service) passMFA(ctx context.Context, tx pgx.Tx, w http.ResponseWriter, x *session) error {
	if _, err := tx.Exec(ctx, `UPDATE sessions SET mfa_passed = true WHERE token_hash = $1`, x.tokenHash); err != nil {
		return err
	}
	x.mfaPassed = true
	return s.complete(ctx, tx, w, x)
}

func (s *Service) getSession(q *httpapi.Request) (any, error) {
	x, err := s.find(q.Context(), s.Pool, q.Request, "")
	if err != nil {
		return nil, err
	}
	if x == nil {
		return nil, errSignInAgain
	}
	return x.view(), nil
}

func (s *Service) logout(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	c, err := q.Cookie(cookieName)
	if err != nil {
		return nil, errSignInAgain
	}
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, hash(c.Value)); err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).Write(ctx, tx)
	})
	if err == nil {
		s.setCookie(q.W, "", time.Unix(1, 0))
	}
	return nil, err
}

func (s *Service) changeOwnPassword(q *httpapi.Request) (any, error) {
	var in struct {
		Current string `json:"current_password"`
		New     string `json:"new_password"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	x, err := s.find(ctx, s.Pool, q.Request, "")
	if err != nil {
		return nil, err
	}
	if x == nil {
		return nil, errSignInAgain
	}
	if x.next() == stepEnterMFA {
		return nil, httpapi.Fail(http.StatusForbidden, "mfa_required", "Enter your code first")
	}
	if in.New == in.Current {
		return nil, httpapi.Invalid("The new password must be different")
	}
	keys := map[string]int{userKey(x.user.name): userFailures, ipKey(q.IP): ipFailures}
	if err := s.attempt(ctx, keys); err != nil {
		return nil, err
	}
	right, err := checkPassword(ctx, x.user.passwordHash, in.Current)
	if err != nil {
		return nil, err
	}
	if !right {
		if err := audit.By(q, audit.Failed).On("user", x.user.id, x.user.name).Write(ctx, s.Pool); err != nil {
			return nil, err
		}
		return nil, httpapi.Fail(401, "unauthenticated", "Your current password is wrong")
	}
	newHash, err := hashPassword(ctx, in.New)
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		now, err := s.locked(q, tx)
		if err != nil {
			return err
		}
		if now.user.passwordHash != x.user.passwordHash {
			return httpapi.Conflict("conflict", "Your password was changed at the same time. Try again")
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2, must_change_password = false, updated_at = now() WHERE id = $1`, x.user.id, newHash); err != nil {
			return err
		}
		now.user.mustChange = false
		if err := endSessions(ctx, tx, x.user.id, x.tokenHash); err != nil {
			return err
		}
		if err := forgetDevices(ctx, tx, x.user.id, deviceHash(q.Request)); err != nil {
			return err
		}
		if x.user.mustChange {
			if err := s.complete(ctx, tx, q.W, now); err != nil {
				return err
			}
		}
		return audit.By(q, audit.Succeeded).On("user", x.user.id, x.user.name).Write(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	return nil, s.takeBack(ctx, userKey(x.user.name), ipKey(q.IP))
}
