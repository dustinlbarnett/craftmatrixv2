import { expect, ids, test } from "./console";

const proxy = `/servers/${ids.proxy}/proxy`;

test("lets Bedrock players join, and stops that", async ({ ui, page }) => {
  await ui.enter(proxy);
  await ui.button("Let them join").click();
  await ui.field("Address for players").fill("play.example.com");
  await expect(ui.field("Port")).toHaveValue("19132");
  const join = page.getByRole("dialog").getByRole("button", { name: "Let them join" });
  await join.click();
  await expect(ui.check(/^Restart main-proxy now/)).toBeFocused();
  await ui.check(/^Restart main-proxy now/).check();
  await ui.failNext("configure_instance", "health_check_failed");
  await join.click();
  await expect(ui.text("A step failed, so nothing has changed")).toBeVisible();

  await ui.open(proxy);
  await ui.button("Let them join").click();
  await ui.field("Address for players").fill("play.example.com");
  await ui.check(/^Restart main-proxy now/).check();
  await join.click();
  await expect(ui.text("Everything is done.")).toBeVisible();
  await ui.open(`/servers/${ids.proxy}/plugins`);
  await expect(ui.row(/^Geyser Bedrock players need it/)).toBeVisible();
  await ui.open(proxy);
  await expect(ui.field("Address for Bedrock players")).toBeVisible();

  await ui.button("Turn off").click();
  await ui.button("Turn off and restart").click();
  await expect(ui.text("Everything is done.")).toBeVisible();
  await ui.open(proxy);
  await expect(ui.text("They cannot join now.")).toBeVisible();
});

test("shows a proxy to consoles through a spare account", async ({ ui, page }) => {
  await ui.enter(proxy);
  await ui.button("Let them join").click();
  await ui.field("Address for players").fill("play.example.com");
  await ui.check(/^Show this proxy to Xbox/).check();
  await expect(ui.text("Use a spare Microsoft account")).toBeVisible();
  await ui.check(/^Restart main-proxy now/).check();
  await page.getByRole("dialog").getByRole("button", { name: "Let them join" }).click();
  await expect(ui.text("Everything is done.")).toBeVisible();
  await ui.open(proxy);
  await expect(ui.text("MOCK1234")).toBeVisible();
  await expect(ui.link(/microsoft\.com\/link/)).toHaveAttribute("href", "https://www.microsoft.com/link");
  await page.request.post("/__mock/console-account", { data: {} });
  await expect(ui.text("Consoles find this proxy through MockLobby")).toBeVisible({ timeout: 10_000 });
  await expect(ui.text("MOCK1234")).toBeHidden();

  await ui.button("Change").click();
  await ui.check(/^Show this proxy to Xbox/).uncheck();
  await ui.check(/^Restart main-proxy now/).check();
  await ui.button("Save").click();
  await expect(ui.text("Everything is done.")).toBeVisible();
  await ui.open(`/servers/${ids.proxy}/plugins`);
  await expect(ui.row(/^Geyser/)).toBeVisible();
  await expect(ui.row(/^MCXboxBroadcast/)).toBeHidden();
});

test("renames, reorders and takes out servers behind a proxy", async ({ ui, page }) => {
  await ui.enter(proxy);
  await ui.field("Name for players").first().fill("hub");
  await page.getByRole("checkbox", { name: "Players can land here" }).nth(1).check();
  await ui.button("Move survival up").click();
  await ui.button("Add domain").click();
  await ui.field("Domain").fill("hub.example.com");
  await ui.field("Server").selectOption("hub");
  await ui.button("Review changes").click();
  await expect(page.getByRole("list", { name: "Restarts" })).toContainText("main-proxy");
  await ui.button("Apply").click();
  await expect(ui.check(/will be disconnected|These restart now/)).toBeFocused();
  await ui.check(/will be disconnected|These restart now/).check();
  await ui.button("Apply").click();
  await expect(ui.text("Everything is done.")).toBeVisible();

  await ui.open(proxy);
  await expect(ui.field("Name for players").first()).toHaveValue("survival");
  await expect(ui.field("Domain")).toHaveValue("hub.example.com");
  await ui.button("Take out survival").click();
  await expect(ui.text("Leaves this proxy: survival")).toBeVisible();
  await ui.button("Review changes").click();
  await ui.choice("On its own port").check();
  await ui.field("Port for survival").fill("25580");
  await ui.check(/will be disconnected|These restart now/).check();
  await ui.button("Apply").click();
  await expect(ui.text("Everything is done.")).toBeVisible();

  await ui.open(`/servers/${ids.survival}/settings`);
  await ui.field("Port").fill("25581");
  await ui.button("Change").click();
  await ui.dialog(/change how players join/).getByRole("button", { name: "Restart" }).click();
  await expect(ui.button("Change")).toBeDisabled();
  await expect(ui.button("Restart")).toBeEnabled();

  await ui.open(proxy);
  await ui.button("Add servers").click();
  await ui.check(/survival.*Its own port will close/).check();
  await ui.button("Add").click();
  await expect(ui.link("survival")).toBeVisible();
});

test("puts everything back when a proxy change fails", async ({ ui }) => {
  await ui.enter(proxy);
  await ui.button("Take out survival").click();
  await ui.button("Review changes").click();
  await ui.check(/will be disconnected|These restart now/).check();
  await ui.failNext("configure_instance", "config_rolled_back");
  await ui.button("Apply").click();
  await expect(ui.text("A step failed, so nothing has changed")).toBeVisible();
});

