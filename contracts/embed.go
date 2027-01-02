// Package contracts embeds the M0 contracts so that code and tests can load them.
package contracts

import _ "embed"

//go:embed api.openapi.yaml
var API []byte

//go:embed agent.openapi.yaml
var Agent []byte

//go:embed db/0001_init.sql
var Schema string

//go:embed db/0002_backups.sql
var SchemaBackups string

//go:embed db/0003_backup_storage.sql
var SchemaBackupStorage string

//go:embed db/0004_agent_updates.sql
var SchemaAgentUpdates string

//go:embed db/0005_version_changes.sql
var SchemaVersionChanges string

//go:embed db/0006_shared_players.sql
var SchemaSharedPlayers string

//go:embed db/0007_alerts.sql
var SchemaAlerts string

//go:embed db/0008_trusted_devices.sql
var SchemaTrustedDevices string

//go:embed db/0009_modpacks.sql
var SchemaModpacks string

//go:embed db/0010_packs.sql
var SchemaPacks string

//go:embed db/0011_worlds.sql
var SchemaWorlds string

//go:embed db/0012_backup_modpacks.sql
var SchemaBackupModpacks string

// SchemaBedrock is migration 0013.
//
//go:embed db/0013_bedrock.sql
var SchemaBedrock string

//go:embed db/0014_bedrock_players.sql
var SchemaBedrockPlayers string

//go:embed db/0015_lobbies.sql
var SchemaLobbies string

//go:embed db/0016_server_packs.sql
var SchemaServerPacks string

//go:embed db/0017_firewalled_hosts.sql
var SchemaFirewalledHosts string

//go:embed db/0018_server_speed.sql
var SchemaServerSpeed string

//go:embed db/0019_more_schedules.sql
var SchemaMoreSchedules string

//go:embed db/0020_moves.sql
var SchemaMoves string

//go:embed db/0021_neoforge.sql
var SchemaNeoForge string

//go:embed db/0022_server_access.sql
var SchemaServerAccess string

//go:embed db/0023_lag_alerts.sql
var SchemaLagAlerts string

//go:embed db/0024_restore_parts.sql
var SchemaRestoreParts string

//go:embed db/0025_player_history.sql
var SchemaPlayerHistory string
