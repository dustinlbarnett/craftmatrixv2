# Updates (M11)

Finds out which servers, plugins, agents and which control plane are out of date, and answers the version questions of M3.

Owns no tables. What it found is kept in memory and is there again about half a minute after a start.

## Interface

```go
news := updates.New(updates.Config{Pool: ..., Hub: ..., Agents: ..., Plugins: addons, Version: ..., UserAgent: ...})
api.Handle(news.Handlers())
lifecycle.Config{Versions: news}
go news.Run(ctx)
```

## Rules

| Situation | What happens |
| --- | --- |
| Nothing happens | Everything is checked every 6 hours, and with **Check now** |
| A server started or its plugins changed | Only this server is checked again |
| Which build is installed | It is in a file that the image writes into the server's directory, such as `.papermc-manifest.json`. The host is asked for it, so any agent can answer |
| A build is newer for the same version of Minecraft | The next start or restart installs it, because the image always does that. There is no separate update job |
| A server was made from a modpack | Neither a build nor a version is reported, because the pack fixes both. A newer version of the pack is, if it can run on this server. Test versions only count if the server has one. An uploaded pack has no site to ask |
| A version of Minecraft only has test builds | It can be chosen, but is never reported as an update |
| A version of Minecraft only has test builds of NeoForge | It is not offered, because the image only installs finished builds |
| A Bedrock server | Only its version is compared. Mojang offers one version at a time, and there are no builds |
| A site or host does not answer | What was known stays, and the page names the site. A failed check never looks like "up to date" |
| The control plane | The version in the label of the newest published image is compared. Builds without a version are never reported |

Changing the version itself belongs to M3, in `internal/lifecycle/versions.go`, and that of a modpack to M9, in `internal/plugins/modpack_update.go`.

## What is asked

| Site | For |
| --- | --- |
| `fill.papermc.io` | Paper and Velocity |
| `meta.fabricmc.net` | Fabric |
| `files.minecraftforge.net` | Forge |
| `maven.neoforged.net` | NeoForge |
| `piston-meta.mojang.com` | The Java version that a version of Minecraft needs |
| `net-secondary.web.minecraft-services.net` | The newest version of Bedrock servers |
| `ghcr.io`, which redirects to `pkg-containers.githubusercontent.com` | The version of CraftMatrix |

Answers are kept for 10 minutes. The sites learn nothing about the servers except which versions are asked for.

## Tests

`go test ./internal/updates/` uses stand-ins for the sites and mock agents. It needs PostgreSQL 16 in `CRAFTMATRIX_TEST_DATABASE_URL`.

`CRAFTMATRIX_LIVE_SITES=1 go test -v -run TestLive ./internal/updates/` asks the real sites.
