# Decisions and assumptions

## Settled

- Go for the API and the host agent, React for the web UI, PostgreSQL for data.
- Paper is the recommended server. Fabric, Forge 1.14 or newer and NeoForge are also supported, because they work with a Velocity proxy. Vanilla is not supported.
- Velocity is the only proxy type.
- Every account needs an authenticator app. A person can trust a browser for 30 days, which then asks only for the password. Signing in again does not extend that.
- Hosts connect through WireGuard unless they already share a private network.
- A host behind a firewall that blocks incoming connections opens the connection by itself, to a WireGuard port that the control plane only listens on. Everything between the two then goes through it. An Admin says so when adding the host. Other hosts are still reached directly, so nothing changes for them.
- A host behind a firewall connects directly to hosts that are not. Two hosts that are both behind one exchange their packets through the control plane, so players on such a server are cut off while the control plane is down.
- The control plane listens on UDP port 51821, because a game host on the same machine already uses 51820. It runs WireGuard inside the API and needs no rights for it.
- Deleted data can be restored for 7 days.
- Servers and proxies are backed up on demand and on a schedule, while they run. They are kept on the host of the server, and an Admin can download them.
- Backups can be copied to cloud storage, with any provider that speaks the S3 protocol. Only Admins can add a storage, and Operators can choose one for a backup or schedule. A host never sees the keys of a storage, only links that work for 3 days. The copies are not encrypted by CraftMatrix.
- An Admin can move a server to another host, or copy it. The files go through the control plane, so this also works for hosts behind a firewall. The server is offline while its files travel, because sending them while it runs and then once more would be much more complicated. Until it runs on the new host, nothing changes for the old one, and if it fails, the server starts there again. Its old files are kept for 7 days. Its logs stay behind and are no longer shown. Proxies cannot be moved or copied, because players connect to their address.
- Operators can make backups. Only Admins can restore, download and delete them, because a backup contains secrets. The same goes for looking into one and bringing back a part of it. For one player, the server does not restart, but the player is disconnected for a moment, because the server would otherwise write over their files.
- Operators and Admins can read logs. Viewers cannot.
- Only Admins can send commands to a server, because a command can make anyone an operator in the game or change any setting. The audit log records each one, with its text. `stop` and `restart` have to be done with their buttons, so that CraftMatrix knows what is wanted. Proxies take no commands, because their image only offers that through a plugin by somebody else.
- Plugin management is in the first release, with Hangar, Modrinth and CurseForge. It covers mods for Fabric, Forge and NeoForge and Velocity plugins too, and only Admins can change them.
- An Admin can upload a plugin by hand when a source does not allow the download. The 100 MB limit on that is a guess.
- A modpack from Modrinth or CurseForge, or an uploaded server pack, becomes a new server, and only Admins can do that. The scripts in a server pack come from strangers, so they are never run, and CraftMatrix installs the loader itself. Packs for Quilt cannot run, because that loader is not supported. The pack fixes the versions of Minecraft, the loader and its mods.
- A server can move to a newer version of its modpack, after a backup. Nothing does this by itself, because players have to update their game at the same time. Mods that were added, left out or turned off on the server stay so. Files that were edited on the server stay too, unless the new version changes the same file. Then the new one is used and the edited one is kept in the folder `before-modpack-update`, because mods often cannot read old settings. An older version, another loader or another pack is not possible, because the world would lose its content. A backup goes back.
- An Admin can pick a world from CurseForge, which becomes a new server or replaces the world of an existing one. A new server runs Paper in the version of the world, unless the Admin picks a template. Modrinth and Hangar have no worlds.
- The page **Browse** has a section for everything that can be added to a server or become one: plugins, mods, modpacks, data packs, resource packs, add-ons, worlds and servers. It also has every other kind of content that Modrinth and CurseForge list for Minecraft, such as shaders, customization, skins and scripts. No server can get those by itself, so they lead to their own page. The sections are grouped by who can use them: Java and Bedrock players, Java only, or Bedrock only. Both means content for Java servers that asks nothing of players, because Bedrock players can join those through a proxy. Every project says what players have to install in their own game. Each section filters by all categories of the sites. Without a CurseForge key, its categories open on its own site. MCPEDL and Planet Minecraft always open on their own sites, because they have no interface for programs and forbid them to collect what is on their pages. Only Admins see it, because only they can add these. The servers are those that people list on Modrinth. One becomes a new server with the same modpack, but without its world and plugins, which nobody publishes.
- Replacing a world makes a backup first, unless the Admin turns that off. Data packs, inventories and positions of players belong to a world, so they are replaced too. Settings and plugins stay. If the server does not start, the old world returns.
- Admins can change all server settings after deployment.
- The roles Viewer, Operator and Admin are for all servers. An account can also have a role on single servers, which adds to that. With the role **Chosen servers only** it sees nothing else. An Admin of a single server manages its settings, files, plugins, players, backups and schedules, and sends it commands. They can move it to another version of Minecraft or of its modpack, but only an Admin of all servers can upload a newer server pack. They cannot remove it, move it to another host, copy it, replace its world from an import, change its memory and CPU limit, or how players join, because that concerns the host and the other servers. They can run programs in the server and read its secrets, such as the one it shares with its proxy, so the role is for people who are trusted. Alerts on phones and the lists for all servers are only for accounts with a role for all of them.
- The agent is installed by hand with one command from the console, never over SSH. Admins update it from the console, and nothing updates it by itself. With Podman, the agent has no special rights, but updates let the control plane run programs as root on every host.
- Adding a Velocity proxy also lists every server behind it, and Admins can assign several servers to a proxy at once.
- Bedrock players join Java servers through a Velocity proxy with Geyser and Floodgate. An Admin turns that on for a proxy, and the platform installs both, opens the port and sets them up. Game servers need nothing for it. Consoles can see the proxy as the game of a friend through MCXboxBroadcast. That is off by default, because it needs a spare Microsoft account that could be banned.
- The template Java and Bedrock makes a server and a proxy for both editions in one request. It is part of `deployInstance` and not a stored template, because a template describes one instance. The agent announces proxies to Java games in the local network. Bedrock games cannot find a proxy there: Geyser takes only players with a proof of their Microsoft account, and consoles send none to a local server. Taking them without it would let anyone play under any name.
- Portals in a lobby come from a small plugin of our own, not from one of the three sites. An operator marks the spots in the game, and each server behind the proxy takes the next free one. The proxy needs no plugin. It works on Paper 1.20 or newer.
- Protecting a server comes from a small plugin of our own too, because the spawn protection of Minecraft only covers the Overworld, needs an operator to work at all, and stops no explosions, fire or mobs. It works on Paper 1.20 or newer, and covers the whole server. It refuses what it does not know, so new blocks of Minecraft are safe until we allow them. Players can still fight, because that is a setting of its own.
- The live map of a Java server is drawn by BlueMap from Modrinth, without its 3D models and its web server, and shown in the console. The agent reads the pictures and the places of players, so no port is opened. It shows everyone, including spectators, so only Operators and Admins see it. BlueMap downloads the game for its colors, so an Admin accepts the Minecraft EULA when turning it on. The map is left out of backups, because it can be drawn again. Bedrock servers have none yet.
- Servers behind an imported proxy are brought in one at a time, with a short stop for each.
- Logs of all servers and proxies are kept for at least 30 days, also after a server is removed.
- CPU, RAM and disk use are monitored, with history. For Java servers, so is the speed of the game in ticks per second (TPS), which shows lag. Bedrock servers have no way to ask for it that stays out of their log.
- Nobody needs a CurseForge API key, and CraftMatrix needs no service of ours. The main way to add-ons, worlds and CurseForge modpacks is to download them on the site and choose the file in the console. For a modpack this is its server pack, because the normal download only lists the mods. An Admin can add a key to search CurseForge from the console.
- The console shows which server software, plugins, agents and control plane are out of date. It checks every 6 hours and never updates anything by itself.
- A restart installs the newest build of the same Minecraft version, so Operators can do that. Only Admins can change the version, because that makes a backup, can upgrade the world and can change plugins.
- If a server does not start with its new version, its files, plugins and version from before return. An older version than the world has is only reached by restoring a backup.
- Changing a server's type, such as from Paper to Fabric, is not built. Worlds and plugins do not carry over.
- The 30-day logs cover console output and crash reports, but not separate log files that plugins write.
- Logging pauses when a host has under 2 GB of free disk, which can leave a gap in the 30 days.
- Operators can force kill a server, after a warning about data loss.
- Operators can see who is online and kick players. Only Admins can ban, because a ban lasts.
- The history of players is read from the lines that the game itself writes when somebody logs in or is gone, so it needs no plugin and no newer agent, and reaches back to before the feature existed. The control plane stores names and times, but no addresses. They are kept until the server is removed, because the total time played would be wrong otherwise. Operators can see it, as they can read the log.
- Only Admins can edit groups, but Operators can restart them.
- Every account must use multi-factor authentication.
- A world upload can be up to 4 GB, and a whole server archive up to 20 GB.
- Admins can browse, edit, upload and download the files of servers and proxies. Files that the platform manages can be read there but only changed on their own page.
- Alerts go to phones and browsers as push messages, and to Discord through webhooks. Everyone turns them on for their own devices, and only Admins add Discord channels. The control plane cannot report its own outage.
- Hosts run Ubuntu LTS, Debian or Rocky Linux.
- One list of bans and one whitelist cover all servers, and each server can have more entries of its own. The list for all servers wins over an unban in the game, from the next start on. Operators stay per server.
- The page **Customizations** of a server lists everything that customizes it by type, and leads to where more of each is added. For Java these are plugins or mods, data packs, the resource pack and the world. For Bedrock they are add-ons, behavior packs, resource packs and the world. A proxy only has plugins, so it keeps the page **Plugins**.
- Data packs and the resource pack of a server are managed under **Customizations**. A server offers one resource pack. Players download it from Modrinth, or from the control plane if it was uploaded or comes from CurseForge.
- Bedrock servers run Mojang's own server software, with add-ons in their world. Each host downloads it from Mojang after someone has accepted the EULA, so CraftMatrix passes nothing of it on. They have one port of their own and no proxy. If it is turned on, the agent answers games that look for servers in the local network, so consoles can find them without a proxy or a spare account. The servers stay in their containers, and Microsoft sign-in stays on. A world from the Bedrock game can be imported, as a new server or in place of the world of one. Whole Bedrock servers cannot, because their settings are for a program that CraftMatrix sets up itself. Admins upload add-ons or give a direct link, or pick them from CurseForge if they have a key, also for a server that they are about to make. MCPEDL is only a link, because it has no API and its terms forbid programs to read it. Since April 2025, its new and updated add-ons are on CurseForge too. Where an add-on came from is not stored, so nothing says when a newer version is out.
- CraftMatrix is open source under AGPL-3.0. Everything it passes on is listed with its license in the console.

