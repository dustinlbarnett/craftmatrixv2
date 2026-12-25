# Control plane plumbing (M1)

Shared by all control plane modules, written and owned by M1.

| Package | Purpose |
| --- | --- |
| `httpapi` | Routes, roles and request checks from the OpenAPI file |
| `db` | Connection pool, migrations and transactions |
| `secrets` | AES-256-GCM for the `_enc` columns |
| `events` | The `/events` stream |

Not built yet.
