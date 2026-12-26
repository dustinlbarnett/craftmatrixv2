# CraftMatrix

A self-hosted platform for running Minecraft servers and Velocity proxies on your own Linux hosts. A Go control plane talks to a Go agent on each host, and a React web console talks to the control plane. PostgreSQL stores the data.

## Install

On a Linux machine with Docker:

```
git clone https://github.com/dustinlbarnett/craftmatrixv2.git craftmatrix
cd craftmatrix
sudo ./craftmatrix install
```

The [install guide](docs/install-guide.md) explains each step, how to add game hosts, and how to fix problems.

The rest of this page is for people who work on the code. This repository holds the shared contracts, the mocks that check them, and one directory for each module.

## Contracts

| File | What it settles |
| --- | --- |
| [docs/feature-map.md](docs/feature-map.md) | Every first release feature with its API operation, agent action and tables |
| [contracts/api.openapi.yaml](contracts/api.openapi.yaml) | What the web UI can ask the control plane to do, and which role may do it |
| [contracts/agent-protocol.md](contracts/agent-protocol.md) | Rules between the control plane and a host: enrollment, operations, clean stop, networking |
| [contracts/agent.openapi.yaml](contracts/agent.openapi.yaml) | The exact agent requests and responses |
| [contracts/db/0001_init.sql](contracts/db/0001_init.sql) | The PostgreSQL tables, with the owning module on each |

Decisions behind the contracts, and the assumptions still open, are in [docs/decisions.md](docs/decisions.md).

## Repository layout

| Path | Owner |
| --- | --- |
| `contracts/`, `docs/`, `cmd/mock-api/`, `cmd/mock-agent/`, `internal/speccheck/`, `internal/mocklog/` | M0 |
| `pkg/enroll/` | M0 draft, used by M2 and M4 |
| `internal/identity/` | M1 |
| `internal/platform/` | M1, shared by all control plane modules: `httpapi`, `db`, `secrets` and `events` |
| `internal/hosts/`, `internal/jobs/` | M2 |
| `internal/lifecycle/` | M3 |
| `cmd/agent/`, `internal/agent/core/` | M4 |
| `internal/agent/ops/` | M5 |
| `internal/imports/`, `internal/agent/unpack/` | M6 |
| `internal/plugins/` | M9 |
| `internal/observe/`, `internal/agent/observe/` | M10 |
| `web/` | M7 |
| `cmd/api/`, `deploy/`, `craftmatrix`, `docs/install-guide.md`, `web/e2e-live/` | M8 |

## Working in parallel

- Each module owns its own directories and database tables, and reaches other modules only through the contracts. Every table and operation names its owning module.
- Each module ships its own tests, and keeps the README in its directory up to date with the interfaces it offers.
- A contract change goes in its own pull request, and is reviewed before any code depends on it. `docs/feature-map.md` has to change with it when an operation, action or table is added or removed, or the tests fail.
- In the YAML contracts, put quotes around a description inside `{...}` that contains a comma. Otherwise the schema breaks.

## Checks

The same checks run on every pull request.

```
make check        # formatting, vet, build and Go tests
make lint-specs   # OpenAPI lint, needs Node.js
make check-db     # schema and its rules, needs an EMPTY PostgreSQL 16 database in DATABASE_URL
```

`sudo deploy/test/run.sh` installs everything and tests it on two clean hosts, see [deploy](deploy/README.md).

The pipeline also checks `web/` once it has a `package.json`: `npm ci`, then the `lint`, `generate:check`, `typecheck`, `test` and `build` scripts, skipping any that do not exist. A second job runs `npm run e2e`, the browser tests against the mock API.

## Mocks

Both need Go 1.26 or newer. They check every request and answer against the contract, so a mock that drifts from it fails loudly.

```
go run ./cmd/mock-api      # http://127.0.0.1:8080/api/v1
go run ./cmd/mock-agent    # http://127.0.0.1:9443/v1
go test ./...
```

- **Mock API**, for M7: has two hosts, a proxy with two servers, a group and a schedule. Sign in as `admin`, `operator` or `viewer` with password `mock-password` and code `000000`. New users and reset accounts have the same password, and must first choose a new one, which the mock ignores. Data is in memory. Schedules do not fire by themselves. It accepts any CurseForge key except `bad-key`.
- **Mock agent**, for M2 and M3: starts no containers. With `-token`, it waits for enrollment and then uses mutual TLS like a real agent. Without it, it serves plain HTTP.

Both can simulate trouble. The mock agent's controls listen on `127.0.0.1:9444`.

| Mock | Request | Effect |
| --- | --- | --- |
| API | `POST /__mock/fail-next {"type":"stop","code":"stop_timeout"}` | The next stop job fails |
| API | `POST /__mock/hosts/{id}/status {"status":"offline"}` | A host goes offline |
| API | `POST /__mock/fail-next {"type":"restart","code":"config_rolled_back"}` | The next restart rejects staged plugins, settings and files |
| API | `POST /__mock/fail-next {"type":"enroll","code":"enrollment_failed"}` | The next new host fails to enroll. `agent_unreachable` works too |
| API | `POST /__mock/fail-next {"type":"configure_proxy","code":"config_rolled_back"}` | The next change to a proxy's servers fails and is undone |
| API | `POST /__mock/schedules/{id}/run` | Runs a schedule now |
| API | `POST /__mock/reset` | Restores the sample data, ends all sessions and forgets running jobs |
| Agent | `POST /__mock/fail-next {"action":"deploy","code":"image_pull_failed"}` | The next deployment fails |
| Agent | `POST /__mock/offline {"seconds":10}` | Drops connections while work continues |
| Agent | `POST /__mock/restart` | Interrupts running operations |

## Job states

| State | Meaning |
| --- | --- |
| `waiting` | Part of a batch, and not its turn yet. Does not block the instance |
| `queued` | Accepted, about to be sent to the agent |
| `running` | The agent is working |
| `disconnected` | The connection was lost while running. The agent continues, and the result follows |
| `succeeded`, `failed`, `canceled` | Finished |
| `skipped` | An earlier job in the batch failed, so this one never ran |

A batch runs its jobs one at a time. It is used for group restarts, and for changes that touch both a server and its proxy. Only a change to a proxy's servers is undone when a job fails. An instance has at most one `queued`, `running` or `disconnected` job, which the database enforces.
