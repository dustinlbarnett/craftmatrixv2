# Lifecycle orchestration (M3)

Decides what servers and proxies should look like, and starts the jobs that make it so: templates, placement checks, deploy, start, stop, restart, remove, data volumes, settings, players, files, versions, groups, schedules, backups, add-ons, and which servers are behind which proxy.

Owns `approved_images`, `templates`, `instances`, `instance_ports`, `volumes`, `settings_revisions`, `proxy_configs`, `proxy_backends`, `groups`, `group_members`, `schedules`, `schedule_runs`, `backups`, `backup_storage`, `shared_players`, `shared_player_syncs` and `lobbies`. M2 writes the observed state and the players of an instance.

## Interface

```go
servers := lifecycle.New(lifecycle.Config{Pool: ..., Runner: ..., Agents: ..., Mods: ..., Plugins: ..., Modpacks: ..., Addons: ..., Versions: ..., ImportDone: ..., Started: ...})
api.Handle(servers.Handlers()) // servers.Streams() has those that send files
inventory.OnRemove(servers.HostRemoved)
inventory.Observe(servers.Observe)
go servers.Run(ctx) // schedules, volumes and backups that are due, copies of backups, player lists, lobbies, first templates
```

**For M6 (imports).** `CreateImported(q, tx, in)` creates the server or proxy and its `import` job in the caller's transaction. Call `AfterCommit` with the result after the commit. M6 writes the audit event. `Config.ImportDone` runs with every outcome of the job, in the transaction that stores it. If the import fails, the new instance and its volume are gone again, and the entry in `replaces_backend` stays an outside entry.

`ReplaceWorld(q, tx, in)` works the same way for a server that exists. It makes a batch of a backup and a `replace_world` job, and `AfterReplace` follows the commit. `OwnImage` picks the image for a server that runs the version of its world.

**For M9 (plugins).** `Config.Mods` manages the mod that Fabric, Forge and NeoForge servers need behind a proxy. Without it, these servers cannot join a proxy, and the API says `no_forwarding_mod` or `missing_dependency`. Paper needs no mod. `Join` and `Leave` can return a `sync_plugins` job, which runs directly before the restart of that server, also when an assignment is undone. `Config.Started` runs after every job that can have started an instance. `Config.Plugins` stores the plugin list with a backup, and puts it back with a restore. It is called instead of `Started` then.

**For M9 (modpacks).** `CreateModpack(q, tx, in)` creates a server and its `deploy` job in the caller's transaction, like `CreateImported`. `ImageFor` picks the image. An archived template stands in for the one that people choose otherwise. `Config.Modpacks` brings the files to the host while the job runs, and knows the version of the loader for every later start.

**For the resource pack (M9).** `Properties` returns entries of `server.properties` in the active and the waiting settings. `SetProperties` changes some of them on top of what waits, and leaves the others alone.

**For M11 (updates).** `Config.Versions` knows which releases there are and which Java each needs. `CompareVersions` orders versions of Minecraft.

## Rules

| Situation | What happens |
| --- | --- |
| Settings saved | They wait as `pending`. The next start or restart applies them, including those of groups and schedules |
| Agent rolled the settings back | The revision is `failed`. After any other failure it keeps waiting |
| A proxy has waiting settings and a waiting server list | One job is one action. The restart applies the settings, and the list waits for the next one |
| Deploy or import fails | The instance is gone. A new volume is deleted, a reused one is kept |
| Deploy fails with `agent_restarted` | The instance stays in the list, because the container may exist. Remove it by hand |
| Deploy behind a proxy | The server joins the list only once it runs, so a failure never touches the proxy |
| Exposure change fails | The old exposure returns. Its port stays reserved until the job ends |
| Remove | The volume is kept. Behind a proxy, the proxy drops the server first |
| Volume deleted | It can be restored for 7 days. After that, or with `immediately`, the agent deletes it |
| Server is stopped | Group restarts and scheduled restarts leave it stopped, also if that happens while it waits for its turn. It can be backed up, and stays stopped when a backup is restored |
| Backup fails | Its entry stays as `deleting` until the host has confirmed that no file is left |
| Scheduled backup works | The oldest ones of that schedule and instance beyond `keep` are deleted. A failed one deletes nothing. If the schedule has a storage, this happens once the copy is ready, and only backups with a ready copy count |
| Copy of a backup fails | It waits 15 minutes, 1 hour and 4 hours, then it is `failed` until a person tries again. The parts that were sent are dropped |
| Host or storage cannot be reached when a backup is deleted | Its entry stays as `deleting` until both have deleted their file |
| Host removed | Backups with a ready copy stay in the list, and can be restored on another host |
| Restore on another host | The host fetches the copy from the storage. Without one, the control plane brings the file from the first host |
| Move fails before the server runs on its new host | It starts again where it was, if it ran before. Nothing else has changed |
| Move fails at the proxy | The server stays on its new host, and the proxy gets its address with the next restart |
| Move succeeds | The old files become a volume of their own, which is deleted after 7 days. The old container is removed as soon as that host answers |
| Copy fails | The new server is gone again, with its volume |
| One backup, scheduled start or scheduled stop of a group fails | The others still run |
| Backup before a restore | It is deleted after 7 days. If it fails, the restore does not start |
| World replaced | Its version is stored with the volume. A running server is upgraded at once, and a stopped one keeps the version of the world until it starts |
| Replacing a world fails | The host puts the old world back, and nothing changes in the database. The backup from before stays for 7 days |
| Restore fails | The files and plugins from before are back, and nothing changes in the database |
| Part of a backup is restored | Plugins, settings and versions in the database stay as they are. Files that the console manages are refused, and so is a part of a world from a newer Minecraft version |
| Server removed, or schedule deleted | The backups stay until someone deletes them |
| Schedule is more than 10 minutes late | That run is skipped as `missed` |
| Scheduled start or stop has nothing to do | That run is skipped as `wrong_state`, which is no alert |
| Scheduled command is due | The run is stored first and the command is sent after that, without a job. So it is never sent twice, but is lost if the control plane ends at that moment. In a group, it goes to all servers that run at once |

