import { jobNames } from "../words";

/** What the audit log calls each API operation. */
export const actions: Record<string, string> = {
  createFirstAdmin: "Create first admin", login: "Sign in", logout: "Sign out", changeOwnPassword: "Change own password",
  confirmMfaEnrollment: "Set up sign-in codes", forgetTrustedDevices: "Forget trusted devices", createUser: "Create user", updateUser: "Change user", deleteUser: "Delete user", resetUserCredentials: "Reset sign-in",
  createHost: "Add host", updateHost: "Change host", deleteHost: "Remove host", renewEnrollmentToken: "Create host token", enrollHost: "Connect host", updateAgent: "Update agent", updateWireguardSettings: "Change private network",
  approveImage: "Approve image", deleteImage: "Remove image", createTemplate: "Create template", replaceTemplate: "Change template", archiveTemplate: "Remove template",
  deployInstance: "Deploy server", deployModpack: "Deploy modpack", copyInstance: "Copy server", moveInstance: "Move server", removeInstance: "Remove server", startInstance: "Start server", stopInstance: "Stop server", restartInstance: "Restart server", killInstance: "Force kill server", sendCommand: "Send command",
  setInstanceExposure: "Change how players join", saveInstanceSettings: "Save settings", discardInstanceSettings: "Drop waiting settings", changePlayers: "Change player lists", kickPlayer: "Kick player", changeSharedPlayers: "Change bans or whitelist for all servers",
  saveConfigFile: "Save settings file", discardConfigFile: "Drop settings file", changeFiles: "Change files", uploadFile: "Upload file", unzipFile: "Unzip file", deleteVolume: "Delete data", restoreVolume: "Keep data",
  createBackup: "Back up", deleteBackup: "Delete backup", downloadBackup: "Download backup", restoreBackup: "Restore backup", restoreBackupFiles: "Restore part of backup", copyBackup: "Copy backup",
  createBackupStorage: "Add cloud storage", replaceBackupStorage: "Change cloud storage", deleteBackupStorage: "Remove cloud storage",
  assignProxyServers: "Change servers behind proxy", setProxyBedrock: "Change access for Bedrock players", updateLobby: "Choose portals of lobby", updateMap: "Turn map on or off", updateProtection: "Protect server or end that", setProxyAddressHost: "Match address to host",
  createGroup: "Create group", replaceGroup: "Change group", deleteGroup: "Delete group", restartGroup: "Restart group", startGroup: "Start group", stopGroup: "Stop group",
  createSchedule: "Create schedule", replaceSchedule: "Change schedule", deleteSchedule: "Delete schedule", cancelBatch: "Cancel the rest",
  changeInstanceVersion: "Change Minecraft version", updateModpack: "Update modpack",
  createImport: "Start import", cancelImport: "Cancel import", deployImport: "Import server", replaceWorld: "Replace world",
  updatePluginSource: "Change plugin source", changePlugins: "Change plugins", discardPluginChanges: "Drop plugin changes", uploadPluginFile: "Upload plugin",
  installDataPack: "Add data pack", uploadDataPack: "Upload data pack", updateDataPack: "Turn data pack on or off", removeDataPack: "Remove data pack",
  saveResourcePack: "Change resource pack", removeResourcePack: "Remove resource pack", uploadResourcePack: "Upload resource pack",
  downloadLogs: "Download logs", updateRetention: "Change how long data is kept",
  updateAlertSettings: "Change alert limits", savePushDevice: "Turn on alerts on a device", addDiscordChannel: "Add Discord channel", updateAlertChannel: "Change alert channel", deleteAlertChannel: "Remove alert channel",
};

/** Jobs report their end as `job.` and the type. Unknown names are shown as they are. */
export function actionName(action: string): string {
  if (action.startsWith("job.")) return `${jobNames[action.slice(4) as keyof typeof jobNames] ?? action.slice(4)}, finished`;
  return actions[action] ?? action;
}
