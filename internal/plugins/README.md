# Plugin management (M9)

Finds plugins and mods on Hangar, Modrinth and CurseForge, checks them, downloads them and sends the list of a server or proxy to its host. Also makes new servers from modpacks, finds worlds and add-ons on CurseForge, and manages the data packs and the resource pack of a server.

Owns `plugin_sources`, `plugin_syncs`, `volume_plugins`, `volume_modpacks`, `data_packs` and `resource_packs`.

## Interface

```go
addons, err := plugins.New(plugins.Config{Pool: ..., Box: ..., Hub: ..., Runner: ..., Agents: ..., Dir: ..., UserAgent: ..., PlayerURL: ...})
addons.Settings = servers // the lifecycle module, for the resource pack
api.Handle(addons.Handlers()) // and Streams
lifecycle.Config{Mods: addons, Plugins: addons, Modpacks: addons, Addons: addons, Started: addons.Started}
inventory.Observe(addons.Observe)
go addons.Run(ctx) // deletes old files and pictures
```

`Config.Servers` is the lifecycle module, which creates the server of a modpack.

`Dir` holds uploads, modpacks and the mods for proxies for up to 24 hours, and pictures. Losing them only means an upload has to be repeated. `Dir/packs` holds the resource packs that players download, so back it up. `PlayerURL` is the address at which they do.

## Rules

| Situation | What happens |
| --- | --- |
| Plugins changed on a running server | The host keeps the new list as `staged`. The next start or restart from any cause applies it, or this one with `restart` |
| Another change while one is staged | It builds on the staged list. The host always gets the whole list, never a difference |
| The host refuses a change | The staged list from before stays |
| The server does not start with it | The host restores the old files, and the list is `failed`. The next change builds on what runs |
| Discard | The host gets the active list again |
| The host restarted by itself | Its next report shows the new revision, and the staged list becomes active |
| A backup is restored | Its list becomes the active one, with a new revision. A staged list is dropped |
| The version of a server changes | `CheckVersion` says for each plugin if it fits, has a version that does, or has none. The chosen changes are staged between the backup and the start |
| A needed plugin is missing | Refused with `missing_dependency`, but only if this change causes it |
| The file does not match the published checksum, or there is none | Refused with `download_mismatch` |
| The author does not allow the download | `manual_url` leads to the page. The Admin uploads the file |
| Bedrock players may join a proxy | `PrepareBedrock` sends the newest Geyser and Floodgate from GeyserMC. They replace the same plugins from other sources, and stay locked until it is turned off. A copy that was put there by hand is refused with `conflict`. For consoles, MCXboxBroadcast from Modrinth joins them, in the folder that Geyser loads extensions from |
| A new proxy starts with them | `PrepareNewProxy` sends the same files, and its result records them for the new volume. As for forwarding mods, the list takes effect when the deployment succeeds |
| Portals are turned on in a lobby | It is a normal change with the source `craftmatrix`. The file comes from the control plane itself (`lobby.go`), and search does not list it |
| A server is protected | `updateProtection` (`protection.go`) installs or removes [our own plugin](../../protect/README.md) as the project `protect` of the source `craftmatrix` |
| The live map is turned on | `updateMap` (`map.go`) installs BlueMap from Modrinth as the project `map` of the source `craftmatrix`, under the file name `craftmatrix-map.jar`, by which the agent knows it. It brings Fabric API along where that is missing. Only BlueMap 5.5 or newer is taken, the first that can leave out 3D models. BlueMap that somebody installed, or settings it left, are never replaced: that is refused with `conflict` |
| CurseForge is used without a key | `source_key_missing`. The console asks an Admin for the key |

**Browsing** is a search without a text. "Most downloaded" and "last updated" hold across the three sites and all pages. Each site has its own categories, see below.

**Categories** are in the package `categories`, by kind of content: every one that Hangar, Modrinth or CurseForge has, and a single entry for those that mean the same. `listProjectCategories` gives them to the console. A site without the wanted one is reported as `no_category`. The lists are part of the program, because CurseForge needs a key for its own and does not allow keeping the answer. With `CRAFTMATRIX_LIVE_SITES=1`, `TestLiveCategories` tells what Modrinth has added since, and tries the categories there and on Hangar. CurseForge only takes numbers for categories and classes, which are looked up by name each time.

**What players need** in their own game is in `players`, on every project: nothing, something optional, something required, or unknown. Modrinth tells it with `environment`, and the loaders with the tags. For the other sites it follows from the kind (`usual`), and mods from CurseForge are unknown. `players=nothing` and `players=required` narrow a search. The console uses it to keep mods that only the server needs apart from those that shut Bedrock players out. A site that cannot tell is reported as `no_players`, and `TestLivePlayers` checks that Modrinth still can.

