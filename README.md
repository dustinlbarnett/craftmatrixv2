# CraftMatrix

A self-hosted platform for running Minecraft servers and Velocity proxies on your own Linux hosts. A Go control plane talks to a Go agent on each host, and a React web console talks to the control plane. PostgreSQL stores the data.

## Features
1. Self-hosted design: the control plane runs on a $5 VPS or another low-end system, because it needs only 400 MB of free memory. Game servers need more, and can run on other machines.
2. Modpacks, plugins, mods and add-ons: browse Modrinth and Hangar and install from there without handling files by hand. CurseForge works the same way with an API key. Without one, you upload the files that you downloaded there.
3. Java and Bedrock players on one server: one template sets up the server, the Velocity proxy and Geyser.
4. Many servers and hosts in one console: including hosts behind a firewall.
5. Shared bans and whitelists: ban someone once and it applies on every Java server.
6. File manager in the browser: edit configs and unzip files without SFTP.
7. Backups and restores: scheduled backups, cloud copies, and restoring a cloud copy to a different host.

## Install

On a Linux machine with Docker:

```
git clone https://github.com/dustinlbarnett/craftmatrixv2.git craftmatrix
cd craftmatrix
sudo ./craftmatrix install
```

The [install guide](docs/install-guide.md) explains each step, how to add game hosts, and how to fix problems.

![The Servers page of the web console, with a proxy, the servers behind it and a Bedrock server](docs/images/console.png)

### With your own Compose file

On a machine with Docker and Docker Compose 2, this runs the same control plane from finished images, without this repository. You then update and back up yourself, while `./craftmatrix` has commands for both.

**1.** Save this as `compose.yaml` in an empty folder:

```yaml
name: craftmatrix

services:
  caddy:
    image: ghcr.io/dustinlbarnett/craftmatrix-caddy:latest
    restart: unless-stopped
    depends_on:
      api: {condition: service_healthy}
    ports:
      - "80:80"
      - "443:443"
      - "443:443/udp"
    environment:
      CRAFTMATRIX_HOST: ${CRAFTMATRIX_HOST:?set it in .env}
      CRAFTMATRIX_CERTIFICATE: ${CRAFTMATRIX_CERTIFICATE:-private}
      CRAFTMATRIX_PUBLIC_URL: https://${CRAFTMATRIX_HOST}
    volumes:
      - caddy:/data

  api:
    image: ghcr.io/dustinlbarnett/craftmatrix-api:latest
    restart: unless-stopped
    depends_on:
      db: {condition: service_healthy}
    environment:
      CRAFTMATRIX_DATABASE_URL: postgres://craftmatrix:${CRAFTMATRIX_DATABASE_PASSWORD:?set it in .env}@db:5432/craftmatrix
      CRAFTMATRIX_INSTALL_URL: ${CRAFTMATRIX_INSTALL_URL:-http://${CRAFTMATRIX_HOST}}
      CRAFTMATRIX_PUBLIC_URL: https://${CRAFTMATRIX_HOST}
      # Only Caddy can reach the API, from whatever private address Docker gave it.
      CRAFTMATRIX_TRUSTED_PROXIES: 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16
    ports:
      - "51821:51821/udp" # hosts behind a firewall connect to it
    volumes:
      - data:/var/lib/craftmatrix
    read_only: true
    tmpfs: [/tmp]
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    stop_grace_period: 30s

  db:
    image: postgres:16-alpine
    command: postgres -c shared_buffers=32MB -c maintenance_work_mem=16MB -c max_parallel_workers_per_gather=0 -c jit=off
    restart: unless-stopped
    environment:
      POSTGRES_USER: craftmatrix
      POSTGRES_PASSWORD: ${CRAFTMATRIX_DATABASE_PASSWORD}
    volumes:
      - db:/var/lib/postgresql/data
    healthcheck: # start_interval would need Docker 25 or newer
      test: [CMD, pg_isready, -q, -U, craftmatrix, -h, 127.0.0.1]
      interval: 5s
      start_period: 15m # the first start is slow on a small machine
      retries: 10
    stop_grace_period: 60s

volumes:
  db:
  data:
  caddy:
```

**2.** Write the settings next to it. Replace `192.168.1.10` with the address of this machine that your browser and your game hosts can reach. The second line makes a random database password. Run it only once, because the database keeps its first password.

