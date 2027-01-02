import { expect, ids, test } from "./console";

const lobby = `/servers/${ids.lobby}`;

test("stops, starts and kills a server with live progress", async ({ ui, page }) => {
  await ui.enter("/servers");
  await expect(ui.row(/^lobby .*Paper 1.21.4 .*Running/)).toBeVisible();
  await ui.button("Stop lobby").click();
  await expect(ui.text(/3 players are online and will be disconnected/)).toBeVisible();
  await ui.field("Message (optional)").fill("Back in five minutes");
  await ui.button("Stop").click();
  await expect(ui.row(/^lobby .*Paper 1.21.4 .*Stopped/)).toBeVisible();
  await ui.button("Start lobby").click();
  await expect(ui.row(/^lobby .*Paper 1.21.4 .*Running/)).toBeVisible();

  await ui.link("lobby").click();
  await ui.holdJobs(true); // on a slow machine, the restart would be over before the page shows it
  await ui.button("Restart").click();
  await ui.dialog("Restart lobby?").getByRole("button", { name: "Restart" }).click();
  await expect(page.getByRole("list", { name: "Steps" })).toContainText("Save the world");
  await ui.holdJobs(false);
  await expect(ui.button("Restart")).toBeEnabled();

  await ui.menu("More actions for lobby", "Force kill");
  const kill = ui.dialog("Force kill lobby?");
  await kill.getByRole("button", { name: "Force kill" }).click();
  await expect(kill.getByRole("checkbox")).toBeFocused();
  await kill.getByRole("checkbox").check();
  await kill.getByRole("button", { name: "Force kill" }).click();
  await expect(ui.button("Start")).toBeVisible();
});

test("explains a stop that failed", async ({ ui, page }) => {
  await ui.enter(lobby);
  await ui.failNext("stop", "stop_timeout");
  await ui.button("Stop").click();
  await ui.dialog("Stop lobby?").getByRole("button", { name: "Stop" }).click();
  await expect(ui.text("Stop failed")).toBeVisible();
  await ui.link("See what happened").click();
  await expect(ui.heading("Stop lobby")).toBeVisible();
  await expect(page.getByRole("log", { name: "Last log lines" })).toContainText("Simulated failure");
});

test("says so when a host is offline", async ({ ui, page }) => {
  const live = page.waitForResponse("**/api/v1/events"); // a change before that would go unseen
  await ui.enter(lobby);
  await live;
  await expect(ui.button("Restart")).toBeEnabled();
  await ui.hostStatus(ids.hostA, "offline");
  await expect(ui.text(/host-a.*offline|does not answer/i).first()).toBeVisible();
});

test("removes a server, keeps its data and deploys it again", async ({ ui }) => {
  await ui.enter(`/servers/${ids.survival}`);
  await ui.menu("More actions for survival", "Remove server");
  const remove = ui.button("Remove server");
  await ui.field("Type survival to confirm").fill("survival");
  await remove.click();
  await expect(ui.check(/Also restart main-proxy/)).toBeFocused();
  await ui.check(/Also restart main-proxy/).check();
  await remove.click();
  await expect(ui.heading("Servers")).toBeVisible();
  await expect(ui.row(/^survival/)).toBeHidden();

  await ui.link("Backups and data").click();
  await ui.row(/^survival Kept/).getByRole("link", { name: "Deploy again" }).click();
  await expect(ui.field("Name")).toHaveValue("survival");
  await ui.button("Continue").click();
  await expect(ui.choice(/host-b/)).toBeChecked();
  await expect(ui.choice(/host-a/)).toBeHidden();
  await ui.check(/Restart main-proxy when the server is ready/).check();
  await ui.button("Continue").click();
  await ui.button("Continue").click();
  await ui.check(/Minecraft EULA/).check();
  await ui.button("Deploy").click();
  await expect(ui.text("Everything is done.")).toBeVisible();
  await ui.open("/servers");
  await ui.link("survival").click();
  await expect(ui.heading("survival")).toBeVisible();
  await expect(ui.button("Restart")).toBeEnabled();
});

