# Development

This page is for people who work on the code. The [main README](../README.md) is about running CraftMatrix. This repository holds the shared contracts, the mocks that check them, and one directory for each module.

## Contracts

| File | What it settles |
| --- | --- |
| [docs/feature-map.md](feature-map.md) | Every first release feature with its API operation, agent action and tables |
| [contracts/api.openapi.yaml](../contracts/api.openapi.yaml) | What the web UI can ask the control plane to do, and which role may do it |
| [contracts/agent-protocol.md](../contracts/agent-protocol.md) | Rules between the control plane and a host: enrollment, operations, clean stop, networking |
| [contracts/agent.openapi.yaml](../contracts/agent.openapi.yaml) | The exact agent requests and responses |
| [contracts/db/0001_init.sql](../contracts/db/0001_init.sql) | The PostgreSQL tables, with the owning module on each |
| [contracts/db/0002_backups.sql](../contracts/db/0002_backups.sql) | What backups add to them |
| [contracts/db/0003_backup_storage.sql](../contracts/db/0003_backup_storage.sql) | What cloud storage for backups adds |
| [contracts/db/0004_agent_updates.sql](../contracts/db/0004_agent_updates.sql) | What agent updates from the console add |
| [contracts/db/0005_version_changes.sql](../contracts/db/0005_version_changes.sql) | What changing the version of a server adds |
| [contracts/db/0006_shared_players.sql](../contracts/db/0006_shared_players.sql) | What bans and a whitelist for all servers add |
| [contracts/db/0007_alerts.sql](../contracts/db/0007_alerts.sql) | What alerts add |
| [contracts/db/0008_trusted_devices.sql](../contracts/db/0008_trusted_devices.sql) | What devices that skip the sign-in code add |
| [contracts/db/0009_modpacks.sql](../contracts/db/0009_modpacks.sql) | What modpacks add |
| [contracts/db/0010_packs.sql](../contracts/db/0010_packs.sql) | What data packs and resource packs add |
| [contracts/db/0011_worlds.sql](../contracts/db/0011_worlds.sql) | What replacing worlds and worlds from CurseForge add |
| [contracts/db/0012_backup_modpacks.sql](../contracts/db/0012_backup_modpacks.sql) | What backups of modpack servers add |
| [contracts/db/0013_bedrock.sql](../contracts/db/0013_bedrock.sql) | What Bedrock servers add |
| [contracts/db/0014_bedrock_players.sql](../contracts/db/0014_bedrock_players.sql) | What Bedrock players on a proxy add |
| [contracts/db/0015_lobbies.sql](../contracts/db/0015_lobbies.sql) | What portals in a lobby add |
| [contracts/db/0016_server_packs.sql](../contracts/db/0016_server_packs.sql) | What uploaded server packs add |
| [contracts/db/0017_firewalled_hosts.sql](../contracts/db/0017_firewalled_hosts.sql) | What hosts behind a firewall add |
| [contracts/db/0018_server_speed.sql](../contracts/db/0018_server_speed.sql) | What the speed of servers adds to the performance history |
| [contracts/db/0019_more_schedules.sql](../contracts/db/0019_more_schedules.sql) | What scheduled starts, stops and commands add |
| [contracts/db/0020_moves.sql](../contracts/db/0020_moves.sql) | What moving and copying servers add |
| [contracts/db/0021_neoforge.sql](../contracts/db/0021_neoforge.sql) | What NeoForge servers add |
| [contracts/db/0022_server_access.sql](../contracts/db/0022_server_access.sql) | What roles on single servers add |
| [contracts/db/0023_lag_alerts.sql](../contracts/db/0023_lag_alerts.sql) | What alerts about slow servers add |
| [contracts/db/0024_restore_parts.sql](../contracts/db/0024_restore_parts.sql) | What bringing back single files of a backup adds |
| [contracts/db/0025_player_history.sql](../contracts/db/0025_player_history.sql) | What the history of players adds |

Decisions behind the contracts, and the assumptions still open, are in [docs/decisions.md](decisions.md).

## Repository layout

| Path | Owner |
| --- | --- |
| `contracts/`, `docs/`, `cmd/mock-api/`, `cmd/mock-agent/`, `internal/speccheck/`, `internal/mocklog/` | M0 |
| `pkg/enroll/` | M0 draft, used by M2 and M4 |
| `internal/identity/` | M1 |
| `internal/platform/` | M1, shared by all control plane modules: `httpapi`, `db`, `secrets`, `events` and `s3`, which M5 uses too |
| `internal/hosts/`, `internal/jobs/` | M2 |
| `internal/lifecycle/` | M3 |
| `internal/properties/` | M3, used by M5 too: which entries of server.properties people can add to a Java server |
| `internal/bedrock/` | M3, used by M5 and M11 too: the settings, versions and names of Bedrock servers |
| `cmd/agent/`, `internal/agent/core/` | M4 |
| `internal/agent/ops/` | M5 |
| `internal/imports/`, `internal/agent/unpack/` | M6 |
| `internal/plugins/` | M9 |
| [`lobby/`](../lobby/README.md) | M9, used by M3 too: the plugin for portals in a lobby |
| [`protect/`](../protect/README.md) | M9: the plugin that lets only operators change a server |
| `internal/observe/`, `internal/agent/observe/` | M10 |
| `internal/updates/` | M11 |
| `internal/alerts/` | M12 |
| `web/` | M7 |
| [`licenses/`](../licenses/README.md) | Notices of the open source software that CraftMatrix passes on |
| `cmd/api/`, `deploy/`, `craftmatrix`, `docs/install-guide.md`, `web/e2e-live/` | M8 |