test("restarts a group in order, and cancels the rest", async ({ ui, page }) => {
  await ui.enter("/groups");
  await ui.button("New group").click();
  await ui.field("Name").fill("Games");
  await ui.field("Add a server").selectOption("survival");
  await ui.field("Add a server").selectOption("lobby");
  await ui.button("Move lobby up").click();
  await ui.button("Save").click();
  await expect(ui.row(/Games lobby, then survival/)).toBeVisible();

  await ui.button("Restart Everything").click();
  await ui.holdJobs(true);
  await ui.button("Restart group").click();
  await expect(ui.heading("Restart group Everything")).toBeVisible();
  await ui.button("Cancel the rest").click();
  await expect(page.getByRole("list", { name: "Jobs" })).toContainText("Canceled");
  await ui.holdJobs(false);
  await ui.link("Activity").first().click();
  await expect(ui.row(/^Restart/).first()).toBeVisible();
});

test("schedules restarts and shows past runs", async ({ ui, page }) => {
  await ui.enter("/groups", "operator");
  await expect(ui.button("New group")).toBeHidden();
  await ui.button("New schedule").click();
  await ui.field("Name").fill("Weekend");
  await ui.field("Server or group").selectOption("lobby");
  await ui.field("How often").selectOption("On certain days");
  await ui.field("Time").fill("05:30");
  await ui.check("Monday").uncheck();
  await ui.check("Saturday").check();
  await ui.check("Sunday").check();
  await ui.button("Save").click();
  await expect(ui.row(/Weekend lobby Sunday and Saturday at 5:30\sAM/)).toBeVisible();
  await page.getByRole("switch", { name: "Weekend is on" }).click();
  await expect(ui.row(/Weekend.*Paused/)).toBeVisible();
  await ui.button("Delete Weekend").click();
  await ui.button("Delete schedule").click();
  await expect(ui.row(/Weekend/)).toBeHidden();

  await page.request.post(`/__mock/schedules/${ids.schedule}/run`);
  await ui.button("Past runs of Nightly restart").click();
  await expect(ui.row(/Started/)).toBeVisible();
  await ui.button("Details").click();
  await expect(ui.heading("Restart group Everything")).toBeVisible();
});

test("schedules starts, stops and commands", async ({ ui, page }) => {
  await ui.enter("/groups");
  const last = async (name: string) => {
    const { items } = await (await page.request.get("/api/v1/schedules")).json();
    await page.request.post(`/__mock/schedules/${items.find((s: { name: string }) => s.name === name).id}/run`);
    await ui.button(`Past runs of ${name}`).click();
  };
  await ui.button("New schedule").click();
  await ui.field("Name").fill("Evening");
  await ui.choice(/^Start/).check();
  await expect(ui.field("Warn players for")).toBeHidden();
  await ui.choice("Stop").check();
  await ui.field("Server or group").selectOption("Group: Everything");
  await ui.field("Warn players for").selectOption("10 minutes");
  await ui.button("Save").click();
  await expect(ui.row(/Evening Group Everything .* Stop Warns 10 minutes before/)).toBeVisible();

  await ui.button("New schedule").click();
  await ui.field("Name").fill("Good night");
  await ui.choice("Send a command").check();
  await ui.field("Command").fill("say Good night");
  await ui.field("Server or group").selectOption("survival");
  await ui.button("Save").click();
  await expect(ui.row(/Good night survival .* Send a command say Good night/)).toBeVisible();
  await last("Good night");
  await expect(ui.row(/Sent/)).toBeVisible();

  await ui.open("/groups");
  await last("Evening");
  await ui.button("Details").click();
  await expect(ui.heading("Stop group Everything")).toBeVisible();

  // Operators see it, but cannot change it.
  await ui.enter("/groups", "operator");
  await expect(ui.button("Edit Evening")).toBeVisible();
  await expect(ui.button("Edit Good night")).toBeHidden();
  await ui.button("New schedule").click();
  await expect(ui.choice("Send a command")).toBeHidden();
});

test("manages templates and images", async ({ ui }) => {
  await ui.enter("/templates");
  await ui.button("Approve image").click();
  await ui.field("Image").fill("docker.io/itzg/minecraft-server:java17");
  await ui.button("Approve").click();
  await expect(ui.row(/java17 Servers/)).toBeVisible();
  await ui.button("New template").click();
  await ui.field("Name").fill("Forge 1.20.1");
  await ui.field("Type").selectOption("Forge");
  await ui.field("Minecraft version").fill("1.20.1");
  await ui.field("Image").selectOption("docker.io/itzg/minecraft-server:java17");
  await ui.button("Save").click();
  await expect(ui.row(/^Forge 1.20.1 Forge 1.20.1 4 GB/)).toBeVisible();
  await ui.button("Edit Forge 1.20.1").click();
  await ui.field("Memory").fill("8192");
  await ui.button("Save").click();
  await expect(ui.row(/^Forge 1.20.1 Forge 1.20.1 8 GB/)).toBeVisible();
  await ui.button("Remove Forge 1.20.1").click();
  await ui.button("Remove template").click();
  await expect(ui.row(/^Forge/)).toBeHidden();
});

test("changes platform settings", async ({ ui, page }) => {
  await ui.enter("/settings");
  await ui.field("Logs").fill("60");
  await ui.button("Save").first().click();
  await expect(ui.field("Logs")).toHaveValue("60");
  await expect(ui.button("Save").first()).toBeDisabled();
  await ui.field("Logs").fill("45");
  await ui.button("Save").first().click();
  await ui.button("Save and delete").click();
  await expect(ui.dialog("Delete older data?")).toBeHidden();
  await ui.field("Address range").fill("10.77.0.0/24");
  const saveRange = page.locator("form").filter({ has: ui.field("Address range") }).getByRole("button", { name: "Save" });
  await saveRange.click();
  await expect(saveRange).toBeDisabled();
  await page.getByRole("switch", { name: "Use Hangar" }).click();
  await expect(page.getByRole("switch", { name: "Use Hangar" })).not.toBeChecked();
});
