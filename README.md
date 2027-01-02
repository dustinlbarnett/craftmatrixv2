# CraftMatrix

A self-hosted platform for running Minecraft servers and Velocity proxies on your own Linux hosts. A Go control plane talks to a Go agent on each host, and a React web console talks to the control plane. PostgreSQL stores the data.

## Features
1. Self-hosted design: the control plane runs on a $5 VPS or another low-end system, because it needs only 400 MB of free memory. Game servers need more, and can run on other machines.
2. Modpacks, plugins, mods and add-ons: browse Modrinth and Hangar and install from there without handling files by hand. CurseForge works the same way with an API key. Without one, you upload the files that you downloaded there.
3. Java and Bedrock players on one server: one template sets up the server, the Velocity proxy and Geyser.
4. Many servers and hosts in one console: including hosts behind a firewall.
5. Shared bans and whitelists: ban someone once and it applies on every Java server.
6. File manager in the browser: edit configs and unzip files without SFTP.
7. Backups and restores: scheduled backups, cloud copies, restoring them on a different host, and bringing back single files or what one player lost. Servers can be moved to another host, or copied.

## Install

On a Linux machine with Docker:

```
git clone https://github.com/dustinlbarnett/craftmatrixv2.git craftmatrix
cd craftmatrix
sudo ./craftmatrix install
```

This installs the newest [release](https://github.com/dustinlbarnett/craftmatrixv2/releases). The [install guide](docs/install-guide.md) explains each step, how to add game hosts, and how to fix problems.

![The Servers page of the web console, with a proxy, the servers behind it and a Bedrock server](docs/images/console.png)

### With your own Compose file

On a machine with Docker and Docker Compose 2, this runs the same control plane from finished images, without this repository. You then update and back up yourself, while `./craftmatrix` has commands for both.

**1.** Save this as `compose.yaml` in an empty folder:

```yaml
name: craftmatrix

services:
  caddy:
    image: ghcr.io/dustinlbarnett/craftmatrix-caddy:latest
    restart: unless-stopped
    depends_on:
      api: {condition: service_healthy}
    ports:
      - "80:80"
      - "443:443"
      - "443:443/udp"
    environment:
      CRAFTMATRIX_HOST: ${CRAFTMATRIX_HOST:?set it in .env}
      CRAFTMATRIX_CERTIFICATE: ${CRAFTMATRIX_CERTIFICATE:-private}
      CRAFTMATRIX_PUBLIC_URL: https://${CRAFTMATRIX_HOST}
    volumes:
      - caddy:/data

  api:
    image: ghcr.io/dustinlbarnett/craftmatrix-api:latest
    restart: unless-stopped
    depends_on:
      db: {condition: service_healthy}
    environment:
      CRAFTMATRIX_DATABASE_URL: postgres://craftmatrix:${CRAFTMATRIX_DATABASE_PASSWORD:?set it in .env}@db:5432/craftmatrix
      CRAFTMATRIX_INSTALL_URL: ${CRAFTMATRIX_INSTALL_URL:-http://${CRAFTMATRIX_HOST}}
      CRAFTMATRIX_PUBLIC_URL: https://${CRAFTMATRIX_HOST}
      # Only Caddy can reach the API, from whatever private address Docker gave it.
      CRAFTMATRIX_TRUSTED_PROXIES: 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16
    ports:
      - "51821:51821/udp" # hosts behind a firewall connect to it
    volumes:
      - data:/var/lib/craftmatrix
    read_only: true
    tmpfs: [/tmp]
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    stop_grace_period: 30s

  db:
    image: postgres:16-alpine
    command: postgres -c shared_buffers=32MB -c maintenance_work_mem=16MB -c max_parallel_workers_per_gather=0 -c jit=off
    restart: unless-stopped
    environment:
      POSTGRES_USER: craftmatrix
      POSTGRES_PASSWORD: ${CRAFTMATRIX_DATABASE_PASSWORD}
    volumes:
      - db:/var/lib/postgresql/data
    healthcheck: # start_interval would need Docker 25 or newer
      test: [CMD, pg_isready, -q, -U, craftmatrix, -h, 127.0.0.1]
      interval: 5s
      start_period: 15m # the first start is slow on a small machine
      retries: 10
    stop_grace_period: 60s

volumes:
  db:
  data:
  caddy:
```

**2.** Write the settings next to it. Replace `192.168.1.10` with the address of this machine that your browser and your game hosts can reach. The second line makes a random database password. Run it only once, because the database keeps its first password.

```sh
echo "CRAFTMATRIX_HOST=192.168.1.10" > .env
echo "CRAFTMATRIX_DATABASE_PASSWORD=$(openssl rand -hex 24)" >> .env
chmod 600 .env
```

If the address is a public domain that points to this machine, add these two lines to `.env`, with your domain in the second. You then get a certificate from Let's Encrypt, and your game hosts download the agent over HTTPS:

```
CRAFTMATRIX_CERTIFICATE=public
CRAFTMATRIX_INSTALL_URL=https://panel.example.com
```

Otherwise the machine makes its own certificate, and your browser warns about it once.

**3.** Start it and show the setup token for the first admin:

```sh
sudo docker compose up -d --wait
sudo docker compose logs api | grep setup_token
```

Open `https://` and your address, and enter the token. The install guide goes on from there with [your account](docs/install-guide.md#install-the-control-plane) and the game hosts.

To update, run `sudo docker compose pull` and then `sudo docker compose up -d --wait`. The volumes `db` and `data` belong together: `data` holds the key that opens the secrets in the database, so back up both.

## Help and security

Report bugs and ideas as an [issue](https://github.com/dustinlbarnett/craftmatrixv2/issues). Report a security problem [privately](SECURITY.md) instead. The [changelog](CHANGELOG.md) lists what is new, and what has not been tried yet.

## License

CraftMatrix is free software under the [GNU Affero General Public License, version 3](LICENSE). It comes without any warranty. Copyright 2026 Dustin Barnett.

If you change CraftMatrix and let other people use it, also over a network, you have to offer them your source code under the same license. Put its address in `web/src/features/about/AboutPage.tsx`, where the page **About CraftMatrix** links to it. The software by other people that it contains keeps its [own licenses](licenses/README.md).

Not an official Minecraft product. Not approved by or associated with Mojang or Microsoft.

## Development

The [development guide](docs/development.md) is for people who work on the code: contracts, repository layout, checks and mocks.
