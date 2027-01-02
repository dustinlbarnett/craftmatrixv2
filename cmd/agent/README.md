# Agent program (M4)

The program that runs on each host. It connects the packages in `internal/agent/`. One binary holds everything:

| Command | Runs as | Purpose |
| --- | --- | --- |
| `install`, `uninstall` | root, by hand | Sets the host up, updates, repairs or removes it |
| `run` | user `craftmatrix`, service `craftmatrix-agent` | The agent |
| `net-helper` | root, service `craftmatrix-net` | The firewall rule, WireGuard and the start of updates, see [core](../../internal/agent/core/README.md) |
| `apply-update` | root, service `craftmatrix-update` | Installs an update from the console, and goes back to the old version if that fails |
| `enroll` | user `craftmatrix` | Reads the token from standard input |
| `volume-tool` | inside a short-lived container | Reads and writes files of a volume, see [ops](../../internal/agent/ops/README.md) |
| `remove-servers` | user `craftmatrix` | The uninstaller's part that needs the engine |

## Installer files

`installer/build.sh <version> <folder>` builds what the control plane offers under `/install/`: `install.sh`, one program for each processor type and one bundle for each. `install.sh` holds the SHA-256 of each program and runs nothing else. M8 calls this when it builds the control plane's image.

Options of `sudo sh install.sh`:

| Option | Meaning |
| --- | --- |
| `--from URL` | Where to download the agent. Not needed in an unpacked bundle |
| `--network wireguard` or `shared` | How the hosts reach each other |
| `--subnet RANGE` | The WireGuard range, or the private network that the hosts share |
| `--address IP` | This host's address in the private network. Needed on a shared network if it has several, and behind a firewall |
| `--control-plane-wireguard HOST:PORT`, `--control-plane-wireguard-key KEY` | For a host behind a firewall: where it connects to, and the control plane's public key. Needs `--from` |
| `--engine docker` or `podman` | Default: the one that is installed. On a host with neither, Docker on Ubuntu and Debian, Podman on Rocky Linux |
| `--control-plane IP,...` | Accept the agent port only from there. `any` removes the limit, which is also the default |
| `--control-plane-ca SHA256` | Whose updates to accept. Without it, the console cannot update this agent |
| `--port`, `--backend-ports` | Defaults 9443 and 25600-25699 |
| `--enroll-again` | Drop the certificate and ask for a new token |
| `--yes` | Do not ask. The token is then the first line of standard input |

To remove the agent, run `sudo craftmatrix-agent uninstall`. Worlds, backups and stored logs stay unless `--delete-data` is added.

### What it changes

- Packages from the system's own sources: `nftables`, the engine if there is none, and what rootless Podman needs.
- The user `craftmatrix`. With Podman it gets an ID range, a session without login (`loginctl enable-linger`), its Podman socket, and `Delegate=` for `user@<uid>.service`, so that memory limits work. The empty folder `/var/lib/cni` keeps Podman 4 from hiding `/var/lib` while it sets up networks. A setting for this user's Podman ends leftover processes after 10 seconds instead of 5 minutes. With Docker, the service has the group `docker`, which is as powerful as root.
- `/usr/local/bin/craftmatrix-agent`, two services in `/etc/systemd/system`, settings in `/etc/craftmatrix`, data in `/var/lib/craftmatrix`, and the WireGuard key in `/var/lib/craftmatrix-net`.
- The agent port, the WireGuard port and UDP port 7551, with which games find Bedrock servers in their network, in ufw or firewalld, if one is active. With Podman also 25565-25599 and, as TCP and UDP for Bedrock, 19132-19199 for players, and the backend range, which the agent's own rule guards. Docker opens the ports of its containers by itself.

## Tests

`go test ./cmd/agent` skips what needs a container engine. The full tests need Docker, Go, a JDK and a Velocity jar:

```
VELOCITY_JAR=... PAPER_JAR=... cmd/agent/testdata/images/build.sh
CM_TEST_SOCKET=/run/docker.sock go test ./cmd/agent                                   # every operation on Docker
CM_TEST_SOCKET=/run/user/1001/podman/podman.sock CM_TEST_ENGINE=podman CM_TEST_USER=name go test ./cmd/agent   # as root, on another user's Podman

cmd/agent/testdata/hosts/build.sh debian:13
CM_TEST_HOST_IMAGE=cm-host-debian13 CM_TEST_HOST_ENGINE=podman go test -run TestInstaller ./cmd/agent
```

`TestSpeed` measures the speed of two servers that `StubServer.java` stands in for. `CM_TEST_PAPER` takes the real Paper for one, and also makes it hang. `CM_TEST_FORGE` takes the real Forge for the other.

`StubServer.java` stands in for Minecraft in most tests. It speaks the real status and RCON protocols, and can refuse to start or stop. `TestRealForwarding` uses the real Paper and Velocity, `TestRealLobby` the real Paper with the plugins for portals and for protection, `TestRealFabric` the real Fabric with FabricProxy-Lite, and `TestRealNeoForge` the real NeoForge with Proxy Compatible Forge. `TestRealBedrock` runs Mojang's own Bedrock server with an add-on; its image is built only if `BEDROCK_ZIP` names the server's zip file.

`TestGeyser` runs the real Geyser, Floodgate and MCXboxBroadcast on a proxy, if `CM_TEST_GEYSER` names a folder with `geyser.jar`, `floodgate.jar` and `mcxboxbroadcast.jar`. `TestJavaAndBedrock` starts a proxy with them, puts the real Paper behind it, and listens for the proxy in the local network. Geyser needs the internet to start. Its proxy image needs the Java version that Velocity asks for.

`TestRealMap` lets BlueMap draw a map on the real Paper, Fabric and NeoForge, if `CM_TEST_BLUEMAP` names a folder with BlueMap as `paper.jar`, `fabric.jar` and `neoforge.jar`. What is in its folder `data` is copied to the server, because containers may not reach the internet: `.craftmatrix-map/data/minecraft-client-1.21.11.jar`, and for Paper `libraries/com/flowpowered` and `libraries/org/sonatype/oss` from a server where BlueMap ran before.

`TestInstaller` uses a container that boots systemd as its clean host, so it shares the kernel of the test machine. It cannot test WireGuard, SELinux or memory limits.

`TestWireGuard` installs the agent over SSH on a machine with its own kernel, connects a second WireGuard host in a network namespace, and restarts the machine. Use an empty virtual machine, because it changes and removes things there. Its variables are described in `wireguard_test.go`. Hosts behind a firewall are tested in `internal/hosts` with WireGuard as an ordinary program.