test("deletes stored data only after a waiting time or a second confirmation", async ({ ui }) => {
  await ui.enter(`/servers/${ids.survival}`);
  await ui.menu("More actions for survival", "Remove server");
  await ui.field("Type survival to confirm").fill("survival");
  await ui.check(/Also restart main-proxy/).check();
  await ui.button("Remove server").click();
  await expect(ui.row(/^survival/)).toBeHidden();
  await ui.link("Backups and data").click();

  await ui.button("Delete survival").click();
  await ui.field("Type survival to confirm").fill("survival");
  await ui.button("Delete in 7 days").click();
  await expect(ui.row(/^survival Deleted in/)).toBeVisible();
  await ui.button("Keep survival").click();
  await expect(ui.row(/^survival Kept/)).toBeVisible();

  await ui.button("Delete survival").click();
  await ui.field("Type survival to confirm").fill("survival");
  await ui.button("Delete in 7 days").click();
  await ui.button("Delete survival now").click();
  await ui.field("Type survival to confirm").fill("survival");
  await ui.button("Delete for good").click();
  await expect(ui.check(/cannot be undone/)).toBeFocused();
  await ui.check(/cannot be undone/).check();
  await ui.button("Delete for good").click();
  await expect(ui.row(/^survival/)).toBeHidden();
});

test("edits settings, now or at the next restart", async ({ ui, page }) => {
  await ui.enter(`${lobby}/settings`);
  await ui.field("Difficulty").selectOption("Hard");
  await expect(page.getByRole("list", { name: "Changes" })).toContainText("not set to hard");
  await ui.button("Save for next restart").click();
  await expect(ui.text("A change is waiting for the next restart")).toBeVisible();
  await ui.button("Drop it").click();
  await expect(ui.text("A change is waiting for the next restart")).toBeHidden();

  await ui.field("Entry").fill("online-mode");
  await expect(ui.text("The platform sets this itself.")).toBeVisible();
  await ui.field("Entry").fill("spawn-protection");
  await ui.field("Value").fill("0");
  await ui.button("Add entry").click();
  await ui.button("Save and restart now").click();
  await ui.dialog(/Restart lobby/).getByRole("button", { name: "Restart" }).click();
  await expect(ui.button("Restart")).toBeEnabled();
  await expect(ui.text("spawn-protection=0")).toBeVisible();
  await ui.button("Earlier settings").click();
  await expect(ui.row(/In use admin.*spawn-protection/)).toBeVisible();
});

test("keeps unsaved changes while the person looks at other tabs", async ({ ui, page }) => {
  const tab = (name: string) => page.getByRole("navigation", { name: "Sections" }).getByRole("link", { name }).click();
  await ui.enter(`${lobby}/settings`);
  await ui.field("Memory").fill("5120");
  await tab("Customizations");
  await expect(ui.link("Add plugins")).toBeVisible();
  await tab("Settings");
  await expect(ui.field("Memory")).toHaveValue("5120");
  await ui.button("Save for next restart").click();
  await expect(ui.text("A change is waiting for the next restart")).toBeVisible();
  await expect(ui.text("Not saved yet")).toBeHidden();
  await tab("Customizations");
  await tab("Settings");
  await expect(ui.text("Your unsaved changes were dropped")).toBeHidden();
});

test("drops unsaved changes to old settings, and says so", async ({ ui, page }) => {
  const csrf = await ui.enter(`${lobby}/settings`);
  await ui.field("Memory").fill("5120");
  await page.getByRole("navigation", { name: "Sections" }).getByRole("link", { name: "Overview" }).click();
  const at = `/api/v1/instances/${ids.lobby}/settings`;
  const view = await (await page.request.get(at)).json();
  const saved = await page.request.put(at, { data: { based_on: view.latest, config: { ...view.active.config, memory_mb: 3072 }, restart: false }, headers: { "X-CSRF-Token": csrf } });
  expect(saved.ok()).toBe(true);
  await expect(async () => {
    await page.getByRole("navigation", { name: "Sections" }).getByRole("link", { name: "Overview" }).click();
    await page.getByRole("navigation", { name: "Sections" }).getByRole("link", { name: "Settings" }).click();
    await expect(ui.text("Your unsaved changes were dropped")).toBeVisible({ timeout: 1_000 });
  }).toPass();
  await expect(ui.field("Memory")).toHaveValue("3072");
});

