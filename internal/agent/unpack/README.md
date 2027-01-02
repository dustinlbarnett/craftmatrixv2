# Imports, agent side (M6)

Receives uploads, reads the import folder, checks everything in them and turns them into the files of a new volume. The control plane side is in [internal/imports](../../imports/README.md).

## Interface

```go
store, err := unpack.Open(unpack.Config{StateDir: ..., ImportDir: "/var/lib/craftmatrix/import", VolumeFree: ...})
store.Register(mux)                                   // the /v1/uploads and /v1/import-folder operations
err = store.WriteTar(ctx, unpack.Request{...}, w)     // the unpack step of an import
err = store.Delete(uploadID)                          // after the import worked
store.Close()
```

- `WriteTar` writes a tar stream with paths relative to the volume. It holds only directories and regular files, owned by user 1000. The engine unpacks it into the container, so the agent needs no access to the volume.
- Refusals are an `*unpack.Error` with a code of the contract. Any other error means that the stream could not be written. After any error the volume must be thrown away. The upload stays.
- The caller checks who may use the routes.

The volume tool of [internal/agent/ops](../ops/README.md) unzips files in the file manager with `OpenZip`, by the same rules but with a shorter list of files.

## What is refused

All files are read once during the inspection, and checked again while they are unpacked, because the import folder can change in between.

| In the files | What happens |
| --- | --- |
| `..`, absolute paths, drive letters, control characters, very long names | Refused. Nothing is repaired |
| Links, devices and pipes in an archive | Refused |
| A link in the import folder | Followed only to a regular file inside the chosen directory. Anything else is refused |
| The same path twice, or a file where a directory is needed | Refused |
| More bytes than announced, wrong checksums, a password | Refused |
| Over 200 GB unpacked, or less than 2 GB left on the disk afterwards | Refused with `too_large` or `not_enough_disk`, without unpacking the rest |
| Over 500,000 files and directories | Refused, so that a file list cannot fill the memory |
| A Bedrock world without `db/CURRENT`, so without its blocks | Refused |
| A whole Bedrock server | Refused, with the advice to choose the world |
| `session.lock`, or `db/LOCK` of a Bedrock world, in use, so the old server still runs | A warning in the inspection. The import itself fails. Only possible in the import folder |

## Where files end up

- **World:** the picked world becomes `world`. Other files are left out.
- **World for an existing server** (`Request.Folder`): only the world is written, below that folder and under the name that the server uses. Nothing else of the volume is in the stream.
- **Bedrock world:** it is always written to `Request.Folder`, which is `worlds/world`, because that is where the server looks. `db/LOCK` is left out.
- **Server:** the directory with the topmost `server.properties` becomes the volume. World folders keep their names, because plugins may refer to them. `level-name` is set to the picked world.
- **Proxy:** the directory with the topmost `velocity.toml` becomes the volume. The forwarding secret is left out of the files and the inspection, and only `readForwardingSecret` returns it.
- **Left out of a server:** its `.jar` in the top folder, `cache`, `libraries`, `versions`, `eula.txt`, `user_jvm_args.txt`, RCON files and the image's own marker files. The image creates them again.
- **Left out of `server.properties`:** the entries that the platform decides, such as RCON, ports and `online-mode`. The agent's `write_config` step then sets its own.

## World layouts

A `level.dat` with the header of the Bedrock game makes a Bedrock world. Its edition and version are in the inspection. Nothing is converted between the editions.

| Old server | New server | What changes |
| --- | --- | --- |
| Paper, before 26.1 | Paper | Nothing. The Nether and the End stay in `world_nether` and `world_the_end` |
| Paper, before 26.1 | Fabric, Forge or NeoForge | `world_nether/DIM-1` and `world_the_end/DIM1` move into the world |
| Vanilla, Fabric, Forge or NeoForge | Paper | Nothing. Paper converts the world itself |
| Paper 26.1 or newer | Fabric, Forge or NeoForge | Five files move, as [Paper's migration guide](https://docs.papermc.io/paper/migration/) describes |

## Storage

Each upload is a directory in `StateDir/uploads` with the archive and `upload.json`. The size of the archive file says how much has arrived, so an upload continues after a crash. Its disk space is taken at the start. A rejected archive is deleted at once, and any upload after 7 days without a change.

## Tests

`go test ./internal/agent/unpack`, and `go test -fuzz=FuzzInspect ./internal/agent/unpack` to feed it damaged archives.
