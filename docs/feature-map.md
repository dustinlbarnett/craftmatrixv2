# First release feature map

Each feature from phases 1 and 2 of the design, with the API operation, agent call or action, and tables that cover it. `contracts/contracts_test.go` fails if a name here does not exist, or if an API operation, agent action or table is missing from this page.

## Phase 1: Core

| Feature | API operations | Agent | Stored data |
| --- | --- | --- | --- |
| Host enrollment and private network | `createHost`, `renewEnrollmentToken`, `enrollHost`, `registerWireguardKey`, `updateHost`, `deleteHost`, `getWireguardSettings`, `updateWireguardSettings` | `beginEnrollment`, `completeEnrollment`, `requestCertificateRenewal`, `installCertificate`, `configureNetwork` | `hosts`, `wireguard_settings`, `host_enrollment_tokens`, `agent_certificates` |
| Agent installer, updates and host checks | `getInstallCommand`, `downloadInstallFile`, `updateAgent`, `getHost` | `updateAgent`, `getStatus` | `hosts` |
| Inventory | `listHosts`, `getHost`, `listInstances`, `getInstance`, `listVolumes` | `getStatus` | `hosts`, `instances`, `instance_ports`, `volumes` |
| Status and live updates | `streamEvents`, `getInstance`, `getHost` | `getStatus` | `instances`, `hosts` |
| First sign-in and local accounts | `getSetupStatus`, `createFirstAdmin`, `login`, `logout`, `getSession`, `changeOwnPassword`, `forgetTrustedDevices`, `listUsers`, `createUser`, `updateUser`, `deleteUser`, `resetUserCredentials` | None needed | `users`, `sessions`, `trusted_devices`, `login_throttles` |
| Multi-factor authentication | `verifyMfa`, `startMfaEnrollment`, `confirmMfaEnrollment` | None needed | `users`, `user_recovery_codes`, `sessions` |
| Roles for all servers or for single ones | `createUser`, `updateUser`, `listUsers`, `getSession` | None needed | `users`, `server_access` |
| Approved images and templates | `listImages`, `approveImage`, `deleteImage`, `listTemplates`, `createTemplate`, `replaceTemplate`, `archiveTemplate` | None needed | `approved_images`, `templates` |
| Template deployment | `checkPlacement`, `deployInstance` | `deploy` | `instances`, `settings_revisions`, `instance_ports`, `volumes`, `jobs`, `job_steps` |
| A server for Java and Bedrock with its own proxy, which Java games in the local network list | `checkPlacement`, `deployInstance` | `storePluginFile`, `deploy`, `configure_proxy` | `instances`, `settings_revisions`, `instance_ports`, `volumes`, `proxy_configs`, `proxy_backends`, `plugin_syncs`, `volume_plugins`, `job_batches`, `jobs`, `job_steps` |
| Import of worlds, also from the Bedrock game, and servers | `createImport`, `listImports`, `getImport`, `cancelImport`, `getUploadOffset`, `uploadChunk`, `deployImport` | `createUpload`, `getUpload`, `writeUploadChunk`, `deleteUpload`, `import` | `imports`, `instances`, `volumes`, `jobs` |
| Restart | `restartInstance` | `restart` | `jobs`, `job_steps` |
| Job progress and history | `listJobs`, `getJob` | `startOperation`, `getOperation`, `listOperations`, `acknowledgeOperation` | `jobs`, `job_steps` |
| Audit log | `listAuditEvents` | None needed | `audit_events` |

## Phase 2: Operations