## Working in parallel

- Each module owns its own directories and database tables, and reaches other modules only through the contracts. Every table and operation names its owning module.
- Each module ships its own tests, and keeps the README in its directory up to date with the interfaces it offers.
- A change that people who run CraftMatrix can notice gets a line in [docs/whats-new.md](whats-new.md), under the day it is made. The home page of the console shows that list.
- A contract change goes in its own pull request, and is reviewed before any code depends on it. `docs/feature-map.md` has to change with it when an operation, action or table is added or removed, or the tests fail.
- In the YAML contracts, put quotes around a description inside `{...}` that contains a comma. Otherwise the schema breaks.

## Checks

The same checks run on every pull request.

```
make check        # formatting, vet, build and Go tests. Those that need a database are skipped without CRAFTMATRIX_TEST_DATABASE_URL
make lint-specs   # OpenAPI lint, needs Node.js
make check-db     # schema and its rules, needs an EMPTY PostgreSQL 16 database in DATABASE_URL
```

`sudo deploy/test/run.sh` installs everything and tests it on two clean hosts, see [deploy](../deploy/README.md).

The pipeline also checks `web/`: `npm ci`, then the `lint`, `generate:check`, `typecheck`, `test` and `build` scripts. Other jobs run `npm run e2e`, the browser tests against the mock API, check that our own plugins in the repository are made from their source, and run `deploy/test/run.sh` and the Compose steps from the main README.

## Mocks

Both need Go 1.26 or newer. They check every request and answer against the contract, so a mock that drifts from it fails loudly.

```
go run ./cmd/mock-api      # http://127.0.0.1:8080/api/v1
go run ./cmd/mock-agent    # http://127.0.0.1:9443/v1
go test ./...
```

- **Mock API**, for M7: has two hosts, a proxy with two servers, a group, a schedule, and a few backups and alerts. Sign in as `admin`, `operator`, `viewer` or `friend`, who only has the server `survival`, with password `mock-password` and code `000000`. New users and reset accounts have the same password, and must first choose a new one, which the mock ignores. Data is in memory. Schedules do not fire by themselves. It accepts any CurseForge key except `bad-key`, and any secret key of a storage except `wrong`. It sends no alerts, and accepts any Discord webhook except those that end in `wrong`.
- **Mock agent**, for M2 and M3: starts no containers. With `-token`, it waits for enrollment and then uses mutual TLS like a real agent. Without it, it serves plain HTTP.

Both can simulate trouble. The mock agent's controls listen on `127.0.0.1:9444`.

| Mock | Request | Effect |
| --- | --- | --- |
| API | `POST /__mock/fail-next {"type":"stop","code":"stop_timeout"}` | The next stop job fails |
| API | `POST /__mock/hosts/{id}/status {"status":"offline"}` | A host goes offline, which is an alert until it is `online` again |
| API | `POST /__mock/servers/{id}/lag {"lagging":true}` | A server lags, which is an alert until `false` is sent |
| API | `POST /__mock/hosts/{id}/outdated` | The agent of a host counts as older than the control plane |
| API | `POST /__mock/fail-next {"type":"restart","code":"config_rolled_back"}` | The next restart rejects staged plugins, settings and files |
| API | `POST /__mock/fail-next {"type":"enroll","code":"enrollment_failed"}` | The next new host fails to enroll. `agent_unreachable` works too |
| API | `POST /__mock/fail-next {"type":"configure_proxy","code":"config_rolled_back"}` | The next change to a proxy's servers fails and is undone |
| API | `POST /__mock/fail-next {"type":"upload_backup","code":"upload_failed"}` | The next copy of a backup to a storage fails |
| API | `POST /__mock/schedules/{id}/run` | Runs a schedule now |
| API | `POST /__mock/console-account` | The spare account that shows a proxy to consoles counts as signed in |
| API | `POST /__mock/reset` | Restores the sample data, ends all sessions and forgets running jobs |
| API | `POST /__mock/hold-jobs {"held":true}` | Jobs stay where they are until `false` is sent |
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

A batch runs its jobs one at a time. It is used for restarts and backups of a group, for changes that touch both a server and its proxy, and for restoring a backup, changing the version, replacing the world, letting Bedrock players join, and moving or copying a server. If a job fails, a change to a proxy's servers, a change of version, a move and a change for Bedrock players are undone as a whole. The others are not. An instance has at most one `queued`, `running` or `disconnected` job, which the database enforces.
