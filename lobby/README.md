# Portals in a lobby (M9)

A small plugin for Paper servers. Players walk through a portal and get to another server behind the same proxy. An operator marks the spots once, and each server takes the next free one.

`craftmatrix-lobby.jar` is in the repository, because the API contains it and should build without Java. After a change in `src/`, run `./build.sh`, which needs Java 21. It compiles against Paper 1.20.1, the oldest version that works, and runs the test. The same source always gives the same file, and CI checks that. Raise `VERSION` with each change that goes to users, so that the console offers the update.

## How it works

| File in `plugins/CraftMatrixLobby/` | Written by | What it has |
| --- | --- | --- |
| `servers.json` | The control plane, through the agent | The servers behind the proxy, and whether each is online. `internal/lifecycle/lobby.go` writes it after every change. The plugin looks once a second |
| `status.json` | The plugin | Which server has which spot, and whether the proxy answers |
| `spots.yml` | The plugin | Where the spots are, and the blocks that were there before |
| `config.yml` | An Admin | The block for the frames of new portals |

The proxy needs no plugin. Moving a player and counting players use the messages of BungeeCord, which Velocity answers while `bungee-plugin-message-channel` is true. That is its default.

| Situation | What happens |
| --- | --- |
| A server is behind the proxy and a spot is free | It gets the spot with the lowest number, and keeps it |
| A server starts, stops or cannot be reached | The name stays, and the portal closes |
| A server leaves the proxy, or is hidden in the console | Its spot is free again |
| The frame of a spot is gone, such as in a new world | The spot is forgotten, with a line in the log |
| `spots.yml` cannot be read | There are no portals, and the file is not overwritten |

`/portals add`, `remove`, `list` and `set <server>` need the permission `craftmatrix.lobby`, which operators have.

`go test ./cmd/agent -run TestRealLobby` runs it on the real Paper. See [cmd/agent/README.md](../cmd/agent/README.md).