| Feature | API operations | Agent | Stored data |
| --- | --- | --- | --- |
| Start, stop and force kill | `startInstance`, `stopInstance`, `killInstance` | `start`, `stop`, `kill` | `jobs`, `instances` |
| Remove a server | `removeInstance` | `remove`, `configure_proxy` | `instances`, `volumes`, `jobs`, `job_batches` |
| Delete data, with undo | `listVolumes`, `deleteVolume`, `restoreVolume` | `delete_volume` | `volumes`, `jobs` |
| Reuse retained data | `deployInstance` | `deploy` | `volumes`, `instances` |
| Back up servers and proxies, now or on a schedule, and download the file | `listBackups`, `createBackup`, `deleteBackup`, `downloadBackup`, `createSchedule` | `backup`, `readBackup`, `deleteBackup` | `backups`, `schedules`, `jobs`, `job_batches` |
| Keep copies of backups in cloud storage, such as Amazon S3 or Backblaze B2 | `listBackupStorage`, `createBackupStorage`, `replaceBackupStorage`, `deleteBackupStorage`, `copyBackup`, `createBackup`, `createSchedule` | `upload_backup`, `deleteBackup` | `backup_storage`, `backups`, `schedules`, `jobs`. The files go from the host to the storage |
| Restore a backup, also on another host | `restoreBackup` | `backup`, `restore_backup`, `getBackup`, `readBackup`, `receiveBackup`, `writeBackupChunk` | `backups`, `jobs`, `job_batches`, `volume_plugins` |
| Look into a backup, and bring back some files or what one player had | `listBackupFiles`, `listBackupPlayers`, `restoreBackupFiles` | `listBackupFiles`, `backup`, `restore_files`, `getBackup`, `readBackup`, `receiveBackup`, `writeBackupChunk` | `backups`, `jobs`, `job_batches` |
| Move a server to another host | `checkPlacement`, `moveInstance` | `stop`, `backup`, `getBackup`, `readBackup`, `receiveBackup`, `writeBackupChunk`, `deploy`, `configure_proxy`, `remove` | `instances`, `instance_ports`, `volumes`, `backups`, `jobs`, `job_batches` |
| Copy a server, to the same host or another | `checkPlacement`, `copyInstance` | `backup`, `getBackup`, `readBackup`, `receiveBackup`, `writeBackupChunk`, `deploy`, `configure_proxy` | `instances`, `instance_ports`, `settings_revisions`, `volumes`, `volume_plugins`, `volume_modpacks`, `data_packs`, `backups`, `jobs`, `job_batches` |
| Assign, move, rename, reorder and remove servers on a proxy | `getProxyConfig`, `previewProxyServers`, `assignProxyServers` | `configure_proxy`, `configure_instance` | `proxy_configs`, `proxy_backends`, `job_batches`, `jobs` |
| Let Bedrock players join through a proxy | `setProxyBedrock`, `getProxyConfig` | `storePluginFile`, `sync_plugins`, `configure_instance` | `proxy_configs`, `instance_ports`, `volume_plugins`, `job_batches`, `jobs` |
| Portals in a lobby to the other servers behind its proxy | `getLobby`, `updateLobby`, `changePlugins`, `listInstancePlugins` | `storePluginFile`, `sync_plugins`, `uploadFile`, `downloadFile` | `lobbies`, `proxy_backends`, `volume_plugins`, `jobs`. The spots are in a file of the plugin |
| Protect a server, so that only operators change its worlds | `getProtection`, `updateProtection` | `storePluginFile`, `sync_plugins` | `volume_plugins`, `jobs` |
| A live map of a Java server, with its players | `getMap`, `updateMap`, `getMapTile` | `storePluginFile`, `sync_plugins`, `readMap`, `readMapTile` | `volume_plugins`, `jobs`. The map itself is in the volume of the server |
| Bring in a Velocity proxy with every server behind it | `createImport`, `listImportFolder`, `deployImport`, `getProxyConfig`, `setProxyAddressHost` | `readImportFolder`, `createUpload`, `readForwardingSecret`, `import`, `configure_proxy`, `getStatus` | `imports`, `proxy_configs`, `proxy_backends`, `instances` |
| Direct or proxy-only access | `setInstanceExposure` | `configure_instance` | `instances`, `instance_ports` |
| Group restarts | `listGroups`, `createGroup`, `replaceGroup`, `deleteGroup`, `restartGroup`, `getBatch`, `cancelBatch` | `restart` | `groups`, `group_members`, `job_batches`, `jobs` |
| Scheduled starts, stops, restarts and commands | `listSchedules`, `createSchedule`, `replaceSchedule`, `deleteSchedule`, `listScheduleRuns` | `start`, `stop`, `restart`, `runCommand` | `schedules`, `schedule_runs`, `jobs`, `job_batches` |
| Change server settings, now or at the next restart | `getInstanceSettings`, `saveInstanceSettings`, `discardInstanceSettings`, `listSettingsRevisions` | `configure_instance` | `settings_revisions`, `jobs` |
| Whitelist, operators and bans | `listPlayers`, `changePlayers` | `readPlayers`, `manage_players` | The server's own files. `jobs` and `audit_events` record changes |
| See who is online, and kick a player | `listOnlinePlayers`, `kickPlayer` | `listOnlinePlayers`, `kickPlayer` | Asked from the running server. `audit_events` records kicks |
| Player history: who was on, when they last joined and how long they play | `listPlayerHistory`, `listPlayerVisits` | `readLogs` | `player_visits`, `player_history_reads` |
| Bans and a whitelist for all servers at once | `listSharedPlayers`, `changeSharedPlayers`, `changePlayers` | `readPlayers`, `manage_players` | `shared_players`, `shared_player_syncs`, `jobs` |
| Console for commands to a running server | `sendCommand`, `streamLogs` | `runCommand`, `followLogs` | Nothing. `audit_events` records the commands |
| Edit text files, such as settings of the server and its plugins | `listConfigFiles`, `readConfigFile`, `saveConfigFile`, `discardConfigFile` | `listConfigFiles`, `readConfigFile`, `stageConfigFile`, `discardConfigFile` | Files on the host. `audit_events` records changes |
| Browse, upload, download, unzip, move and delete files of servers and proxies | `listFiles`, `changeFiles`, `downloadFile`, `uploadFile`, `unzipFile` | `listFiles`, `changeFiles`, `downloadFile`, `uploadFile`, `unzipFile` | Files on the host. `audit_events` records changes |
| Log viewing, search and download, kept 30 days or more | `listLogSets`, `readLogLines`, `downloadLogs`, `streamLogs`, `getRetention`, `updateRetention` | `listLogSets`, `readLogs`, `downloadLogs`, `followLogs`, `updateAgentSettings` | `log_sets`, `retention_settings`. The lines stay in files on the host |
| Performance monitoring and history: CPU, RAM and disk, and the speed (TPS) of Java servers | `getHostMetrics`, `getInstanceMetrics`, `getRetention`, `updateRetention` | `readMetrics` | `metric_samples`, `retention_settings` |
| Plugin and mod management from Hangar, Modrinth and CurseForge | `listPluginSources`, `updatePluginSource`, `searchPlugins`, `browseProjects`, `listProjectCategories`, `getPluginPicture`, `listPluginVersions`, `listInstancePlugins`, `changePlugins`, `discardPluginChanges`, `uploadPluginFile` | `storePluginFile`, `listPluginFiles`, `sync_plugins` | `plugin_sources`, `plugin_syncs`, `volume_plugins`, `jobs` |
| Make a server from a modpack of Modrinth or CurseForge, or from an uploaded server pack | `searchModpacks`, `listModpackVersions`, `createModpackFile`, `getModpackFileOffset`, `uploadModpackFileChunk`, `getModpackFile`, `getModpackContents`, `deployModpack`, `uploadPluginFile` | `storePluginFile`, `storePackFiles`, `deploy` | `volume_modpacks`, `volume_plugins`, `instances`, `templates`, `approved_images`, `jobs` |
| Add-ons for Bedrock servers, also new ones, from CurseForge, a link or a file | `searchAddons`, `listAddonVersions`, `getPluginPicture`, `installAddon`, `uploadAddonFile`, `fetchAddonFile`, `deployInstance`, `listAddons`, `uploadAddon`, `updateAddon`, `removeAddon`, `turnOnBetaApis` | `storeAddonFile`, `deploy`, `listAddons`, `uploadAddon`, `updateAddon`, `removeAddon`, `turnOnBetaApis` | Files of the world on the host. `audit_events` records changes |
| Data packs from Modrinth, CurseForge or a file | `searchPlugins`, `listPluginVersions`, `listDataPacks`, `installDataPack`, `uploadDataPack`, `updateDataPack`, `removeDataPack` | `listFiles`, `changeFiles`, `uploadFile`, `readConfigFile` | `data_packs`. The packs are files of the world |
| A resource pack that the server offers to its players | `searchPlugins`, `listPluginVersions`, `getResourcePack`, `saveResourcePack`, `removeResourcePack`, `uploadResourcePack`, `downloadResourcePack` | `configure_instance`, `readConfigFile` | `resource_packs`, `settings_revisions`, `jobs`. Files that players get from here stay on the control plane |
| Alerts for updates of server software, plugins and the control plane | `listUpdates`, `checkUpdates` | `downloadFile` | None. The result of the last check stays in memory, with `instances` and `volume_plugins` as its input |
| Replace the world of a server after a backup | `createImport`, `getImport`, `replaceWorld` | `backup`, `replace_world` | `imports`, `backups`, `volumes`, `jobs`, `job_batches` |
| Worlds from CurseForge, for a new or an existing server | `searchWorlds`, `listWorldVersions`, `getPluginPicture`, `createImport`, `deployImport`, `replaceWorld` | `createUpload`, `writeUploadChunk`, `getUpload`, `import`, `replace_world` | `imports`, `instances`, `templates`, `approved_images`, `jobs` |
| Move a server to a newer version of its modpack after a backup | `listUpdates`, `listModpackUpdates`, `checkModpackUpdate`, `updateModpack`, `createModpackFile`, `uploadPluginFile` | `downloadFile`, `storePluginFile`, `storePackFiles`, `stop`, `backup`, `sync_plugins`, `configure_instance`, `restore_backup` | `volume_modpacks`, `volume_plugins`, `instances`, `backups`, `approved_images`, `jobs`, `job_batches` |
| Change the Minecraft version of a server after a backup, or go back with one | `listInstanceVersions`, `checkInstanceVersion`, `changeInstanceVersion`, `restoreBackup` | `stop`, `backup`, `sync_plugins`, `configure_instance`, `restore_backup` | `instances`, `backups`, `approved_images`, `jobs`, `job_batches`, `volume_plugins` |
| Alerts when a server or host is down, use is high, a server lags, or a backup or restart failed | `listAlerts`, `getAlertSettings`, `updateAlertSettings`, `streamEvents` | None needed | `alerts`, `alert_settings` |
| Send alerts to phones, browsers and Discord | `listAlertChannels`, `savePushDevice`, `addDiscordChannel`, `updateAlertChannel`, `deleteAlertChannel`, `testAlertChannel` | None needed | `alert_channels`, `alert_messages` |
