import { expect, ids, password, test } from "./console";

test("gives somebody one server and nothing else", async ({ ui, page }) => {
  await ui.enter("/users");
  await expect(ui.row(/^friend Chosen servers only survival \(Admin\)/)).toBeVisible();
  await ui.button("New user").click();
  await ui.field("User name").fill("robin");
  await ui.choice(/^Chosen servers only/).check();
  await ui.field("Temporary password").fill(password);
  await ui.button("Create user").click();
  await expect(ui.text("Add a server.")).toBeVisible(); // they would see nothing
  await ui.field("Add a server").selectOption("lobby");
  await ui.field("Role on lobby").selectOption("Operator");
  await ui.field("Add a server").selectOption("survival");
  await ui.field("Role on survival").selectOption("No access");
  await ui.button("Create user").click();
  await expect(ui.row(/^robin Chosen servers only lobby \(Operator\)/)).toBeVisible();

  // A viewer of everything gets more on one server.
  await ui.menu("Actions for viewer", "Change role");
  await ui.button("Save").click();
  await expect(ui.text("Choose another role.")).toBeVisible();
  await ui.field("Give them more on a server").selectOption("lobby");
  await ui.button("Save").click();
  await expect(ui.row(/^viewer Viewer lobby \(Operator\)/)).toBeVisible();
  await page.context().clearCookies();
  await ui.enter(`/servers/${ids.lobby}`, "viewer");
  await expect(ui.button("Restart")).toBeEnabled();
  await expect(ui.tab("Logs")).toBeVisible();
  await expect(ui.tab("Settings")).toBeHidden();
  await ui.open(`/servers/${ids.survival}`);
  await expect(ui.heading("survival")).toBeVisible();
  await expect(ui.button("Restart")).toBeHidden();
});

test("a friend runs their own server and never asks for more", async ({ ui, page }) => {
  test.setTimeout(60_000);
  const refused: string[] = [];
  page.on("response", (r) => { if (r.status() === 403 || r.status() === 500) refused.push(`${r.request().method()} ${new URL(r.url()).pathname}`); });
  await ui.enter("/servers", "friend");
  await expect(ui.row(/survival/)).toBeVisible();
  await expect(ui.row(/lobby/)).toBeHidden();
  await expect(ui.link("New server")).toBeHidden();
  const nav = page.getByRole("navigation").first();
  await expect(nav.getByRole("link")).toHaveText([/Servers/, /Alerts/, /Updates/, /Schedules/, /Activity/, /Logs/]);

  // Every page that they can reach.
  const pages: [string, string][] = [["/alerts", "Alerts"], ["/updates", "Updates"], ["/groups", "Schedules"], ["/activity", "Activity"], ["/logs", "Logs"], ["/account", "Your account"], ["/about", "About CraftMatrix"]];
  for (const [path, heading] of pages) {
    await ui.open(path);
    await expect(ui.heading(heading)).toBeVisible();
    await page.waitForLoadState("networkidle");
  }
  for (const path of ["/hosts", "/data", "/templates", "/browse/plugins", "/users"]) {
    await ui.open(path);
    await expect(ui.heading("Not available")).toBeVisible();
  }
  await ui.open(`/servers/${ids.survival}`);
  await expect(ui.text("a proxy that an admin looks after")).toBeVisible();
  for (const tab of ["Customizations", "Map", "Performance", "Console", "Players", "Settings", "Files", "Backups"]) {
    await ui.tab(tab).click();
    await expect(ui.tab(tab)).toHaveAttribute("aria-current", "page");
    await page.waitForLoadState("networkidle");
    await expect(page.getByText("Your role does not allow this")).toBeHidden();
  }
  await ui.button("More actions for survival").click();
  await expect(page.getByRole("menuitem")).toHaveText(["Force kill"]);
  await page.keyboard.press("Escape");
  expect(refused).toEqual([]);
});

test("a friend changes settings, but not the memory", async ({ ui }) => {
  await ui.enter(`/servers/${ids.survival}/settings`, "friend");
  await expect(ui.field("Memory")).toBeDisabled();
  await expect(ui.heading("How players join")).toBeHidden();
  await ui.field("Time to stop").fill("90");
  await ui.button("Save for next restart").click();
  await expect(ui.text("Saved for the next restart")).toBeVisible();

  await ui.open("/groups");
  await ui.button("New schedule").first().click();
  await ui.field("Name").fill("Every night");
  await expect(ui.field("Server").getByRole("option")).toHaveText(["Choose a server", "survival"]);
  await ui.field("Server").selectOption("survival");
  await ui.choice("Send a command").check();
  await ui.field("Command").fill("say Good night");
  await ui.button("Save").click();
  await expect(ui.row(/^Every night survival/)).toContainText("say Good night");

  await ui.open(`/servers/${ids.survival}/logs`);
  await ui.field("Command").fill("list");
  await ui.field("Command").press("Enter");
  await expect(ui.text(/players online/).first()).toBeVisible();

  await ui.open(`/servers/${ids.survival}/players`);
  await expect(ui.heading("Bans")).toBeVisible();
  await ui.button("Kick Steve").click();
  await expect(ui.dialog("Kick Steve?")).toContainText("Ban them to keep them out");
  await ui.dialog("Kick Steve?").getByRole("button", { name: "Kick" }).click();
  await expect(ui.text("Steve was kicked")).toBeVisible();

  await ui.open(`/servers/${ids.survival}/map`);
  await ui.button("Turn on map").click();
  await ui.check(/^I accept the Minecraft EULA/).check();
  await ui.button("Turn on").click();
  await expect(ui.row(/^Alex Overworld/)).toBeVisible();

  await ui.open("/servers");
  await ui.button("Restart survival").click();
  await ui.dialog("Restart survival?").getByRole("button", { name: "Restart" }).click();
  await ui.link("Activity").click();
  await expect(ui.row(/^Restart survival Done friend/)).toBeVisible({ timeout: 15_000 });
});
