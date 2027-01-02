# Packaging and integration (M8)

How the control plane is built, installed and tested as a whole. The [install guide](../docs/install-guide.md) is for the people who run it.

| Path | Purpose |
| --- | --- |
| [`../craftmatrix`](../craftmatrix) | Installs, updates, backs up, restores and removes the control plane |
| `compose.yaml` | The three containers: `caddy`, `api` and `db` |
| `Dockerfile` | Builds the images `craftmatrix-caddy` and `craftmatrix-api` from this repository |
| `Caddyfile` | HTTPS, the console's files, and `/api` |
| `VERSION` | The next release. Between releases, the version is this plus `-dev.` and the number of commits |
| `release-notes.sh` | Prints what [`../CHANGELOG.md`](../CHANGELOG.md) says about a version |
| `certs/` | Your own certificate, if you use one |
| `test/` | The end-to-end test |

## How it fits together

- **Console.** The design has a container of its own for the console. Its files are in Caddy's image instead, because they need no program. `docs/install-guide.md` becomes `/guide.html`, and `licenses/` becomes part of `/licenses.html`.
- **Agent.** The API's image contains the result of `cmd/agent/installer/build.sh`, so a control plane always offers the agent of its own version. Hosts download it from `/api/v1/install/`. Nothing is fetched from another place.
- **Private certificates.** Hosts do not trust a certificate that the control plane made itself. Their install command therefore uses plain HTTP on port 80, where Caddy serves only `/api/v1/install/` and sends everything else to HTTPS. The command holds the checksum of `install.sh`, which holds the checksum of the agent.
- **Visitor addresses.** Caddy tells the API the address of each visitor in `X-Forwarded-For`, and drops what the visitor sent there. It believes the header `CF-Connecting-IP` only from [Cloudflare's addresses](https://www.cloudflare.com/ips/), which are listed in `Caddyfile`. If Cloudflare adds a range, add it there. Until then, visitors through that range appear with Cloudflare's address. `test/cloudflare.sh` checks this without Cloudflare.
- **Keys.** `secret.key` and `ca.pem` are in the volume `data`. A backup contains them, the database, `.env` and Caddy's certificates.
- **WireGuard.** The API itself listens on UDP port 51821 for hosts behind a firewall. Compose publishes the port without Caddy. It needs no kernel module and no rights, and does not answer strangers.
- **Images.** For each commit on `main` that passes all tests, the pipeline publishes `craftmatrix-api` and `craftmatrix-caddy` for x86-64 and ARM64 at `ghcr.io/dustinlbarnett`, tagged with the commit and as `edge`. A release also gets its version and `latest`. `./craftmatrix` downloads the images of exactly the commit in its folder. If there are none, if tracked files were changed, or with `--build`, it builds them.
- **Database.** `deploy/.new-database` exists until a new database is ready for the first time. If its creation was interrupted, the next start sees that and creates it again. Nothing can be lost, because the API only starts afterwards.
- **Another registry.** `CRAFTMATRIX_IMAGES` replaces `ghcr.io/dustinlbarnett`, for a copy of this repository or a test.

## Make a release

A new installation uses the newest release, and `./craftmatrix update` goes from one release to the next. An installation with `--main`, or from before the first release, follows `main` instead. The **Updates** page compares a release with `latest`, and a version from `main` with `edge`.

1. Check that `deploy/VERSION` has the version and that `CHANGELOG.md` has a section for it. Merge that to `main`.
2. On GitHub, open **Actions** > **CI** > **Run workflow**, keep the branch `main`, and enter the version.
3. The pipeline runs all tests, publishes the images, tries them, and then makes the tag and the release on GitHub. This takes about half an hour. If something fails, there is no release, and it can be started again.
4. Put the next version in `deploy/VERSION`. Otherwise, installations that follow `main` do not see that there is something newer.

`test/release.sh` checks which version `./craftmatrix` chooses. It needs only Git.

## End-to-end test

```
sudo deploy/test/run.sh
```

It installs the control plane with `./craftmatrix install`, starts two clean Ubuntu hosts as containers with systemd, and then follows the guide in a real browser: first admin, one install command for a host with Docker and one with rootless Podman, a proxy with a server on each host, restart, settings, logs, a host restart, backup and restore, and removal. The steps are in `web/e2e-live/`.

It needs Docker, Node.js, `npm ci` in `web/`, and the ports 80, 443, 19443 and 29443. `CM_TEST_HTTP_PORT` and `CM_TEST_HTTPS_PORT` replace the first two. It refuses to run in a folder with an installed control plane, and removes everything it made.

`test/readme.sh` takes the Compose file and the commands out of the main README and runs exactly those. It uses the images on the machine, or downloads them.

The hosts share the kernel of the test machine. So this does not test WireGuard, SELinux or a public certificate.