## Assumptions to check

The contracts work with these guesses, and each can change without a redesign.

| # | Assumption | Where it shows |
| --- | --- | --- |
| A3 | Cross-host servers use ports 25600 to 25699 on the private address, and those are free | `hosts.backend_port_min` and `backend_port_max` |
| A5 | A server sits behind at most one proxy | `proxy_backends` |
| A6 | An unfinished upload is deleted after 24 hours | `imports.expires_at` |
| A7 | The agent uses port 9443, enrollment tokens last 1 hour and certificates last 90 days | `agent-protocol.md` |
| A8 | "All server settings" includes text settings files of the server, its plugins and its mods | `saveConfigFile` |
| A10 | Log retention and performance history are in the first release, and history is also kept for 30 days | `updateRetention` |
| A11 | Logs stay on each host, so losing a host loses its logs | `agent-protocol.md`, Logs |
| A12 | Agent and control plane logs are kept for 30 days too | `log_sets` |
| A14 | Viewers can see performance history | `getInstanceMetrics` |
| A15 | Hosts in a WireGuard network get addresses from 10.213.0.0/24 and use UDP port 51820. The range can be changed until the first such host is enrolled. A small root helper on each host applies the list of hosts | `configureNetwork` |
| A16 | Large worlds can be copied from a fixed import folder on the host instead of uploaded | `listImportFolder` |
| A17 | A failed change to a proxy's servers puts the servers and proxies back as they were | `Batch.rollback` |
| A18 | An upload in the file manager can be up to 4 GB, and has to start again if the connection breaks for more than a minute | `uploadFile` |
| A19 | A file deleted in the file manager is gone at once, unlike a whole server, which can be restored for 7 days | `changeFiles` |
| A20 | High use means 90% of CPU or memory for 5 minutes, or a disk that is 90% full. Lag means that a Java server runs below 15 ticks per second on average for 5 minutes | `updateAlertSettings` |
| A21 | Anyone who knows the address of a resource pack on the control plane can download it, because the games of players have no account. The address contains the hash of the file | `downloadResourcePack` |

**Searching CurseForge needs an API key** that you apply for, so it is an optional extra. When an Admin adds one, the console tries it against CurseForge and saves it only if it works. CurseForge's terms restrict saving data from its API, so the platform keeps only the ids and file details of an installed CurseForge file. Whether that is allowed is a question for CurseForge.

**Tested outside these files:** the host agent prototype stopped real Paper servers cleanly on Docker and rootless Podman.

**Not tested yet:** alerts on real phones and in a real Discord channel, the installer, WireGuard, the firewall rule and starting again after a reboot. These need a real host and belong to M4 and M5. The plugin contracts follow the three sites' documentation and other tools' use of them, and have not been tried against the live sites.
