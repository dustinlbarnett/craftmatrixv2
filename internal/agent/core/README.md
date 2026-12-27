# Agent core (M4)

The agent service: secure API, enrollment, status and host checks, operations, installer, firewall rule and WireGuard helper.

## Interface for modules in the agent

| Use | Purpose |
| --- | --- |
| `Options.Backend` | What `ops` implements: instances, engine and plans for operations |
| `Options.Routes` | A module registers its own handlers here. Every request has already passed the certificate and contract checks |
| `WriteJSON`, `WriteError`, `Refusef(status, code, ...)` | Answers in the form of the contract |
| `Failf(code, ...)` | The error of an operation, with a code from `OperationErrorCode` |
| `Plan`, `Progress.Step` | An operation with its steps. Skipped steps are filled in |
| `WriteFile`, `WriteJSONFile` | Files that survive a crash half way through a write |
| `(*Server) HostID()` | The host's id |

## How it works

- **API.** TLS 1.3 with `pkg/enroll`. Each request is checked against `contracts/agent.openapi.yaml` before a handler sees it.
- **Operations** are stored in `operations/` at every step. Repeating a request returns the same operation, and the same id with another body is refused. After a restart, unfinished ones become `agent_restarted`. They are forgotten after 7 days.
- **Checks** run at the start and once a day, or hourly while one is not `pass`.
- **Root helper** (`netd`, service `craftmatrix-net`). The only part with root rights. It accepts requests on a unix socket, only from root and the agent's user, and checks each list of hosts again by itself.
  - **Firewall.** Its own nftables table `inet craftmatrix` drops the backend range unless the traffic comes through `craftmatrix0` or from the shared range. The chain runs before address translation, so it also covers ports that Docker publishes. The helper looks once a minute whether the rule is still there, and starts again together with `nftables.service`, which clears all rules.
  - **WireGuard.** The key and the last list are in `/var/lib/craftmatrix-net`, so the connection is back after a reboot without the control plane. A host whose name cannot be looked up is tried again every minute, and the others work meanwhile.
  - **Updates.** It takes a new agent program only with a fresh signature of the control plane, and starts `craftmatrix-agent apply-update` in the unit `craftmatrix-update`. That runs the new program's installer and puts the old version back if it fails. The last update is in `/var/lib/craftmatrix-net/update`. See Updates in [agent-protocol.md](../../../contracts/agent-protocol.md).
- **Installer** (`install`). Checks first, then shows every change and asks. Each step can run again. An update restarts the agent but no server. See [cmd/agent](../../../cmd/agent/README.md) for its options and tests.

Everything the agent stores is in `/var/lib/craftmatrix/agent`. Without `identity.json` the host must be enrolled again. Without `ops/`, the agent no longer knows its servers.
