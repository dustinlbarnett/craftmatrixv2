# Imports, control plane side (M6)

Resumable uploads that are streamed to the host, picks from the import folder, worlds from CurseForge, and the checks before an import becomes a new server or the world of an existing one. Owns the `imports` table. The files are inspected on the host, by [internal/agent/unpack](../agent/unpack/README.md).

## Interface

| For other modules | Use |
| --- | --- |
| `Handlers()`, `Streams()`, `Run(ctx)` | Wired in `cmd/api/main.go` |
| `HostRemoved` | A `hosts.RemoveHook` that forgets the uploads of a host |
| `Deployer` | Implemented by M3. Creates the instance, its proxy entries and the jobs, or the batch that replaces a world, in the transaction that marks the import as `consumed` |
| `Worlds` | Implemented by M9. Finds a file of a world on CurseForge and downloads it |
| `ImportDone(ctx, tx, uploadID, succeeded)` | Called by M3 for every outcome of an `import` or `replace_world` job. After a failure, the import is `ready` again |

Without a `Deployer`, `deployImport` answers 404 and everything else works.

## How it works

- **Upload:** the browser speaks tus 1.0.0. Each part goes straight to the host at the same offset, and nothing is kept here. The offset always comes from the host, so the browser can continue after any interruption.
- **CurseForge** (`fetch.go`): the control plane downloads the file, checks it and sends it to the host in parts of 32 MB, two worlds at a time. After a restart it goes on from what the host has. A download that fails, or a host that is away for 15 minutes, makes the import `rejected`.
- **Replacing a world** (`replace.go`): the server must be on the host that has the files. A whole server can be used too, but only its world is taken.
- **Without a template:** a world gets Paper in exactly its own version, because adventure maps often break in another one.
- **Bedrock:** a `.mcworld` file, or a world folder in an archive. It needs a Bedrock template, and the edition of a world and its server must match. Versions are compared by release, so 1.26.70 and 1.26.71.1 are the same. Mojang's server opens worlds from newer versions without a word, so this check is the only one. A host whose agent is too old for these files is refused with `agent_outdated` before the upload.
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
