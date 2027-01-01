# Logs and monitoring, agent side (M10)

Keeps the output and crash reports of every server and proxy for at least 30 days, and measures CPU, RAM and disk use and the speed of Java servers. Serves `/log-sets`, `/metrics` and `/settings`. The files are in `logs` and `metrics` in the agent's state folder.

## Interface

```go
own := logstore.NewTee(handler)               // the agent's slog handler, so that its own log is kept too
o, err := observe.New(observe.Options{Socket: socket, StateDir: dir, VolumeSizeMB: ..., TPS: ..., EngineDir: ...})
core.Options{Routes: {o.Routes}}              // M4 checks each request before
ops.Options{BeforeRemove: o.BeforeRemove}     // M5 calls it before it removes a container
o.Run(ctx, hostID, own)                       // returns once everything is saved
```

It finds containers by the label `craftmatrix.instance`, and talks to the engine only to read.

## How logs are captured

- **Following:** every 2 seconds it looks for containers (Docker tells when they change, so it is asked for a list only then, or after 30 seconds), follows the running ones, and reads those that have ended to their end.
- **After an interruption** it continues where it stopped, without lost or repeated lines. The place is saved together with the lines, so this also holds after a crash of the agent.
- **Gaps:** if the engine has deleted lines before they were read, the log gets a gap. A pause because of low disk leaves no gap if the engine still has the lines afterwards.
- **Docker** delivers everything through its API. **Podman's** API leaves out lines each time its log file is full and replaced, so the agent reads that file directly. The agent must run as the user who owns the containers.
- **Podman keeps one file of 20 MB**, and Docker three. If the agent is off while a server writes more than that, the rest is lost and shows as a gap.
- **Crash reports** are read from `/data/crash-reports` when a server stops, and every 5 minutes. Older ones that came with an import are left out.
- Colors and control characters are removed. Lines over 64 KB are split.

## Measurements

One sample every 30 seconds for the host and each running container, kept for 24 hours, also across a restart of the agent. Files that the kernel can drop at any time do not count as used RAM, as in `docker stats`.

Samples of Java servers also have the speed of the game, in ticks per second. M5 measures it and hands it over through `TPS`.

Rootless Podman reports no use without cgroups v2. Such servers get no samples, and the agent logs a warning.

## Tests

`go test` uses a stand-in for the engine. To test with real ones, which need the image `busybox`:

```
CRAFTMATRIX_TEST_ENGINES=/var/run/docker.sock,/run/user/1000/podman/podman.sock go test -run RealEngine -v ./internal/agent/observe
```