test("tells about a failure on any page until it is dismissed", async ({ ui, page }) => {
  await ui.enter("/servers");
  await ui.failNext("restart", "stop_timeout");
  await ui.button("Restart lobby").click();
  await ui.dialog("Restart lobby?").getByRole("button", { name: "Restart" }).click();
  await expect(ui.text("lobby: Restart failed")).toBeVisible();
  await ui.row(/^lobby/).getByRole("link", { name: "Restart failed" }).click();
  const notice = page.getByRole("main").getByRole("alert").filter({ hasText: "Restart failed" });
  await expect(notice).toBeVisible();

  // The platform changes the player lists by itself, which does not make up for it.
  await ui.link("Players").click();
  const bans = page.getByRole("region", { name: "Bans" });
  await bans.getByLabel("Player name").fill("Griefer");
  await bans.getByRole("button", { name: "Ban on this server" }).click();
  await expect(bans.getByRole("listitem")).toContainText("Griefer");
  await ui.link("Overview").click();
  await expect(page.getByRole("list", { name: "Recent activity" })).toContainText("Change player lists");
  await expect(notice).toBeVisible();
  await notice.getByRole("button", { name: "Dismiss" }).click();
  await expect(notice).toBeHidden();
  await ui.link("Servers").first().click();
  await expect(ui.row(/^lobby/)).toBeVisible();
  await expect(ui.row(/^lobby/).getByRole("link", { name: "Restart failed" })).toBeHidden();
});

test("scrolls to the open tab on a phone", async ({ ui, page }) => {
  await page.setViewportSize({ width: 390, height: 700 });
  await ui.enter(`${lobby}/backups`);
  await expect(page.getByRole("navigation", { name: "Sections" }).getByRole("link", { name: "Backups" })).toBeInViewport({ ratio: 0.99 });
});

test("shows a settings change that was rolled back", async ({ ui }) => {
  await ui.enter(`${lobby}/settings`);
  await ui.field("Memory").fill("5120");
  await ui.failNext("configure_instance", "config_rolled_back");
  await ui.button("Save and restart now").click();
  await ui.dialog(/Restart lobby/).getByRole("button", { name: "Restart" }).click();
  await expect(ui.text("The last change did not work, so the settings before it are back")).toBeVisible();
  await expect(ui.field("Memory")).toHaveValue("4096");
  await ui.button("Edit that change").click();
  await expect(ui.field("Memory")).toHaveValue("5120");
});

test("leaves out what a proxy does not have", async ({ ui }) => {
  await ui.enter(`/servers/${ids.proxy}/settings`);
  await expect(ui.heading("Settings")).toBeVisible();
  await expect(ui.tab("Servers")).toBeVisible();
  await expect(ui.link("Players")).toBeHidden();
  await expect(ui.heading("How players join")).toBeHidden();
});

test("changes the player lists", async ({ ui, page }) => {
  await ui.enter(`${lobby}/players`);
  const bans = page.getByRole("region", { name: "Bans" });
  await bans.getByLabel("Player name").fill("Griefer");
  await bans.getByLabel("Reason").fill("Broke the bridge");
  await bans.getByRole("button", { name: "Ban on this server" }).click();
  await expect(bans.getByRole("listitem")).toContainText("Broke the bridge");
  await ui.button("Remove Alex from operators").click();
  await expect(page.getByRole("region", { name: "Operators" })).toContainText("Nobody");
});

test("edits a settings file", async ({ ui }) => {
  await ui.enter(`${lobby}/files`);
  await ui.button("Settings files").click();
  await expect(ui.link("server.properties")).toBeHidden();
  await ui.link("bukkit.yml").click();
  await ui.field("Text of bukkit.yml").fill("settings:\n  allow-end: false\n");
  await ui.button("Save for next restart").click();
  await expect(ui.text("A saved text is waiting for the next restart")).toBeVisible();
  await ui.button("In use").click();
  await expect(ui.field("Text of bukkit.yml")).not.toContainText("allow-end: false");
  await ui.button("Drop it").click();
  await expect(ui.text("A saved text is waiting for the next restart")).toBeHidden();
});

test("follows, searches and downloads a log", async ({ ui, page }) => {
  await ui.enter(`${lobby}/logs`, "operator");
  const log = page.getByRole("log", { name: "Log of lobby" });
  await expect(log).toContainText("Server thread/INFO");
  const last = () => log.locator("> div").last().textContent();
  const before = await last();
  await expect.poll(last).not.toBe(before);
  const download = page.waitForEvent("download");
  await ui.link("Download").click();
  await download;
  await ui.field("Find text").fill("joined");
  await ui.button("Search").click();
  await expect(log.locator("mark").first()).toHaveText("joined");
  await expect(log).not.toContainText("Saved the game");
  await ui.button("Clear").click();
  await expect(log).toContainText("Saved the game");
});

