# Agent protocol

Draft 0.1. The exact requests and responses are in [agent.openapi.yaml](agent.openapi.yaml). This page covers the rules that a schema cannot express.

## Connection

- The control plane always connects to the agent. The agent never connects to the control plane. If the host is [behind a firewall](#hosts-behind-a-firewall), these connections go through a WireGuard tunnel that the host opened.
- Transport is HTTPS with JSON over TLS 1.3, on port 9443 by default.
- Both sides present certificates signed by the platform's own certificate authority (CA). They check the identity inside the certificate, not the host name.

| Side | Identity in the certificate (URI name) | The other side checks |
| --- | --- | --- |
| Control plane | `urn:craftmatrix:control-plane` | The agent refuses any other identity, including another agent's |
| Agent | `urn:craftmatrix:host:<host id>` | The control plane refuses a certificate for a different host |

## Enrollment

The one-time token carries the host id, a random 32-byte secret and the SHA-256 of the CA certificate. It expires after one hour.

1. An Admin creates the host in the console, runs the install command on it and pastes the token when asked. The installer passes the token to the agent through standard input, never as an argument. The agent listens with a temporary self-signed certificate.
2. The control plane connects with its own certificate and sends the CA certificate along. The agent checks that the CA matches the token, so only the real control plane is accepted.
3. The control plane calls `beginEnrollment` with a random nonce. The agent returns a certificate request (CSR), a proof, and its WireGuard public key if it uses one.
4. The proof is HMAC-SHA256, keyed with the secret, over four values joined in this order: the nonce, SHA-256 of the CSR in DER form, SHA-256 of the agent's temporary certificate, and the host id as text. The control plane compares it using the certificate it actually saw, so a machine in the middle cannot pass. This also protects the WireGuard key, which arrives over the same connection.
5. The control plane signs the certificate, stores it with the WireGuard key, and only then calls `completeEnrollment`. The agent stores it, drops the temporary certificate and refuses further enrollment.

The control plane starts step 2 by itself, every 5 seconds while a token is open. No answer is `agent_unreachable` and simply means waiting. An answer that fails a check is `enrollment_failed`. A failed try does not use up the token.

Certificates last 90 days, and the control plane renews them through `/certificate` when 30 days remain. `pkg/enroll` implements steps 2 to 5 for both sides, so M2 and M4 can share it.

### Installer

- **Command.** It downloads `install.sh` to a file, compares it with the SHA-256 in the command, and only then runs it. Example:

  ```
  curl -fsSLO https://panel.example/api/v1/install/install.sh && echo "<sha256>  install.sh" | sha256sum -c && sudo sh install.sh --from https://panel.example --control-plane-ca <sha256> --network wireguard --subnet 10.213.0.0/24
  ```
- **Agent file.** `install.sh` contains the SHA-256 of each agent file and refuses any other.
- **Repeating.** Running it again repairs or updates an enrolled agent, keeps its certificate and WireGuard key, and does not ask for a token.
- **Checks.** Problems found before the agent runs appear in the terminal only. The agent repeats the checks at each start and once a day, and returns them as `checks` in its status. `memory_limits` is `warn` when the engine cannot enforce them, which happens on rootless Podman without cgroups v2 delegation.

### Updates

An Admin starts an update in the console with `updateAgent`. The control plane sends the program that it also offers for downloads.

- **Trust.** The key of the CA signs the update's id, version, processor type, SHA-256 and time. The root helper checks the signature by itself, because the agent has no right to replace itself. It knows the CA from the option `--control-plane-ca` of the install command, which the installer stores where only root can change it. A signature is good for one hour, and an id for one update, so an old version cannot be brought back with an old request.
- **Hosts from before.** Without that option, the status has no `update`, and the install command has to run once more.
- **Order.** The agent stores the program first. It then refuses new operations, or refuses the update with `operation_running` if one runs. The helper checks the program and starts `craftmatrix-update`, a systemd unit of its own, because both services restart.
- **Installation.** The old agent program runs the installer of the new one, with the settings that the host has. If that fails or the new agent does not listen, it puts back the old program, settings and services, and starts them.
- **Result.** `update.last` in the status is `running`, `succeeded` or `failed` with a reason. The control plane gives up after 15 minutes without one.

### WireGuard between hosts

Used unless the hosts share a private network.

- The addresses come from one range, 10.213.0.0/24 by default. The installer stops if the host already uses any of it, apart from `craftmatrix0`. An Admin can then pick another range, until the first WireGuard host is enrolled.
- The installer creates the key. The private key stays on the host, readable by root only.
- The control plane gives each host an address, and sends the complete list with `configureNetwork` whenever a host is enrolled, changed or deleted. A host that was offline has an old `network_revision` in its status, and gets the list then.
- A small root helper applies the list, only to the interface `craftmatrix0`. It checks every key and address, and accepts from each host only that host's single address inside `subnet`. It takes requests only from the agent's user.
- The firewall rule for the backend range matches the interface `craftmatrix0`. On a shared network, it matches the subnet that the installer asks for.
- Applying a list does not interrupt connections with hosts that stay in it.

### Hosts behind a firewall

For a host with `behind_firewall`, which nobody can open a connection to. The control plane then has a WireGuard end of its own. It only listens, by default on UDP port 51821, and never has an address of the host to connect to.

- **Address.** The control plane has the last address of the range, such as 10.213.0.254. Its key is derived from the key of the CA, so it survives a restore.
- **Before the enrollment.** The install command holds the control plane's WireGuard address and key and the host's own address. The control plane accepts no unknown key, so the installer first sends the host's public key to `registerWireguardKey`, with a proof made from the secret in the token. Then the enrollment runs as usual, through the tunnel.
- **Afterwards.** `control_plane` in the list tells the host where to connect. A changed address reaches connected hosts by itself.
- **Other hosts.** A host behind a firewall connects to every host that is not. That one gets it without an endpoint, and learns the address from the first packet. Agents from before do not accept such a list, so without `passive_peers` in the status, the list leaves these hosts out until the agent is updated.
- **Two hosts behind firewalls** cannot connect to each other. Each reaches the other through the control plane, which passes the packets on. `relay` names them.
- **Coming back.** The control plane cannot reconnect after a restart. So the root helper sends a packet every 5 seconds. Without an answer, WireGuard connects again after 15 seconds, and after two minutes the helper looks up the name again.

## Operations

Every action that changes something is an operation. Its id is the control plane's job id.

- **Starting is safe to repeat.** If the control plane gets no answer, it sends the same request again.
- **One at a time.** The agent refuses a second operation on a busy instance, even if the control plane's own check missed it.
- **Following.** The control plane calls `getOperation` with `after_revision` and `wait_seconds=20` in a loop.
- **Lost connection.** The agent finishes on its own. The control plane marks the job `disconnected`, and reads the result after reconnecting.
- **Acknowledging.** After storing the result, the control plane deletes the operation. The agent otherwise keeps results for 7 days.
- **Agent restart.** The agent records operations on disk. One that was interrupted becomes `failed` with `agent_restarted`, and the next status shows the real instance state. The agent does not continue it.

### Steps

Step names are stable, so the UI can translate them.

| Action | Steps | Notes |
| --- | --- | --- |
| `deploy` | `pull_image`, `create_volume`, `write_config`, `create_container`, `start`, `health_check` | On failure, removes the container, and the volume only if this operation created it. With `pack_files` or `backup`, the step `unpack` comes after `create_volume`. With `start: false`, the container is made but not started |
| `import` | `pull_image`, `create_volume`, `unpack`, `write_config`, `create_container`, `start`, `health_check` | Replaces imported RCON, port and proxy settings. Deletes the archive on success |
| `start` | `start`, `health_check` | |
| `stop` | `warn_players`, `save_world`, `stop` | Never kills. A timeout is `stop_timeout` |
| `restart` | `warn_players`, `save_world`, `stop`, `start`, `health_check` | |
| `kill` | `kill` | Only sent for an explicit force stop |
| `remove` | `warn_players`, `save_world`, `stop`, `remove_container` | Keeps the volume |
| `configure_instance` | `warn_players`, `save_world`, `stop`, `write_config`, `create_container`, `start`, `health_check` | Takes the complete spec. Always keeps the volume. If the server does not come back, restores the previous spec and fails with `config_rolled_back`. With `pack_files`, the step `update_files` comes after `stop`. See Updating a modpack |
| `manage_players` | `run_commands` | Needs a running server, otherwise `not_running` |
| `configure_proxy` | `write_config`, `stop`, `start`, `health_check` | Takes the complete server list and the domains that lead to certain servers. If the proxy does not come back, restores the last configuration and fails with `config_rolled_back` |
| `sync_plugins` | `check_files`, then with a restart `warn_players`, `save_world`, `stop`, `write_plugins`, `start`, `health_check` | Takes the complete list. See Plugins and mods |
| `backup` | `pause_saving`, `copy_files`, `resume_saving` | Copies the whole volume while the server runs. See Backups |
| `restore_backup` | `unpack_backup`, `warn_players`, `save_world`, `stop`, `restore_files`, `write_config`, `start`, `health_check` | Replaces the whole volume. If the server does not come back, puts the files from before back and fails with `config_rolled_back`. See Backups |
| `restore_files` | `unpack_backup`, then with a restart `warn_players`, `save_world`, `stop`, then `restore_files`, then with a restart `start`, `health_check` | Brings some files of a backup back and leaves everything else. With a restart, a server that does not come back gets its files from before, as with `restore_backup`. See Restoring some files |
| `replace_world` | `unpack`, `warn_players`, `save_world`, `stop`, `replace_world`, `start`, `health_check` | Replaces only the folders of the world. If the server does not come back, puts the old world back and fails with `config_rolled_back`. See Replacing a world |
| `upload_backup` | `upload` | Sends a backup to a cloud storage in parts. It has no instance, and other operations can run meanwhile. See Copies of backups |
| `delete_volume` | `delete_volume` | Refuses a volume that a container uses |

If a stopped instance is started with a change and does not come up, the previous state is restored and started too, and the operation fails with `config_rolled_back`. If the change already fails before the step `start`, the instance stays stopped, and the error is that of the step.

For a stopped instance, `configure_proxy` and `configure_instance` with `start: false` skip the stop, start and health check steps, and the instance stays stopped. So do `restore_backup`, `restore_files` and `replace_world`. A backup of a stopped instance or a proxy only has the step `copy_files`, and the other two are skipped. Proxies skip `warn_players` and `save_world`, because the console warns the person first.

### Clean stop and wanted state

These rules come from tests in the host agent prototype, on Docker and rootless Podman.

- **Never use the engine's stop call.** It kills the server when its timeout ends. The agent waits after each of these, and moves on only if the command could not be delivered:
  1. `stop` through `rcon-cli`.
  2. `stop` through the image's console pipe. Game servers are created with `CREATE_CONSOLE_IN_PIPE=true`, and the agent runs `mc-send-to-console stop` as user 1000. It returns no reply.
  3. SIGTERM through the engine's kill endpoint, as a last resort. Paper kept running after it when RCON was enabled but broken, and it is ignored while the image is still starting up. Proxies use only this step.
- **On timeout, the operation fails** with `stop_timeout` and the server is left as it is. A force kill is always a separate request.
- **Set the image's `STOP_DURATION` well above `stop_timeout_seconds`.** The image otherwise kills the server itself 60 seconds after SIGTERM.
- **Use the restart policy `on-failure`.** With `unless-stopped`, both engines started the server again after a clean stop.
- **Store the wanted state on the host.** `deploy`, `import`, `start` and `restart` set it to running, and `stop` and `kill` set it to stopped. After a host reboot, the agent starts the instances that should be running, even if the control plane is down.

### Changing settings

- **Waiting changes stay in the control plane.** While a settings revision waits, the next start or restart from the console is sent as `configure_instance` with the new spec, also for group and scheduled restarts. The job keeps its own type, `start` or `restart`.
- **A host reboot or crash** starts the server with the old spec, and the change keeps waiting.
- **Rollback:** the agent keeps the previous spec until the new one passes its health check.
- **`server.properties`:** the agent sets the fields and `properties` from the spec at each start, and leaves other entries as they are. It refuses locked entries itself, too. The list is in `InstanceSettings`.
- **Players:** the server's own files are the source of truth, so changes made in the game are kept. For bans and the whitelist of all servers, the control plane reads the files after each change and start, and sends what is missing with `manage_players`. `initial_whitelist` and `initial_operators` are used only for the first start on a new volume.
- **Configuration files:** the agent keeps a waiting text on the host and applies it at the next start from any cause, in a `write_files` step before `start`. It keeps the previous copy, and restores it if the health check fails.
- **Saved at once:** with `when: now`, the agent writes the text immediately and keeps the text before it as `previous`. Nothing checks whether the server still starts with it.
- **Secrets in files:** see Files.

### Files

`listFiles`, `changeFiles`, `downloadFile`, `uploadFile` and `unzipFile` work on everything in the data volume, for servers and proxies, running or not. They are plain requests and no operations, because none of them restarts anything.

- **Paths:** the agent resolves the real path and never follows a link. A link itself can be moved or deleted.
- **Access:** the agent decides for each path, and checks it again for each request. A folder cannot be moved or deleted while it holds a file with less than `full` access from this table.

| Files | Access | Changed through |
| --- | --- | --- |
| `server.properties` | `read` | Settings |
| `velocity.toml` | `read` | Servers behind it, and settings |
| `whitelist.json`, `ops.json`, the ban lists | `read` | Players |
| Plugin and mod files that the platform installed | `read` | Plugins |
| `eula.txt`, and names in the top folder that start with a dot | `read` | Nothing |
| `forwarding.secret`, the RCON files, and what an upload or a restore in progress keeps in the volume | `none` | Nothing |
| The file with the forwarding settings, while the server is behind a proxy | `edit` | Its text, at the next restart, so that the agent can put its own values back |

- **Secrets:** Paper and the forwarding mods keep the forwarding secret in a settings file. When a file of up to 1 MB leaves the host, the agent replaces that secret and the RCON password in `server.properties` with a marker. When such a text comes back, the agent puts the secret back.
- **Uploads:** the agent streams the file into the volume under a hidden name, checks its length, and then renames it. A broken upload leaves nothing behind. At least 2 GB of the disk stay free.
- **Unzipping:** the archive can come from anyone. The agent first reads its list of files, and refuses links, unsafe paths and more than fits on the disk before it writes anything. It then unpacks into a hidden folder, and counts what really comes out. 2 GB of the disk stay free, also if a server fills it meanwhile. The folder gets its name at the end, and only if that is free. Until then, operations do not have to wait.
- **Ownership:** new files and folders belong to the server's user.
- **Waiting texts:** they follow a file that is moved, and are dropped when it is deleted or replaced.
- **Busy:** the agent refuses a change with `instance_busy` while an operation changes the instance. An operation that starts during a change waits for it for up to 30 seconds. Changes are also refused while the files from before a restore or a new world are not back yet, because they would be lost.

### Backups

- **Where.** A backup is one `.tar.gz` of the whole volume, with the server's files at its root, in the agent's own folder on the host. `readBackup` streams it, and an import accepts it.
- **While the server runs.** `save-off` and `save-all flush` come first, so that the world on the disk is complete and does not change while it is copied. `save-on` always follows, also after a failure or a restart of the agent. A running server that takes no commands is not backed up, and the operation fails with `command_failed`.
- **Restore.** The backup is unpacked beside the files in use while the server still runs, so a damaged one changes nothing (`archive_invalid`). Then the server stops, and the two sets of files change places by renaming. The files from before are deleted only after the health check.
- **What a restore leaves alone.** Ports, memory and other settings, the forwarding secret and the servers of a proxy stay as the platform knows them, because `write_config` puts them into the restored files. Plugins become those of the backup, under the `revision` of the request. Plugins and files that wait for a start are dropped.
- **File manager.** Files cannot be changed during a backup or a restore. An upload that is still being sent is in no backup, survives a restore, and is put in place after it.
- **Disk space.** Both actions leave 2 GB free, or fail with `not_enough_disk`. A restore needs room for a second copy of the files.
- **Deleting.** The agent never deletes a backup by itself. The control plane decides, and `deleteBackup` can be repeated.

### Restoring some files

- **What is in a backup.** The agent writes a list of everything in a backup when it makes one. `listBackupFiles` returns it. For a backup from before that, the agent reads the whole archive once.
- **How.** Only the chosen files are unpacked beside the files in use. Then they change places with the current ones by renaming. Before the first file moves, the agent notes all of them, so it can undo the change from any point. If one of the chosen files is not in the backup, the operation fails with `command_failed` and nothing changes.
- **A folder** becomes as it was in the backup, so files that came later are gone from it. What the platform manages in it stays as it is now, and so does a plugin that the platform had installed back then. A file that the platform manages cannot be chosen itself (`file_not_allowed`).
- **Without a restart,** the server keeps running. That is right for files which it reads again by itself or on a command, and wrong for a world, because a running server would write over it. The control plane refuses that.
- **One player.** With `player`, the files are the inventory, advancements and statistics of that player. The server reads them when the player joins and writes them when the player leaves. So if the player is online, the agent disconnects them first, and waits until the server has saved. If they are back before the files are in place, the files from before return, and the operation fails with `command_failed`.
- **Waiting texts** for files that were replaced are dropped. Everything else that waits for a restart is applied by one.

### Backups from another host

- **The way.** Hosts do not talk to each other about this. The control plane reads the file from one agent and sends it to the other, so it also works for hosts behind a firewall.
- **Receiving.** `receiveBackup` announces a backup with its size and what `getBackup` of the first host said, and reserves the room. `writeBackupChunk` appends to it. After a break, `receiveBackup` says how much is there, and the control plane goes on from there. A damaged file is noticed when it is unpacked (`archive_invalid`), before anything has changed.
- **Using it.** `restore_backup` takes it like one of its own. `deploy` with `backup` fills its new volume with it, and the plugin list of the backup becomes that of the volume, under the `revision` of the request. So a server is copied with a new instance id, and moved with the same one.
- **Afterwards** the received file is deleted, whatever the outcome. One that nobody uses is deleted after a day.

### Updating a modpack

`configure_instance` with `pack_files` also changes the files of a modpack to those of another version, such as its settings and scripts. Its mods come before, with `sync_plugins`.

- **What the pack brought.** `deploy` writes `.craftmatrix-pack.json` into the volume, with the SHA-256 of every file of the pack. So backups have it too. A volume from before has none, and then `old_pack_files` says what the files looked like. Without either, every file that differs counts as edited.
- **What changes.** Only files that differ between the two versions of the pack. Files that the new version no longer has are deleted. Everything else stays as it is on the server, also if it was edited or deleted there. Files in the world stay, except for data packs and the settings of mods.
- **Edited files.** If a file changes that somebody had edited, the new one takes its place. The edited one goes to `before-modpack-update/<time>/`, and the message of the step says so.
- **If it fails.** The agent notes what it is going to do before it touches the first file. If the server does not come back, or the agent stops in between, it puts every file back.

### Replacing a world

- **Which folders.** The agent reads `level-name` from the server's `server.properties` and replaces the folder of that name. On Paper these are also the two next to it that end in `_nether` and `_the_end`. The new world gets that name, so no setting changes. A server whose world is not at the top of its files is refused with `command_failed`. On Bedrock, the folder is always `worlds/world`, and its add-ons go with it. The edition of the world must match the server, otherwise it is refused with `archive_invalid`.
- **How.** The world is unpacked beside the files in use while the server still runs, by the same rules as an import, so a damaged archive changes nothing (`archive_invalid`). Then the server stops, and the folders change places by renaming. The old ones are deleted only after the health check.
- **What stays.** Everything outside these folders. Plugins and files that wait for a start are applied, as at any other start.
- **The upload** is deleted on success, and stays for another try after a failure.
- **Disk space.** It needs room for the new world beside the old one, and leaves 2 GB free, or fails with `not_enough_disk`.

### Copies of backups

- **No keys on the host.** The control plane starts a multipart upload at the storage and sends a signed link for each part. The agent sends the parts with plain `PUT` requests, and returns their `ETag`s, the SHA-256 of the file and what else it knows about the backup (`info`). The control plane finishes the upload. The links are secrets, and appear in no log or error.
- **Speed.** With `limit_mbit`, the agent sends no faster than that.
- **Trouble.** A part that fails is sent again a few times. Then the operation fails with `upload_failed`, and the control plane plans the next try with new links.
- **Restore from a copy.** With `download`, `restore_backup` and `restore_files` first have the step `fetch_backup`, while the server still runs. A broken download goes on where it stopped. If it cannot be downloaded, the operation fails with `download_failed`, and with `archive_invalid` if its SHA-256 is wrong. Neither changes anything. The disk needs room for the file and the unpacked files. The file is deleted afterwards.

### Server commands

The agent runs `rcon-cli` inside the container through the engine's exec call. For its own work it uses a fixed set of commands: `list`, `list uuids`, `say`, `save-off`, `save-all flush`, `save-on`, `stop`, and for players `whitelist add`, `whitelist remove`, `op`, `deop`, `ban`, `pardon` and `kick`. In those, the control plane can only supply player names, which must match the name pattern or be online, and warning, ban and kick texts, which are passed with control characters removed. The prototype confirmed this on Docker 29.10 and rootless Podman 4.9, using the real image with a stand-in server file. It still needs a test with a real Minecraft server.

**Who is online.** `list uuids` gives the real names, while `list` adds the prefix of a team. On Paper, `minecraft:` comes before `list` and `kick`, because plugins can replace the short names. Each command leaves lines in the server's log, so a status ping comes first, and a server without players is not asked. A kick only takes the name of someone who is online, and is done once the list no longer has it.

No request mentions RCON. The image creates a random password at each start, and `rcon-cli` finds it inside the container, so the control plane never holds one.

`runCommand` passes on a line that an Admin typed. It is a single argument of `rcon-cli`, so no shell reads it, and it cannot begin with a dash. It is no operation and waits for none. Only what turns saving on or off is refused while a backup copies the world.

### Bedrock servers

Bedrock servers run Mojang's own program. The host downloads it from Mojang when the server starts. The same actions and steps work, with these differences.

- **Ports.** The game needs one port number for TCP and for UDP, and the same number inside and outside the container. The spec has it once, and the agent publishes both.
- **Address.** The server tells the games of players where to send their UDP traffic. That is `player_address`, or else the address that the host uses for its own connections. It has to be an IP address.
- **Local network.** With `lan_visible`, games in the network of the host find the server by themselves. They look for servers with a broadcast to UDP port 7551, which does not reach a container. So the agent listens on that port while a server on the host wants it, and passes each packet on to all of those servers. Their answers go back the same way, and so do the first messages of a player who joins. Playing uses the server's own port. The agent only answers addresses in a network that the host is connected to directly. If another program has the port, `create_container` fails with `port_unavailable`.
- **Health.** The agent asks the server's TCP port for its status.
- **Commands.** There is no RCON. The agent writes to the server's console with the image's `send-command`, and reads the answer in the log. It uses `list`, `kick`, `say`, `stop`, `save hold`, `save query`, `save resume`, `allowlist reload` and `permission reload`. A line from `runCommand` is written the same way, and its answer is only in the log.
- **Players.** The agent edits `allowlist.json` and `permissions.json`. The second one needs the number that Microsoft gave a player, so a player can only become an operator after joining once. There are no bans.
- **Backups.** `save hold` and `save query` list the files of the world with the length that is complete, and only that much is copied. `save resume` always follows.
- **Worlds.** `import` and `replace_world` take a world of the Bedrock game, from a `.mcworld` file or any other archive. A whole Bedrock server is not taken over.
- **Not there:** plugins and proxies. The agent refuses them with `invalid_request`.

**Add-ons** are plain requests, like files. `uploadAddon` takes a `.mcaddon`, `.mcpack` or `.zip` file and puts its packs into the world. A pack with an id that the world has already replaces the old one. The running server keeps its files: a change writes new folders and the lists of the world, and the next start deletes what is no longer used. `turnOnBetaApis` changes `level.dat` at the next start, and nothing can turn it off again. A new server can start with add-ons: `storeAddonFile` brings each file first, and `deploy` unpacks them into the new volume. The game makes `level.dat` only at its first start, so with `beta_apis` the deploy ends with one more restart.

### A proxy in the local network

With `lan_visible`, a running proxy that is open to players shows up in the server list of Java games in the network of the host. Such a game listens on UDP port 4445 of the group `224.0.2.60`, and takes the address of the sender. So the agent itself sends the message, every 1.5 seconds and into each private network that the host is in. It holds the port and the `motd` without its colors, or else the name. This needs no open port on the host.

Bedrock games do not find a proxy this way. They would ask on UDP port 7551, but Geyser only accepts players with a proof of their Microsoft account, and a console sends none to a server in the local network.

### Forwarding support by server type

When `forwarding_secret` is set, `write_config` turns account checks off on the server and sets up Velocity modern forwarding. Paper supports it directly. Fabric needs the FabricProxy-Lite mod and Forge and NeoForge need ProxyCompatibleForge.

The control plane installs that mod like any other, before the server joins the proxy: in `plugins` for a new server, or with a staged `sync_plugins` that the following `configure_instance` applies. It is locked while the server is behind a proxy.

### Proxy networking

| Server is on | `network` in the server's spec | `address` in the proxy's list |
| --- | --- | --- |
| The proxy's host | `bind: none`, and both share `proxy_network` | The server's container name, `cm-` followed by its instance id |
| Another host | `bind: private` with a port from the host's backend range | That host's private address |

The agent names every container `cm-<instance id>`, so the control plane can work the address out itself, and renaming an instance does not affect its proxy.

On a shared network, the agent reads its private address from its own configuration file, which the installer writes. With WireGuard it is `own_address`. The installer also adds the firewall rule that opens the backend range to the private network only. The agent has no firewall or network rights.

An outside server, which an imported proxy lists but the platform does not run, keeps its own address in the proxy's list. An address such as `localhost` means the old proxy's machine, so the control plane replaces it with the private address of the host that the Admin picks. The agent writes names as quoted TOML keys.

### Importing a proxy

1. The inspection reads `velocity.toml` and returns the servers, landing order, forced hosts and forwarding mode. The secret is not in the inspection. The control plane fetches it with `readForwardingSecret` and stores it encrypted.
2. The proxy keeps its secret if it already uses modern forwarding. Otherwise the control plane creates a new one, and the Admin must confirm that every outside server is switched over first.
3. The control plane sends the `import` action, then `configure_proxy` with the complete list.

### Import folder

The folder is fixed when the agent is installed, `/var/lib/craftmatrix/import` by default. The agent lists only its direct contents, reads only regular files inside the chosen item, and refuses links that lead out of it. It never changes the folder. The old server must be stopped first, so that its world is complete.

### Changing a proxy's servers

`assignProxyServers` needs no action of its own. The batch sends, in this order:

1. `configure_proxy` to each other proxy that loses a server.
2. For each server that joins, `sync_plugins` if it needs a forwarding mod, then `configure_instance` with the new secret and network.
3. `configure_proxy` to this proxy, once.
4. `configure_instance` for each server that leaves, which turns account checks on again before it gets a direct port.

A changed address waits in the control plane like a settings revision, and the next restart from the console sends it with `configure_proxy`.

The control plane saves the previous settings before the first step. If a step fails, it sends the same actions with those settings, in reverse order, to everything already changed. Group restarts do not do this. They stop and skip the rest.

### Plugins and mods

Paper and Velocity load files from `plugins`. Fabric, Forge and NeoForge load them from `mods`. The agent picks the folder.

1. The control plane finds the exact file on Hangar, Modrinth or CurseForge and downloads it. It checks the size and the strongest hash the source publishes, then computes a SHA-256. A file that does not match, or has no published hash, is refused with `download_mismatch`. Files an Admin uploads have only the SHA-256.
2. The control plane sends the file with `storePluginFile`. The agent checks the SHA-256 again.
3. The control plane starts `sync_plugins` with the complete list. If the agent lacks a file that is already installed, as after a restore of a backup from another host, it takes the file from the volume and checks its SHA-256. A file that is needed and still missing fails with `plugin_file_missing`, before anything else happens.
4. The agent stages the files and never replaces files under a running server. With `restart: true` it restarts the server now. A stopped server gets the files at once and stays stopped.
5. Otherwise the files wait for the next start from any cause: `start`, `restart`, `configure_instance`, `configure_proxy` or a host reboot. That operation gains a `write_plugins` step before `start`.
6. If the health check then fails, the agent restores the previous files, starts the server with them and fails the operation with `config_rolled_back`. The staged list is dropped on the host, and the control plane shows it as failed.

- After each start the agent reports the `plugins_revision` in use, in the operation's result and in the status.
- Hosts never contact the three sites, and never hold the CurseForge API key.
- A disabled plugin keeps its file, renamed so that the server does not load it. Removing a plugin keeps its settings folder.
- The agent changes only files it installed itself. If a new file has the name of another one, the operation fails with `plugin_file_conflict`.
- Plugins run with the server's full rights inside its container. The hash check proves that the file is the published one, not that it is safe.

### The live map

The file `craftmatrix-map.jar` in the list of plugins is BlueMap, and turns the map on. No other field is needed.

- Before every start, the agent writes all settings of BlueMap: one map for each dimension that the world has then, no 3D models, no web server, no statistics and no pictures of players. Files in that folder are read-only for everyone else.
- BlueMap keeps everything in `.craftmatrix-map` in the volume. Backups leave that out.
- `readMap` lists the maps and where players are, which BlueMap writes every 3 seconds. `readMapTile` returns one picture. Both read from the container of the server, also while it is stopped.
- While the map is off, `readMap` says with `conflict` if another BlueMap is there or has left its settings, which the agent would replace.
- When the file leaves the list, the agent deletes the map and the settings. It does the same when a change that added the file is rolled back.

## Reads

- **Status:** the control plane calls `getStatus` every 10 seconds. After 30 seconds without an answer, the host shows as offline and its instances as `unknown`.

## Logs

The agent keeps the logs of every server and proxy on the host for at least 30 days. The control plane reads them when asked and stores only an index of what exists.

- **Capture:** the agent follows each container's output and writes compressed daily files in its own folder, apart from the container and the volume. Logs therefore survive a restart, a recreated container, a removed server and a control plane outage.
- **No lost lines:** the agent reads the last output before it removes or recreates a container. After an agent restart it continues from the engine's own log, which it limits to about 60 MB per container.
- **Crash reports:** new ones are copied in as lines with the stream `crash_report`. Log files that a plugin writes for itself are not covered.
- **Expiry:** the agent deletes a daily file only when it is older than `log_days`, which cannot be set below 30.
- **Low disk:** under 2 GB free, capture pauses and a gap with the reason `low_disk` is recorded. Logs that have not expired are never deleted to make room. The placement check reserves 500 MB per instance for logs.
- **Other logs:** the agent keeps its own logs under the host id. The control plane keeps its own logs the same way, on its own volume.
- **Removed host:** its logs stay on that machine and can no longer be read from the console.
- **Player history:** every minute, the control plane searches the new lines of each server with `readLogs` for players who joined or left, and stores who it was and when.

## Performance history

- Every 30 seconds the agent measures CPU and RAM for the host and each running instance. Host disk use is measured each time, and volume sizes every 15 minutes, because scanning a large world is slow.
- The agent buffers samples for 24 hours. The control plane calls `readMetrics` every minute with the time of the last sample it stored, so an outage of up to a day leaves no gap.
- The control plane stores one row per minute with the average and peak, for 30 days by default. Reading the same samples twice is safe, because a minute is written again as a whole.
- Every 30 seconds the agent asks each running Java server for its game time, which grows by one with each tick. Two answers give the ticks per second (TPS) in between, where 20 is full speed. This works the same with Paper, Fabric and Forge. There is no value for a proxy or a Bedrock server, and none while the game pauses because nobody is online.
- CPU is counted in cores in use, so 1.5 means one and a half cores.

## Uploads

The browser speaks tus 1.0.0 to the control plane, which passes each chunk to `writeUploadChunk` at the same offset and keeps no copy. After the last byte, the agent inspects the archive: it checks the format, unsafe paths, links and unpacked size, and reads each world's version from `level.dat`. The admin sees that result before anything starts. Unfinished uploads expire after 24 hours.

## Versions

The path starts with `/v1`. New optional response fields can be added at any time, and the control plane ignores fields it does not know. The agent rejects unknown request fields, so the control plane must check `agent_version` before it uses a new one.
