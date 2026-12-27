# Control plane program (M8)

The API service. It wires together the control plane modules in `internal/`. This first version was written by M1 so that the API can run.

| Variable | Meaning |
| --- | --- |
| `CRAFTMATRIX_DATABASE_URL` | PostgreSQL 16. The schema is created and updated at the start |
| `CRAFTMATRIX_PUBLIC_URL` | Address of the console, such as `https://panel.example`. Hosts download the installer from it, and alerts in Discord link to it |
| `CRAFTMATRIX_INSTALL_URL` | Where hosts download the installer, if not at the public address. Plain HTTP is fine, because the install command has the checksum |
| `CRAFTMATRIX_DATA_DIR` | Holds `secret.key` and `ca.pem`, created at the first start. Back both up with the database. Also holds the API's own log in `logs`, and in `plugins` uploads and modpacks for a day and up to 200 MB of plugin pictures. Default `/var/lib/craftmatrix` |
| `CRAFTMATRIX_INSTALL_DIR` | The files of `downloadInstallFile`. Default `/usr/share/craftmatrix/install` |
| `CRAFTMATRIX_LISTEN` | Default `:8080` |
| `CRAFTMATRIX_TRUSTED_PROXIES` | Networks of the reverse proxy, such as `172.16.0.0/12`. Without it, every sign-in seems to come from the proxy |
| `CRAFTMATRIX_INSECURE_COOKIE` | `true` allows sign-in over plain HTTP. For development only |

Run one instance only.

## Trying it

```
mkdir -p /tmp/cm/install
for f in install.sh craftmatrix-agent-linux-{amd64,arm64} craftmatrix-install-{amd64,arm64}.tar.gz; do echo placeholder > /tmp/cm/install/$f; done
CRAFTMATRIX_DATABASE_URL=postgres://postgres:x@localhost:5432/postgres CRAFTMATRIX_PUBLIC_URL=http://localhost:8080 \
CRAFTMATRIX_DATA_DIR=/tmp/cm CRAFTMATRIX_INSTALL_DIR=/tmp/cm/install CRAFTMATRIX_INSECURE_COOKIE=true go run ./cmd/api
```

The log shows the setup token for the first admin. After adding a host with address `127.0.0.1`, start its agent with `go run ./cmd/mock-agent -token <token>`.
