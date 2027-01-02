# Agent server operations (M5)

Everything the agent does to servers and proxies: deploy, import, start, stop, restart, kill, remove, settings, proxy settings, plugin files, player lists, settings files, backups and volume deletion. The actions, steps and error codes are in [agent-protocol.md](../../../contracts/agent-protocol.md).

## Interface for other modules

| Use | Purpose |
| --- | --- |
| `Options.Import` (`Importer`) | M6 writes the unpacked files of an upload as a tar stream. Paths are relative to the volume |
| `Options.BeforeRemove` | Called before each removal of an instance container, after it has stopped. M10 reads its last output here |
| `VolumeSizeMB(id)` | The last measured size, for M10 |
| `TPS(id)` | How many ticks per second the game of a Java server ran at, if that was measured in the last 30 seconds, for M10 |
| `Volume(id)` | The volume of an instance, for use with the `volume` package |

Containers are called `cm-<instance id>` and have the label `craftmatrix.instance`. During a change, the previous container is called `cm-<instance id>-old`.

## How it works

- **Engine** (`engine`). A small client for the Docker API that Podman also serves, from Docker 20.10 and Podman 4. It uses API 1.41, or the oldest version that a newer engine still accepts. The agent never uses the engine's own stop call, because it kills after a timeout.
- **Files in volumes** (`volume`). The agent cannot read volumes directly, so it starts a container for a moment: its own program, the volume, no network, few rights. It refuses links and paths that lead out of the volume.
- **Modpacks** (`pack.go`). The files of a pack arrive as one `.tar.gz`, and are unpacked into the new volume before the server is made. Only regular files with harmless names get in. For another version of the pack (`volume/modpack.go`), only what the pack changed is changed, edited files are kept aside, and a journal lets a failed update be undone. See [Updating a modpack](../../../contracts/agent-protocol.md#updating-a-modpack).
- **Java's memory** (`spec.go`). The heap of a server starts with 512 MB, grows up to its limit, and shrinks again when it is no longer needed. Java 25 also uses smaller object headers. A container keeps the settings it was made with, so an existing server gets these when its container is next replaced.
- **Stopping.** `stop` through RCON, then through the console pipe, then a termination signal. Only an explicit `kill` kills. If the server does not end in time, the operation fails with `stop_timeout`, and the server is left alone.
- **Changes that can fail** (`change.go`). Before each effect, the agent writes down how to undo it. If the server does not come back with the change, the old container, files, plugins and settings return, and the operation fails with `config_rolled_back`. This also applies to a server that was stopped before. An agent that was killed midway does the same when it starts.
- **Backups** (`backup.go`, `volume/archive.go`). The short-lived container of `volume` also gets the backup file, and packs or unpacks it at the lowest priority. A restore unpacks into `.craftmatrix-restore` in the volume and swaps by renaming, so undoing it is as quick. The record says that saving is paused before it is, and every status round turns it on again if a backup could not.
- **A part of a backup** (`parts.go`, `volume/index.go`, `volume/parts.go`). Each backup has a list of its files beside it, which is made while it is packed. The chosen files are unpacked beside the ones in use and change places by renaming. A journal in the volume notes each pair first, so an interrupted change can be undone. See [Restoring some files](../../../contracts/agent-protocol.md#restoring-some-files).
- **Backups from another host** (`received.go`). They arrive in pieces in the folder of the backups and stay out of sight until a restore or deploy uses them. The space that is still to come is counted as taken.
- **Bedrock** (`bedrock.go`, `addons.go`, `addon`). The rules are in the protocol. The image runs the server as the owner of `/data`, so the agent sets that owner on a new volume, and sends commands as the same user. `addon` reads the files that people upload and trusts nothing in them. What belongs together is kept in `craftmatrix-addons.json` in the world, so backups have it too.
- **Showing Bedrock servers in the local network** (`lan.go`). The agent has UDP port 7551 while a server wants to be found, and passes packets between games and all such servers without reading them. `ShowOnLAN` looks every 5 seconds which servers run. With a rootless engine, the port of each container is published on 127.0.0.1 only.
- **Showing proxies in the local network** (`lan_java.go`). Java games listen for servers that announce themselves. `AnnounceOnLAN` sends a message for each running proxy with `lan_visible` into every private network of the host, as the game does for a world that is open to LAN. It only sends, so no port is open for it.
- **Replacing a world** (`world.go`). The new world is unpacked beside the old one while the server still runs. Only the folders of the world are swapped, by renaming, so undoing it is quick. The old ones are deleted once the server runs, or at once if it was stopped. On Bedrock, the one folder is `worlds/world`.
- **Copies of backups** (`copies.go`). An upload reads the file once per try of a part and counts its SHA-256 on the way. It gives up a line that is silent for 2 minutes. A download for a restore goes into a `.partial` file, which the restore or the next start of the agent deletes.
- **Health.** A server is healthy when it answers a status ping, every 10 seconds. The agent asks over the network of the container, because a process inside it costs far more. If that does not work, such as with rootless Podman for a server without an open port, it asks from inside the container.
- **The live map** (`map.go`, `volume/map.go`). While the plugin file `craftmatrix-map.jar` is there, every start writes the settings of BlueMap again, for the worlds that exist then. If that fails, the server still starts. Pictures and the places of players are read from the container of the server through the engine, because the volume tool takes too long for that. The server writes these files, so each is checked before it is passed on.
- **Speed** (`speed.go`). Every 30 seconds the agent asks each Java server for its game time, which grows by one per tick, and compares two answers. The game's own numbers differ between Paper, Fabric and Forge, while this works on all of them. One `rcon-cli` per server stays open for it, which needs about 6 MB, because each new connection costs a process and writes two lines to the server's log. A server that hangs answers late, and that time counts as lag. Since Minecraft 1.21.2, the game stands still while nobody is online. A slow server without players is therefore asked again a second later, and has no speed if its time did not move.
- **After a reboot**, every server that should run is started. After a restart of only the agent, servers that are down stay down, because someone may have typed `stop` in the game.
- **When the host shuts down**, the agent stops all servers first and has 5 minutes for that.
- **Files** (`files.go`, `volume/manage.go`, `volume/unzip.go`). The rules in `files.go` say who may do what with a file: everything the platform writes itself is read-only or hidden. All work inside a volume runs in the volume tool's container, never through a path on the host. Changes take the same lock as operations, which wait for it for up to 30 seconds. An upload is written beside its target and renamed at the end, so a broken one leaves nothing behind.
- **Secrets.** The forwarding secret is in the server's own files and in the agent's state, which only its user can read. Settings files sent to the control plane have `<managed by CraftMatrix>` in its place. The image makes the RCON password, and the agent does not know it.

## State

`ops/instances/<id>.json` holds what each instance should be, `ops/volumes` the plugin list of each volume, `ops/texts` previous and refused settings files, and `ops/plugins` plugin files and the files of modpacks by SHA-256. Unused plugin files are deleted after a day, except those of a backup. `backups/<id>.tar.gz` is a backup, and the `.json` next to it holds the plugin list that belongs to it. The folder can be another disk, if the agent's user owns it.

Tests are described in [cmd/agent](../../../cmd/agent/README.md).
