# Changelog

What is new in each release, for the people who run CraftMatrix. `deploy/release-notes.sh` turns a section into the release notes on GitHub.

## 0.1.0

The first release. CraftMatrix runs Minecraft servers and Velocity proxies on your own Linux hosts, from one web console.

**What it does**

- **Servers:** Paper, Fabric, Forge, NeoForge and Bedrock, in containers on Docker or rootless Podman. Import worlds and servers, change versions, and move or copy a server to another host.
- **Players:** a Velocity proxy in front of your servers, with Geyser for Bedrock players. See who is online and who played, and share bans and a whitelist across Java servers.
- **Content:** plugins, mods, modpacks, data packs, resource packs, worlds and add-ons, from Modrinth, Hangar, CurseForge or a file.
- **Daily work:** a command console, a file manager, schedules, logs for 30 days, performance history, and a live map for Java servers.
- **Backups:** on demand and on a schedule, with copies in cloud storage. Bring back everything, single files, or what one player lost.
- **Access:** an authenticator app for every account, roles for all servers or single ones, and an audit log.
- **Alerts:** on phones, in browsers and in Discord.
- **Hosts:** several in one console, also behind a firewall over WireGuard.

**Not tried yet**

Automatic tests cover these, but nobody has reported using them for real. Make a backup first, and please [report](https://github.com/dustinlbarnett/craftmatrixv2/issues) what you find.

- Bringing back one player's inventory while that player is in the game
- Updating a modpack on a real modded server
- The command console, player list and player history with players on a real Bedrock server
- Bedrock and console players joining through a proxy
- Alerts on a real phone, in a real Discord channel, and for a server that really lags
- Copies of backups at a real cloud provider
- Uploads over 100 MB through the real Cloudflare
- Searching CurseForge with an approved API key
- The lower memory use of Java servers on Fabric, Forge, NeoForge, modpacks and Podman

**Good to know**

- Vanilla and Quilt servers, and BungeeCord proxies, are not supported.
- Searching CurseForge in the console needs an API key that you apply for. Without one, you download files there and upload them.
- Backups stay on the host of the server unless you add cloud storage. The copies there are not encrypted by CraftMatrix.
- CraftMatrix cannot report its own outage.
