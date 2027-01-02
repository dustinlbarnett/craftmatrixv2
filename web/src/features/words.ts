import type { Schema } from "@/api";
import type { Tone } from "@/components";

// What the console calls things. One place, so every screen says the same.
type S = Schema;

export const instanceStates: Record<S["InstanceState"], [Tone, string]> = {
  creating: ["busy", "Creating"],
  starting: ["busy", "Starting"],
  running: ["good", "Running"],
  stopping: ["busy", "Stopping"],
  stopped: ["idle", "Stopped"],
  unhealthy: ["warn", "Not responding"],
  crashed: ["bad", "Crashed"],
  missing: ["bad", "Missing"],
  unknown: ["unknown", "Unknown"],
  removed: ["idle", "Removed"],
};

export const hostStates: Record<S["Host"]["status"], [Tone, string]> = {
  online: ["good", "Online"],
  offline: ["bad", "Offline"],
  pending: ["busy", "Waiting for agent"],
};

export const jobStates: Record<S["JobState"], [Tone, string]> = {
  waiting: ["idle", "Waiting its turn"],
  queued: ["busy", "Queued"],
  running: ["busy", "Running"],
  disconnected: ["warn", "Connection lost"],
  succeeded: ["good", "Done"],
  failed: ["bad", "Failed"],
  canceled: ["idle", "Canceled"],
  skipped: ["idle", "Skipped"],
};

/** Whether a server runs mods, and not plugins. */
export const runsMods = (i: Pick<S["Instance"], "software">) => i.software === "fabric" || i.software === "forge" || i.software === "neoforge";

export const softwareNames: Record<S["Software"], string> = { paper: "Paper", fabric: "Fabric", forge: "Forge", neoforge: "NeoForge", bedrock: "Bedrock", velocity: "Velocity" };

export const jobNames: Record<S["JobType"], string> = {
  deploy: "Deploy",
  import: "Import",
  start: "Start",
  stop: "Stop",
  restart: "Restart",
  kill: "Force kill",
  remove: "Remove",
  configure_instance: "Change settings",
  configure_proxy: "Update proxy",
  sync_plugins: "Update plugins",
  manage_players: "Change player lists",
  delete_volume: "Delete data",
  backup: "Back up",
  restore_backup: "Restore a backup",
  restore_files: "Restore a part of a backup",
  upload_backup: "Copy a backup",
  replace_world: "Replace the world",
};

/** The same, while it is happening. */
export const jobDoing: Record<S["JobType"], string> = {
  deploy: "Deploying",
  import: "Importing",
  start: "Starting",
  stop: "Stopping",
  restart: "Restarting",
  kill: "Force killing",
  remove: "Removing",
  configure_instance: "Changing settings",
  configure_proxy: "Updating proxy",
  sync_plugins: "Updating plugins",
  manage_players: "Changing player lists",
  delete_volume: "Deleting data",
  backup: "Backing up",
  restore_backup: "Restoring a backup",
  restore_files: "Restoring a part of a backup",
  upload_backup: "Copying a backup",
  replace_world: "Replacing the world",
};

const steps: Record<string, string> = {
  get_files: "Get the files",
  pull_image: "Download the image",
  create_volume: "Create storage",
  unpack: "Unpack the files",
  write_config: "Write settings",
  write_files: "Apply settings files",
  update_files: "Update the files of the modpack",
  write_plugins: "Apply plugins",
  check_files: "Check plugin files",
  create_container: "Create the container",
  remove_container: "Remove the container",
  warn_players: "Warn players",
  save_world: "Save the world",
  stop: "Stop",
  start: "Start",
  kill: "Force kill",
  health_check: "Check that it answers",
  turn_on_beta_apis: "Turn on Beta APIs and restart",
  run_commands: "Run commands",
  delete_volume: "Delete the data",
  pause_saving: "Pause saving",
  copy_files: "Copy the files",
  resume_saving: "Resume saving",
  upload: "Send it to the cloud storage",
  fetch_backup: "Download the backup from the cloud storage",
  unpack_backup: "Unpack the backup",
  restore_files: "Replace the files",
  replace_world: "Replace the world",
};

const sentence = (name: string) => {
  const words = name.replaceAll("_", " ");
  return words.charAt(0).toUpperCase() + words.slice(1);
};
/** Agents may report steps that this console does not know yet. */
export const stepName = (name: string) => steps[name] ?? sentence(name);

export const checkNames: Record<S["HostCheck"]["name"], string> = {
  linux_version: "Linux version",
  systemd: "systemd",
  disk_space: "Disk space",
  ports: "Ports",
  clock: "Clock",
  internet: "Internet access",
  engine: "Container engine",
  memory_limits: "Memory limits",
  firewall: "Firewall",
  private_network: "Private network",
};

export const software = (i: Pick<S["Instance"], "software" | "minecraft_version">) =>
  [softwareNames[i.software], i.minecraft_version].filter(Boolean).join(" ");
