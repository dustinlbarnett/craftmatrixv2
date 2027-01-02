# Control plane plumbing (M1)

Shared by all control plane modules, written and owned by M1.

| Package | Purpose |
| --- | --- |
| `httpapi` | Serves `contracts/api.openapi.yaml`. Checks the session, CSRF token, role and request before a handler runs |
| `db` | Connection pool and migrations, including River's tables |
| `secrets` | AES-256-GCM for the `_enc` columns |
| `events` | The `/events` stream |
| `s3` | Signed links and the few calls that copies of backups need, for any storage with the S3 protocol. The agent uses it too, but only with links |
| `db/dbtest`, `apitest`, `s3/s3test` | An empty database for each test, and a client that checks every answer against the contract, and a small storage in memory |

## Adding a module

1. Return `map[string]httpapi.Handler` with one function for each `operationId`. The contract decides the path, role and success status. Return an `*httpapi.Error` for a failure the user may see. Any other error is logged and shown as `internal`.
2. Use `HandleStream` for uploads, downloads and event streams. Bodies that are not JSON are neither read nor limited by the checks. A browser may send an `application/octet-stream` body in pieces (`pieces.go`). The handler still runs once and reads one body, and its context outlives each piece.
3. Write an audit event in the transaction of every change: `audit.By(q, audit.Succeeded).On("host", id, name).Write(ctx, tx)`. Refusals because of a role are recorded for you.
4. Encrypt with `box.Seal("table.column/"+id, value)`, so that a value copied to another row does not open.
5. For live updates, call `hub.Register(name, minRole, load)` once, and `hub.Changed(name, id)` after a commit. `minRole` must match the object's GET operation, because every Viewer can open the stream.
6. For an operation that a role on one server is enough for, add `x-server-access` to the contract. Without it only the role for all servers counts. A handler of a `list` must leave out what `q.Servers()` does not name, or the answer is refused. One that gets servers in its body asks `q.User.On(id, role)`. To look up jobs, backups and the like, a module returns a function for them in `Scopes()`. Events need an answer to `ForServers`, or only people who see all servers get them.
7. Wire the module in `cmd/api/main.go`.

An operation without a handler answers 404 and says so.

## Tests

Tests need a PostgreSQL 16 server where they may create databases. Without the variable they are skipped, except in CI.

```
docker run -d --name cm-test -e POSTGRES_PASSWORD=x -p 5432:5432 postgres:16
export CRAFTMATRIX_TEST_DATABASE_URL=postgres://postgres:x@localhost:5432/postgres
make check
```