**MCPEDL** is only linked, by kind and category (`mcpedl_url`). It has no API, and its terms forbid programs to read the site.

**Planet Minecraft** is only linked too, but by the console alone (`web/src/features/plugins/planet.ts`), because its categories are unlike those of the other sites. It has no API, and its terms forbid collecting its data.

**What no server takes from here**, such as shaders, customization and most kinds for Bedrock, can be found with `browseProjects` too. The console then leads to the page of each project.

**Without a server**, `browseProjects` searches for any software that runs plugins or mods, and any version. It is only for looking around: versions are always listed for the server that gets the project.

**Pictures** go through the control plane, so the browser never contacts the three sites. `getPluginPicture` only fetches PNG, JPEG, GIF and WebP up to 2 MB from the picture hosts of the sites. It keeps them in `Dir/pictures` for 30 days and up to 200 MB, but not those of CurseForge.

**Behind a proxy**, Fabric, Forge and NeoForge servers need a mod: FabricProxy-Lite or, for the other two, Proxy Compatible Forge, both from Modrinth with whatever they need. It is installed when the server joins and locked while it stays. When the server leaves, the mod is turned off. If no version fits, the server cannot join. A backup from before the server joined cannot be restored while it is behind the proxy, nor the other way round, because nobody could connect.

## Modpacks

A modpack becomes a new server, which can later move to another version of the same pack. The pack decides the software, the version of Minecraft and the exact version of Fabric, Forge or NeoForge, and `lifecycle.ImageFor` picks the image with the Java that this needs. Modrinth packs (`.mrpack`) and CurseForge packs (`.zip`) are read. A pack from Modrinth is kept for a day, so that it is downloaded once. One from CurseForge is deleted each time after it was read or installed, because the terms do not allow keeping it.

A **server pack** (`.zip`) that an Admin uploads is the third kind, and needs no key. It has the mods inside, so nothing is asked of any site. `findTarget` reads the loader and the versions from `variables.txt`, the settings in scripts, the names of launchers and libraries, `manifest.json` and the mods, in that order of trust. What is missing, the console asks for. All mods are installed, because the author already chose those for a server. The file is kept in `Dir` for a day.

With `kind=server`, `searchModpacks` lists the servers that people publish on Modrinth. Each links to the modpack that it runs, and that pack is what the new server is made from. Servers without mods have none and are left out. This is the only use of version 3 of the Modrinth API, which Modrinth may still change, because version 2 does not say which pack it is.

| File | What it does |
| --- | --- |
| `modpack_sources.go` | Finds packs and their versions, and what is known about each mod |
| `modpack_read.go` | Reads a pack, without trusting it |
| `modpack_upload.go` | Takes uploaded server packs, and finds out what they need |
| `modpack.go` | The other operations of the API |
| `modpack_job.go` | Downloads the mods and sends them to the host, as the step `get_files` of the `deploy` job |
| `modpack_update.go` | Moves a server to another version of its pack |

| Situation | What happens |
| --- | --- |
| The pack is for Quilt, or for Minecraft before 1.14 | Search leaves out what only exists for this loader. Such a version is listed with the reason, and cannot be chosen |
| A mod only works in the game | It is left out. The Admin can change that for each mod |
| A file is not from the site of the pack, or its checksum differs | The job fails and leaves nothing behind |
| A server pack has scripts, a loader or its installer inside | They are left out and never run. The image installs the loader |
| A server pack has no mods inside, or is the normal download of a modpack | It is refused with the reason |
| The author of a mod does not allow the download | The console links to its page, and the Admin uploads the file or leaves the mod out |
| The pack contains `server.properties`, lists of players, server programs, or worlds and settings of the game itself | They are left out, because the platform, the image or only the game uses them. From `server.properties`, a few entries that change the game are taken over (`packProperties`) |
| A download breaks off | It is tried again, and what is there already is not fetched twice |
| The server exists | No updates are offered for single mods of the pack, and its version cannot be changed alone, because the author chose them to work together. Mods can be added, turned off and removed |

**A newer version of the pack** (`modpack_update.go`) is a batch like a change of the Minecraft version: everything is downloaded while the server still runs, then it stops, is backed up, gets the mods and the files, and starts. If it does not come up, the backup is restored. `lifecycle.UpdateModpack` makes the batch. Its `sync_plugins` job waits until `PrepareUpdate` has downloaded the mods and knows their hashes.

