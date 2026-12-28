# Hosts (M2)

Host enrollment, certificates, inventory, the WireGuard host list and status collection. Owns `hosts`, `host_enrollment_tokens`, `agent_certificates` and `wireguard_settings`, and writes the observed state and players of `instances`.

## Interface

| For other modules | Use |
| --- | --- |
| `Client(ctx, hostID)` | Calls to an agent. `Call` for JSON, `Send` for streams. A refusal is an `*agentapi.Error`. `agentapi.ErrNotSent` means that the agent never saw the request |
| `Kick(hostID)` | Reads the status now instead of within 10 seconds |
| `Observe(f)` | Stores more of each status report, in the same transaction. M3 needs it for volume sizes and outside servers |
| `OnOnline(f)` | Runs when a host is enrolled or comes back |
| `OnRemove(f)` | Refuses or cleans up when a host is removed. If the Admin chose to abandon volumes, M3 must mark them as deleted here, or the removal fails |

`hoststest` runs the mock agent for tests.

## How it works

- **Enrollment** is tried every 5 seconds while a token is open. The signed certificate and the WireGuard key are stored before the agent gets the certificate. If the control plane stops right after, the agent proves with that certificate that it is enrolled.
- **Certificates** are checked against `agent_certificates` at each connection, so a revoked or unknown one is refused. They are renewed 30 days before they end, and the old one is revoked once the agent uses the new one.
- **Status** is read every 10 seconds. After 30 seconds without an answer the host is `offline` and its instances are `unknown`. A report from before the end of a job never overwrites the state after it.
- **Agent updates** (`updateAgent`): the request only stores `hosts.agent_update`. The program is then sent in the background, signed with the key of the CA, and the next status reports tell how it went. The column is null again after a success. An update whose end nobody reports fails after 15 minutes.
- **WireGuard**: the revision of the host list is a hash of its content. A host with another revision gets the new list after its next status.
- **Hosts behind a firewall** connect to `tunnel`, a WireGuard end inside this program that only listens. `connections` uses it for them, and everybody else calls `Client` as usual. It also passes packets on between two such hosts. See [the protocol](../../contracts/agent-protocol.md#hosts-behind-a-firewall).

`ca.pem` in the data directory holds the certificate authority and its key. Without it, every host must be enrolled again.
