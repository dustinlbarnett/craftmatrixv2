import { expect, ids, test } from "./console";

const tab = `/servers/${ids.lobby}/backups`;

test("backs up a server, restores it and deletes the backup", async ({ ui, page }) => {
  await ui.enter(tab);
  await ui.button("Back up now").click();
  await ui.field(/^Note/).fill("Before the event");
  await ui.holdJobs(true);
  await ui.button("Back up").click();
  await expect(ui.button("Back up now")).toBeDisabled();
  await ui.holdJobs(false);
  const row = ui.row(/By hand, admin Before the event Paper 1.21.4 412 MB host-a/);
  await expect(row).toBeVisible();
  const [file] = await Promise.all([page.waitForEvent("download"), row.getByRole("link", { name: "Download" }).click()]);
  expect(file.suggestedFilename()).toBe("backup.tar.gz");

  await row.getByRole("button", { name: /^Restore/ }).click();
  await expect(ui.field("Restore to")).toHaveValue(ids.lobby);
  await expect(ui.dialog("Restore this backup?")).toContainText("3 players are online");
  await ui.field("Type lobby to confirm").fill("lob");
  await ui.button("Replace the files").click();
  await expect(ui.text("Type lobby exactly as it is written here.")).toBeVisible();
  await ui.field("Type lobby to confirm").fill("lobby");
  await ui.button("Replace the files").click();
  await expect(ui.heading("Restore a backup to lobby")).toBeVisible();
  await expect(ui.text("Everything is done.")).toBeVisible();

  await ui.open(tab);
  await expect(ui.row(/Before a restore, admin Deleted in 6 days/)).toBeVisible();
  await row.getByRole("button", { name: /^Delete/ }).click();
  await ui.button("Delete for good").click();
  await expect(row).toBeHidden();
});

test("asks before a world is upgraded, and says when a restore failed", async ({ ui }) => {
  await ui.enter(tab);
  await ui.row(/Before the new spawn/).getByRole("button", { name: /^Restore/ }).click();
  await ui.field("Type lobby to confirm").fill("lobby");
  await ui.button("Replace the files").click();
  await expect(ui.check(/Upgrade the world to Minecraft 1.21.4/)).toBeFocused();
  await ui.check(/Upgrade the world to Minecraft 1.21.4/).check();
  await ui.check(/Back up lobby first/).uncheck();
  await ui.failNext("restore_backup", "config_rolled_back");
  await ui.button("Replace the files").click();
  await expect(ui.text("This did not work")).toBeVisible();
});

test("a removed server's backups stay in stored data", async ({ ui }) => {
  await ui.enter("/data");
  await expect(ui.row(/Nightly backup survival/)).toBeVisible();
  await ui.hostStatus(ids.hostB, "offline");
  await expect(ui.row(/Nightly backup survival/).getByRole("button", { name: /^Restore/ })).toBeDisabled();
});

test("schedules a backup of a group", async ({ ui }) => {
  await ui.enter("/groups", "operator");
  await ui.button("New schedule").click();
  await ui.field("Name").fill("Every night");
  await ui.choice("Back up").check();
  await ui.field("Server or group").selectOption("Group: Everything");
  await expect(ui.field("Warn players for")).toBeHidden();
  await ui.field("Backups to keep").fill("5");
  await ui.button("Save").click();
  await expect(ui.row(/Every night Group Everything .* Back up Keeps 5/)).toBeVisible();
  await ui.open(tab);
  await expect(ui.button(/^Restore/)).toHaveCount(0);
  await expect(ui.button("Back up now")).toBeEnabled();
});

test("adds cloud storage, copies backups to it and restores one on another host", async ({ ui, page }) => {
  await ui.enter("/settings");
  await ui.button("Add storage").click();
  await ui.field("Provider").selectOption("Cloudflare R2");
  await ui.field("Account ID").fill("0a1b2c");
  await ui.field("Bucket").fill("my-backups");
  await ui.field("Access key ID").fill("key");
  await ui.field("Secret access key").fill("wrong");
  await ui.field("Name").fill("Cloudflare");
  await ui.button("Check and save").click();
  await expect(ui.text(/the storage says SignatureDoesNotMatch/)).toBeVisible();
  await ui.field("Secret access key").fill("right");
  await ui.button("Check and save").click();
  await expect(ui.text("Cloudflare R2, bucket my-backups, no backups yet")).toBeVisible();

  await ui.open(tab);
  await expect(ui.text("1 backup is only on a host")).toBeVisible();
  await ui.failNext("upload_backup", "upload_failed");
  await ui.button("Back up now").click();
  await ui.field("Copy to cloud storage").selectOption("Cloudflare");
  await ui.check(/Keep it on the host too/).uncheck();
  await ui.button("Back up").click();
  const row = ui.row(/By hand, admin Paper 1.21.4 412 MB/);
  await expect(row).toContainText("Tries again in 14 minutes");
  await row.getByRole("button", { name: /to cloud storage$/ }).click();
  await expect(ui.check(/Keep it on the host too/)).not.toBeChecked();
  await ui.button("Copy").click();
  await expect(ui.row(/By hand, admin Paper 1.21.4 412 MB Cloudflare/)).toBeVisible({ timeout: 15_000 });

  await ui.hostStatus(ids.hostA, "offline");
  await page.reload();
  await expect(row.getByRole("link", { name: "Download" })).toBeVisible();
  await row.getByRole("button", { name: /^Restore/ }).click();
  await ui.field("Restore to").selectOption("survival, Paper 1.21.4");
  await expect(ui.text(/first downloads 412 MB from Cloudflare/)).toBeVisible();
  await ui.field("Type survival to confirm").fill("survival");
  await ui.button("Replace the files").click();
  await expect(ui.text("Everything is done.")).toBeVisible();

  await ui.open("/settings");
  await ui.button("Remove Cloudflare").click();
  await expect(ui.text("1 backup is nowhere else")).toBeVisible();
  await ui.button("Remove storage").click();
  await expect(ui.check("Leave these copies in the bucket")).toBeFocused();
  await ui.check("Leave these copies in the bucket").check();
  await ui.button("Remove storage").click();
  await expect(ui.text(/bucket my-backups/)).toBeHidden();
});

test("a schedule keeps its backups in cloud storage", async ({ ui }) => {
  await ui.enter("/groups", "operator");
  await ui.button("New schedule").click();
  await ui.field("Name").fill("Offsite");
  await ui.choice("Back up").check();
  await ui.field("Server or group").selectOption("lobby");
  await ui.field("Copy to cloud storage").selectOption("Backblaze");
  await ui.button("Save").click();
  await expect(ui.row(/Offsite .* Keeps 7, also in Backblaze/)).toBeVisible();
});