```sh
echo "CRAFTMATRIX_HOST=192.168.1.10" > .env
echo "CRAFTMATRIX_DATABASE_PASSWORD=$(openssl rand -hex 24)" >> .env
chmod 600 .env
```

If the address is a public domain that points to this machine, add these two lines to `.env`, with your domain in the second. You then get a certificate from Let's Encrypt, and your game hosts download the agent over HTTPS:

```
CRAFTMATRIX_CERTIFICATE=public
CRAFTMATRIX_INSTALL_URL=https://panel.example.com
```

Otherwise the machine makes its own certificate, and your browser warns about it once.

**3.** Start it and show the setup token for the first admin:

```sh
sudo docker compose up -d --wait
sudo docker compose logs api | grep setup_token
```

Open `https://` and your address, and enter the token. The install guide goes on from there with [your account](docs/install-guide.md#install-the-control-plane) and the game hosts.

To update, run `sudo docker compose pull` and then `sudo docker compose up -d --wait`. The volumes `db` and `data` belong together: `data` holds the key that opens the secrets in the database, so back up both.

## License

CraftMatrix is free software under the [GNU Affero General Public License, version 3](LICENSE). It comes without any warranty. Copyright 2026 Dustin Barnett.

If you change CraftMatrix and let other people use it, also over a network, you have to offer them your source code under the same license. Put its address in `web/src/features/about/AboutPage.tsx`, where the page **About CraftMatrix** links to it. The software by other people that it contains keeps its [own licenses](licenses/README.md).

Not an official Minecraft product. Not approved by or associated with Mojang or Microsoft.

## Development

The rest of this page is for people who work on the code. This repository holds the shared contracts, the mocks that check them, and one directory for each module.

## Contracts

| File | What it settles |
| --- | --- |
| [docs/feature-map.md](docs/feature-map.md) | Every first release feature with its API operation, agent action and tables |
| [contracts/api.openapi.yaml](contracts/api.openapi.yaml) | What the web UI can ask the control plane to do, and which role may do it |
| [contracts/agent-protocol.md](contracts/agent-protocol.md) | Rules between the control plane and a host: enrollment, operations, clean stop, networking |
| [contracts/agent.openapi.yaml](contracts/agent.openapi.yaml) | The exact agent requests and responses |
| [contracts/db/0001_init.sql](contracts/db/0001_init.sql) | The PostgreSQL tables, with the owning module on each |
| [contracts/db/0002_backups.sql](contracts/db/0002_backups.sql) | What backups add to them |
| [contracts/db/0003_backup_storage.sql](contracts/db/0003_backup_storage.sql) | What cloud storage for backups adds |
| [contracts/db/0004_agent_updates.sql](contracts/db/0004_agent_updates.sql) | What agent updates from the console add |
| [contracts/db/0005_version_changes.sql](contracts/db/0005_version_changes.sql) | What changing the version of a server adds |
| [contracts/db/0006_shared_players.sql](contracts/db/0006_shared_players.sql) | What bans and a whitelist for all servers add |
| [contracts/db/0007_alerts.sql](contracts/db/0007_alerts.sql) | What alerts add |
| [contracts/db/0008_trusted_devices.sql](contracts/db/0008_trusted_devices.sql) | What devices that skip the sign-in code add |
| [contracts/db/0009_modpacks.sql](contracts/db/0009_modpacks.sql) | What modpacks add |
| [contracts/db/0010_packs.sql](contracts/db/0010_packs.sql) | What data packs and resource packs add |
| [contracts/db/0011_worlds.sql](contracts/db/0011_worlds.sql) | What replacing worlds and worlds from CurseForge add |
| [contracts/db/0012_backup_modpacks.sql](contracts/db/0012_backup_modpacks.sql) | What backups of modpack servers add |
| [contracts/db/0013_bedrock.sql](contracts/db/0013_bedrock.sql) | What Bedrock servers add |
| [contracts/db/0014_bedrock_players.sql](contracts/db/0014_bedrock_players.sql) | What Bedrock players on a proxy add |
| [contracts/db/0015_lobbies.sql](contracts/db/0015_lobbies.sql) | What portals in a lobby add |
| [contracts/db/0016_server_packs.sql](contracts/db/0016_server_packs.sql) | What uploaded server packs add |
| [contracts/db/0017_firewalled_hosts.sql](contracts/db/0017_firewalled_hosts.sql) | What hosts behind a firewall add |

Decisions behind the contracts, and the assumptions still open, are in [docs/decisions.md](docs/decisions.md).

## Repository layout

| Path | Owner |
| --- | --- |
| `contracts/`, `docs/`, `cmd/mock-api/`, `cmd/mock-agent/`, `internal/speccheck/`, `internal/mocklog/` | M0 |
| `pkg/enroll/` | M0 draft, used by M2 and M4 |
| `internal/identity/` | M1 |
| `internal/platform/` | M1, shared by all control plane modules: `httpapi`, `db`, `secrets`, `events` and `s3`, which M5 uses too |
| `internal/hosts/`, `internal/jobs/` | M2 |
| `internal/lifecycle/` | M3 |
| `internal/bedrock/` | M3, used by M5 and M11 too: the settings, versions and names of Bedrock servers |
| `cmd/agent/`, `internal/agent/core/` | M4 |
| `internal/agent/ops/` | M5 |
| `internal/imports/`, `internal/agent/unpack/` | M6 |
| `internal/plugins/` | M9 |
| [`lobby/`](lobby/README.md) | M9, used by M3 too: the plugin for portals in a lobby |
| `internal/observe/`, `internal/agent/observe/` | M10 |
| `internal/updates/` | M11 |
| `internal/alerts/` | M12 |
| `web/` | M7 |
| [`licenses/`](licenses/README.md) | Notices of the open source software that CraftMatrix passes on |
| `cmd/api/`, `deploy/`, `craftmatrix`, `docs/install-guide.md`, `web/e2e-live/` | M8 |

## Working in parallel

- Each module owns its own directories and database tables, and reaches other modules only through the contracts. Every table and operation names its owning module.
- Each module ships its own tests, and keeps the README in its directory up to date with the interfaces it offers.
- A contract change goes in its own pull request, and is reviewed before any code depends on it. `docs/feature-map.md` has to change with it when an operation, action or table is added or removed, or the tests fail.
- In the YAML contracts, put quotes around a description inside `{...}` that contains a comma. Otherwise the schema breaks.

## Checks

The same checks run on every pull request.

```
make check        # formatting, vet, build and Go tests. Those that need a database are skipped without CRAFTMATRIX_TEST_DATABASE_URL
make lint-specs   # OpenAPI lint, needs Node.js
make check-db     # schema and its rules, needs an EMPTY PostgreSQL 16 database in DATABASE_URL
```

`sudo deploy/test/run.sh` installs everything and tests it on two clean hosts, see [deploy](deploy/README.md).

The pipeline also checks `web/`: `npm ci`, then the `lint`, `generate:check`, `typecheck`, `test` and `build` scripts. Other jobs run `npm run e2e`, the browser tests against the mock API, check that the lobby plugin in the repository is made from its source, and run `deploy/test/run.sh` and the Compose steps from this page.

## Mocks

Both need Go 1.26 or newer. They check every request and answer against the contract, so a mock that drifts from it fails loudly.

```
go run ./cmd/mock-api      # http://127.0.0.1:8080/api/v1
go run ./cmd/mock-agent    # http://127.0.0.1:9443/v1
go test ./...
```

- **Mock API**, for M7: has two hosts, a proxy with two servers, a group, a schedule, and a few backups and alerts. Sign in as `admin`, `operator` or `viewer` with password `mock-password` and code `000000`. New users and reset accounts have the same password, and must first choose a new one, which the mock ignores. Data is in memory. Schedules do not fire by themselves. It accepts any CurseForge key except `bad-key`, and any secret key of a storage except `wrong`. It sends no alerts, and accepts any Discord webhook except those that end in `wrong`.
- **Mock agent**, for M2 and M3: starts no containers. With `-token`, it waits for enrollment and then uses mutual TLS like a real agent. Without it, it serves plain HTTP.

Both can simulate trouble. The mock agent's controls listen on `127.0.0.1:9444`.

| Mock | Request | Effect |
| --- | --- | --- |
| API | `POST /__mock/fail-next {"type":"stop","code":"stop_timeout"}` | The next stop job fails |
| API | `POST /__mock/hosts/{id}/status {"status":"offline"}` | A host goes offline, which is an alert until it is `online` again |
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

A batch runs its jobs one at a time. It is used for restarts and backups of a group, for changes that touch both a server and its proxy, and for restoring a backup, changing the version, replacing the world and letting Bedrock players join. If a job fails, a change to a proxy's servers, a change of version and a change for Bedrock players are undone as a whole. The others are not. An instance has at most one `queued`, `running` or `disconnected` job, which the database enforces.
