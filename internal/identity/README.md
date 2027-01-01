# Identity and audit (M1)

Local accounts, multi-factor authentication, roles, sessions and the audit log. Owns `users`, `server_access`, `user_recovery_codes`, `sessions`, `trusted_devices`, `login_throttles` and `audit_events`.

## Interface

- `identity.Service` implements `httpapi.Auth`, `Handlers()` and `Run(ctx)`, which removes expired sessions and trusted devices.
- `audit.Event` is how every module writes to the audit log. Nothing else inserts into `audit_events`. The log only grows. What came of an `accepted` event is looked up when it is read, see `acceptedResult`. A new kind of work that is no job needs a case there.

## Rules

| Topic | Rule |
| --- | --- |
| First admin | Needs the setup token, which is logged at each start until an account exists |
| Order of sign-in | Password, code, change of a temporary password, setup of the second factor. A session reaches only `/auth/*` until all are done |
| Sessions | 12 hours, 2 hours without use, and 15 minutes to finish signing in. Only hashes are stored |
| Roles | Read for every request, so a changed role or disabled account counts at once |
| Roles on single servers | Rows in `server_access` add to the role for all servers and never take from it. `limited` users have nothing else. Each operation says in the contract with `x-server-access` whether such a role counts. An admin has none, and those on removed servers do not count |
| Passwords | Argon2id with 64 MiB and 3 passes, at most 4 at the same time |
| Codes | TOTP, one step of tolerance, each code once. 10 recovery codes with 80 random bits |
| Trusted devices | A browser can skip the code for 30 days from the last code, for one account. The password is always needed. Signing out keeps the trust. A new password forgets the other devices, and a reset or disabled account forgets all. Only hashes are stored |
| Failed tries | After 5 for an account or 30 for an address in 15 minutes, each further one doubles the wait, from 30 seconds to 15 minutes |
| Last admin | The last active admin cannot be removed, disabled or demoted |

A right password does not clear the count while the code is missing. Otherwise a stolen password would allow endless guesses of the code.

The audit log records failed sign-ins without the typed name if no such account exists, because people type passwords into that field.
