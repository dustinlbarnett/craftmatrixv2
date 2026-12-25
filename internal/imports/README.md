# Imports, control plane side (M6)

Resumable uploads that are streamed to the host, picks from the import folder, and the checks before an import is deployed. Owns the `imports` table. The files are inspected on the host, by [internal/agent/unpack](../agent/unpack/README.md).

## Interface

| For other modules | Use |
| --- | --- |
| `Handlers()`, `Streams()`, `Run(ctx)` | Wired in `cmd/api/main.go` |
| `HostRemoved` | A `hosts.RemoveHook` that forgets the uploads of a host |
| `Deployer` | Implemented by M3. Creates the instance, its proxy entries and the jobs, in the transaction that marks the import as `consumed` |
| `ImportDone(ctx, tx, uploadID, succeeded)` | Called by M3 for every outcome of an `import` job. After a failure, the import is `ready` again |

Without a `Deployer`, `deployImport` answers 404 and everything else works.

## How it works

- **Upload:** the browser speaks tus 1.0.0. Each part goes straight to the host at the same offset, and nothing is kept here. The offset always comes from the host, so the browser can continue after any interruption.
- **Silence:** a browser that sends nothing for a minute is disconnected, so that its next try is not blocked by a dead connection.
- **Limits:** 4 GB for a world and 20 GB for a server or proxy. The host checks its disk space.
- **Inspection:** `Run` asks the host every 2 seconds while one is running.
- **Expiry:** 24 hours after the last change. `Run` deletes the files on the host first and then the row. If the host is offline, it tries again later.
- **Versions:** a world never goes to an older Minecraft version. A newer one, or a world with an unknown version or a snapshot, needs `accept_world_upgrade`.
- **Proxies:** the old forwarding secret is read from the host only during `deployImport` and handed to the `Deployer`. If there is none to keep, the Admin must accept the change.

## Tests

They use the agent's real import code and need PostgreSQL, see [internal/platform](../platform/README.md). One more test sends a world of 4 GB with interruptions:

```
CRAFTMATRIX_LARGE_TEST=1 go test -run TestLargeWorld -v ./internal/imports
```