| Situation | What happens |
| --- | --- |
| Which versions are offered | Those that came out after the installed one, for the same loader and not for an older Minecraft. An uploaded pack can only go to another upload, and nobody can check that it is the same pack |
| The version needs a newer Minecraft | The Admin has to accept that the world is upgraded. The image changes only if it needs another Java |
| A mod was left out, removed or turned off on this server | It stays so. A mod is recognized by its project, or by its file name without the version if no site knows it |
| A mod did not change | It is not downloaded again, and nobody has to upload it again |
| A mod was added to the server | It stays, and the same choices are offered as with a change of the Minecraft version. If the new version of the pack brings it, the one from the pack is used |
| A settings file was edited on the server | It stays, unless the pack changes the same file. The edited one is then kept in `before-modpack-update`. The agent decides this, see [its protocol](../../contracts/agent-protocol.md#updating-a-modpack) |
| The server is from before the host kept a list of the pack's files | The old version of the pack is read again and sent along. If that fails, every file that differs counts as edited |

## Packs

Modrinth and CurseForge have both kinds. Hangar has none.

**Data packs** (`packs.go`) are files in the `datapacks` folder of the main world. They go through the same operations of the agent as the file manager, so an older agent can do it too.

- The folder is the truth. A pack that came with a world, a modpack or the file manager is listed as well. `data_packs` only holds where a pack came from, and counts as long as name and size of the file match.
- A pack that is off has `.disabled` at the end of its name. A folder cannot be turned off.
- The game turns on new packs by itself at the next start. A running server keeps what it has loaded.
- Another version of a pack takes the place of the old one, and stays off if that was off.
- Every pack is opened before it is sent, and needs a `pack.mcmeta`. What a pack needs is shown but not enforced.

**The resource pack** (`resourcepacks.go`) is four entries of `server.properties`, kept in the settings of the server. So it waits, is applied and rolled back like any other setting.

- Players get a pack from Modrinth straight from there. Uploads and packs from CurseForge are kept in `Dir/packs` under their SHA-1, and `downloadResourcePack` serves them without a sign-in.
- Files that no server has used for 30 days are deleted.
- The game refuses packs over 50 MB before 1.15, over 100 MB before 1.18 and over 250 MB since.
- A server behind Velocity offers its own pack through the proxy.

The check before a change of the Minecraft version covers plugins and mods, not packs.

## Worlds

`worlds.go` searches the worlds of CurseForge, and downloads one for the module of imports, which does the rest. Neither Hangar nor Modrinth has worlds. A file that is no `.zip` or `.tar.gz`, or is over 4 GB, is listed with the reason. The versions that an author names are only a hint, because the world itself says which one saved it.

`addons.go` does the same with add-ons for Bedrock servers, and `installAddon` of the lifecycle module sends the file to the host. For CurseForge, Bedrock is a game of its own (78022), and add-ons are its class 4984. `addon-files` and `addon-file-downloads` keep a checked add-on for a day under its SHA-256, and a new server takes it from there (`CheckAddons`, `SendAddons`). A search takes no version, because CurseForge names those of Bedrock in several ways, such as 26.70 for 1.26.70.

## The three sites

| | Hangar | Modrinth | CurseForge |
| --- | --- | --- | --- |
| Our limit | 2 requests a second | 4 a second. Theirs is 300 a minute | 2 a second |
| Answers kept in memory | 5 minutes | 5 minutes | Never |
| Checksum | SHA-256 | SHA-512 | SHA-1 |

- All three stop for as long as a site asks with 429, `Retry-After` or `X-Ratelimit-Reset`.
- The CurseForge terms do not allow storing its data. The database and the audit log hold only ids, the file name and the checksum. Names are asked for again each time.
- The CurseForge key is encrypted in the database and only goes to CurseForge addresses.

## Links from people

`link.go` downloads an add-on from an address that an Admin gives. It must not lead into the network of the control plane, so the check is on the address that is really connected to, after each DNS lookup and each of at most five redirects: only public addresses, only `https` and only port 443. It uses no proxy, because a proxy would connect in its place. The sites of CurseForge and MCPEDL are refused, as their terms forbid programs to read them. Only the page of an add-on on CurseForge works, because its name can be looked up through the API with a key that can search. The audit log gets the host of a link and not the rest, which can hold a secret.

## Tests

`go test ./internal/plugins/` runs against real mock agents, the real lifecycle module and stand-ins for the three sites. It needs PostgreSQL 16 in `CRAFTMATRIX_TEST_DATABASE_URL`, and skips almost everything without it.

`CRAFTMATRIX_LIVE_SITES=1 go test -v -run TestLive ./internal/plugins/` asks the real Hangar and Modrinth, downloads a few files, reads two modpacks, and moves a server of the mock agent to the newest version of one. CurseForge needs a key and has not been tried for real, for any of them, for worlds or for add-ons.