**Copies of backups** (`copies.go`, `storage.go`) go straight from the host to the storage. The control plane starts a multipart upload, sends the host one signed link for each part with an `upload_backup` job, and finishes the upload itself. So a host never has the keys. The job has no instance, and the server can be used meanwhile. Each host sends one copy at a time. A restore on a host without the file gets a signed link to the copy.

**A part of a backup** (`parts.go`) is some files, or what one player had. The list of what is in a backup comes from its host and is kept with the backup, so a backup whose host is gone can still be looked into if the list was fetched before. Players and worlds are read out of that list, in both layouts that Minecraft has used for player files. Who can restore the whole backup can also do this, with the same role on that server. A part only goes back to the server the backup is from.

**Moves and copies** (`move.go`, `transfer.go`) are batches around a backup that the list does not show. A copy is a backup and the deploy of a new server from it. A move is a stop, a backup, and a deploy of the same instance on the new host. The database names the old host until that deploy has succeeded, and then `doneMove` switches the instance, its volume and its ports at once. `bringBackup` sends the file from host to host and goes on after a break. A move is refused while changes to plugins or settings files wait, because those are not in the files.

**Changing the version** (`versions.go`) is one batch: a backup, the plugins that were chosen, and the start with the new version. The image changes too if the version needs a newer Java and an approved image has it. If a step fails after the backup, the server gets back its files, plugins, image and version, and runs again if it ran before. Only a newer version can be chosen, and none for a server from a modpack, which changes its version together with the pack: `UpdateModpack` makes the same batch for M9. Its first job has `get_pack`, so that `Config.Modpacks` downloads everything before the server stops. A backup of an older version is restored together with that version.

**Files** (`manager.go`) are streamed between the browser and the agent, and nothing is stored here. The agent decides what may be changed. `Streams()` returns the handlers for uploads and downloads. Changes and uploads are in the audit log with their paths, and reads and downloads are not.

**Commands** (`command.go`) go straight to the agent and are not jobs, so they work while one runs. `sendCommand` is for every part of this module that needs one, and its caller writes the audit log. `cleanCommand` says early whether a command can be sent.

**Bans and whitelist for all servers** (`shared.go`) are kept here and written into each server's own files. After a change and after every start, the files are read, and a `manage_players` job sends what is missing. That repeats until nothing is, so a job that did half of its work does no harm. A removed name stays in the table as `removed`, and each volume notes the revision up to which it has seen removals. So a name is removed once, and can be banned on a single server later. A restored backup goes back to the revision of its time. A problem is tried again after 1 minute, 15 minutes, 1 hour and then every 4 hours. No sync starts on a server that has an unfinished job, also one that waits in a batch.

**Proxy assignment** changes the database at once and sends one batch: old proxies first, then servers that join, then the proxy, then servers that leave. The setup from before is stored in the batch. If a job fails, that setup returns to the database and is sent again to everything the batch touched, in reverse order and with unreachable hosts last. The revision still goes up, so that an old browser tab cannot save over it.

**Bedrock players** (`geyser.go`) join through Geyser and Floodgate on a proxy. The change stores the port, the address and enough memory at once, and sends one batch: the plugin list of M9, then the new settings with the restart. If a job fails, all of that goes back.

**A server with its own proxy** (`deploy_proxy.go`) is `deployInstance` with `new_proxy`. The files of the plugins go to the host first, and M9 records them for the empty volume of the proxy. Then one transaction stores both instances and starts one batch: deploy the proxy, deploy the server, send the server list. The proxy goes first, because a server without one is of no use. If the proxy fails, the runner cancels the job of the server, and its rows go as after any failed deployment.

**Portals in a lobby** (`lobby.go`) are made by [our own plugin](../../lobby/README.md). A loop looks every 3 seconds which servers are behind the proxy of each running lobby and whether they are online, and sends the plugin the list as a file when it has changed. There is no job for it, because nothing restarts. Where the spots are is only known to the plugin.

**Placement** counts the memory limits of all instances on a host, running or not, and the larger of the current and waiting limit. 400 MB of each host are left out, for Linux, the container engine, the agent and perhaps the control plane. Direct access cannot use the port range meant for servers behind a proxy.

**Bedrock servers** (`bedrock.go`) always have a port of their own, for TCP and UDP. They cannot be imported, and are left out of proxies and of the lists for all servers. A template can leave the version open. Then the newest one is looked up when a server is deployed, and the server keeps it until someone changes the version. Add-ons go straight to the agent, from an upload or from CurseForge through M9, which keeps them in the world, so nothing about them is stored here. A new server gets its first add-ons from the files that M9 keeps for a day: the deploy job sends them to the host before it starts. The address for players is the one in the settings, or the address of the host if that is an IP address.

**Names on the host** are `cm-<instance id>` for containers, `cm-<volume id>` for volumes and `cm-net-<proxy id>` for the network of a proxy. Java servers listen on 25565 and proxies on 25577 inside their container, and Bedrock servers on the same port as outside.

**First start** adds three images and the templates "Paper 26.3", "Bedrock" and "Velocity". This happens once, so deleting them is final.

## Tests

`go test ./internal/lifecycle/` runs every workflow against real mock agents. It needs PostgreSQL 16 in `CRAFTMATRIX_TEST_DATABASE_URL`, and skips almost everything without it.