test("sends commands to a server", async ({ ui, page }) => {
  await ui.enter(lobby);
  await ui.link("Console").click();
  const log = page.getByRole("log", { name: "Log of lobby" });
  await ui.field("Find text").fill("joined");
  await ui.button("Search").click();
  await expect(log).not.toContainText("Saved the game");
  const command = ui.field("Command");
  await command.fill("/list");
  await command.press("Enter");
  await expect(log).toContainText("There are 1 of a max of 20 players online");
  await expect(log).toContainText("Saved the game"); // the search is over, so the answer can be seen
  await expect(command).toHaveValue("");
  await command.fill("stop");
  await ui.button("Send").click();
  await expect(log).toContainText("Use the Stop button");
  await command.press("ArrowUp");
  await command.press("ArrowUp");
  await expect(command).toHaveValue("/list");
  await command.press("ArrowDown");
  await expect(command).toHaveValue("stop");
  await ui.open("/audit");
  await expect(ui.row(/^Send command/).first()).toContainText("list");
  await ui.open(`/servers/${ids.proxy}/logs`);
  await expect(page.getByRole("log")).toBeVisible();
  await expect(command).toBeHidden();
});

test("offers the console only to admins", async ({ ui, page }) => {
  await ui.enter(`${lobby}/logs`, "operator");
  await expect(page.getByRole("log")).toBeVisible();
  await expect(ui.field("Command")).toBeHidden();
  await expect(ui.link("Console")).toBeHidden();
});

test("takes no commands while the server is off", async ({ ui }) => {
  await ui.enter(`${lobby}/logs`);
  await expect(ui.field("Command")).toBeEnabled();
  await ui.button("Stop").click();
  await ui.dialog("Stop lobby?").getByRole("button", { name: "Stop" }).click();
  await expect(ui.field("Command")).toBeDisabled();
  await expect(ui.text("only while it is running")).toBeVisible();
});

test("reads every kind of log", async ({ ui, page }) => {
  await ui.enter("/logs", "operator");
  await expect(ui.row(/^lobby/)).toBeVisible();
  await ui.link("Agent on host-a").click();
  await expect(page.getByRole("log", { name: "Log of Agent on host-a" })).toBeVisible();
});

test("charts performance over time", async ({ ui, page }) => {
  await ui.enter(`${lobby}/performance`, "viewer");
  const cpu = page.getByRole("img", { name: /^CPU over time/ });
  await cpu.focus();
  await page.keyboard.press("ArrowLeft");
  await expect(page.getByRole("figure", { name: "CPU" })).toContainText(/Peak/);
  await ui.button("30 days").click();
  await expect(ui.button("30 days")).toHaveAttribute("aria-pressed", "true");
  await ui.button("Show Memory as a table").click();
  await expect(page.getByRole("region", { name: "Memory table" })).toContainText("GB");
  await ui.button("Show Game speed (TPS) as a table").click();
  await expect(page.getByRole("region", { name: "Game speed (TPS) table" })).toContainText("Lowest");
  await expect(page.getByRole("figure", { name: "Game speed (TPS)" })).toContainText("full speed 20");
  await ui.open(`/hosts/${ids.hostA}/performance`);
  await expect(page.getByRole("img", { name: /^Disk over time/ })).toBeVisible();
  await expect(page.getByRole("figure", { name: "Game speed (TPS)" })).toHaveCount(0);
});

test("notices a job that ends while the page is still connecting", async ({ ui, page }) => {
  await ui.enter(lobby);
  await ui.holdJobs(true);
  await ui.button("Restart").click();
  await ui.dialog("Restart lobby?").getByRole("button", { name: "Restart" }).click();
  await expect(ui.button("Restart")).toBeDisabled();

  // The page loads what it shows, but hears of changes only later.
  let connect = () => {};
  const late = new Promise<void>((done) => { connect = done; });
  await page.route("**/api/v1/events", async (route) => { await late; await route.continue(); });
  await ui.open(lobby);
  await expect(ui.button("Restart")).toBeDisabled();
  await ui.holdJobs(false);
  await expect.poll(async () => (await (await page.request.get(`/api/v1/instances/${ids.lobby}`)).json()).active_job_id, { timeout: 10_000 }).toBeNull();
  connect();
  await expect(ui.button("Restart")).toBeEnabled();
});
