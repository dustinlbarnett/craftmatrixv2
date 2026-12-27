# Plugin management (M9)

Finds plugins and mods on Hangar, Modrinth and CurseForge, checks them, downloads them and sends the list of a server or proxy to its host. Also makes new servers from modpacks.

Owns `plugin_sources`, `plugin_syncs`, `volume_plugins` and `volume_modpacks`.

## Interface

```go
addons, err := plugins.New(plugins.Config{Pool: ..., Box: ..., Hub: ..., Runner: ..., Agents: ..., Dir: ..., UserAgent: ...})
api.Handle(addons.Handlers()) // and Streams
lifecycle.Config{Mods: addons, Plugins: addons, Modpacks: addons, Started: addons.Started}
inventory.Observe(addons.Observe)
go addons.Run(ctx) // deletes old files and pictures
```

`Config.Servers` is the lifecycle module, which creates the server of a modpack.

`Dir` holds uploads, modpacks and the mods for proxies for up to 24 hours, and pictures. Losing it only means an upload has to be repeated.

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
| CurseForge is used without a key | `source_key_missing`. The console asks an Admin for the key |

**Browsing** is a search without a text. "Most downloaded" and "last updated" hold across the three sites and all pages. Each site has its own categories, so ours stand for the closest one of each. A site without any is reported as `no_category`. CurseForge only takes numbers for them, which are asked for each time.

**Pictures** go through the control plane, so the browser never contacts the three sites. `getPluginPicture` only fetches PNG, JPEG, GIF and WebP up to 2 MB from the picture hosts of the sites. It keeps them in `Dir/pictures` for 30 days and up to 200 MB, but not those of CurseForge.

**Behind a proxy**, Fabric and Forge servers need a mod: FabricProxy-Lite or Proxy Compatible Forge, both from Modrinth with whatever they need. It is installed when the server joins and locked while it stays. When the server leaves, the mod is turned off. If no version fits, the server cannot join. A backup from before the server joined cannot be restored while it is behind the proxy, nor the other way round, because nobody could connect.

## Modpacks

A modpack always becomes a new server. The pack decides the software, the version of Minecraft and the exact version of Fabric or Forge, and `lifecycle.ImageFor` picks the image with the Java that this needs. Modrinth packs (`.mrpack`) and CurseForge packs (`.zip`) are read.

| File | What it does |
| --- | --- |
| `modpack_sources.go` | Finds packs and their versions, and what is known about each mod |
| `modpack_read.go` | Reads a pack, without trusting it |
| `modpack.go` | The four operations of the API |
| `modpack_job.go` | Downloads the mods and sends them to the host, as the step `get_files` of the `deploy` job |

| Situation | What happens |
| --- | --- |
| The pack is for NeoForge or Quilt, or for Minecraft before 1.14 | Search leaves out what only exists for these loaders. Such a version is listed with the reason, and cannot be chosen |
| A mod only works in the game | It is left out. The Admin can change that for each mod |
| A file is not from the site of the pack, or its checksum differs | The job fails and leaves nothing behind |
| The author of a mod does not allow the download | The console links to its page, and the Admin uploads the file or leaves the mod out |
| The pack contains `server.properties`, lists of players, server programs, or worlds and settings of the game itself | They are left out, because the platform, the image or only the game uses them. From `server.properties`, a few entries that change the game are taken over (`packProperties`) |
| A download breaks off | It is tried again, and what is there already is not fetched twice |
| The server exists | No updates are offered for mods of the pack, and its version cannot be changed, because the author chose them to work together. Mods can be added, turned off and removed |

Changing a server to a newer version of its pack is not built.

## The three sites

| | Hangar | Modrinth | CurseForge |
| --- | --- | --- | --- |
| Our limit | 2 requests a second | 4 a second. Theirs is 300 a minute | 2 a second |
| Answers kept in memory | 5 minutes | 5 minutes | Never |
| Checksum | SHA-256 | SHA-512 | SHA-1 |

- All three stop for as long as a site asks with 429, `Retry-After` or `X-Ratelimit-Reset`.
- The CurseForge terms do not allow storing its data. The database and the audit log hold only ids, the file name and the checksum. Names are asked for again each time.
- The CurseForge key is encrypted in the database and only goes to CurseForge addresses.

## Tests

`go test ./internal/plugins/` runs against real mock agents, the real lifecycle module and stand-ins for the three sites. It needs PostgreSQL 16 in `CRAFTMATRIX_TEST_DATABASE_URL`, and skips almost everything without it.

`CRAFTMATRIX_LIVE_SITES=1 go test -v -run TestLive ./internal/plugins/` asks the real Hangar and Modrinth, downloads a few files and reads two modpacks. CurseForge needs a key and has not been tried for real.
