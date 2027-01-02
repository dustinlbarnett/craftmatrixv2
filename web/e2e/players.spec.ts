import { expect, ids, test } from "./console";

test("bans a player on every server, and lifts the ban", async ({ ui, page }) => {
  await ui.enter("/players");
  const bans = page.getByRole("region", { name: "Bans", exact: true });
  await expect(ui.row(/lobby Up to date/)).toBeVisible();
  await bans.getByLabel("Player name").fill("Griefer");
  await bans.getByLabel("Reason").fill("Broke the bridge");
  await bans.getByRole("button", { name: "Ban", exact: true }).click();
  await expect(ui.text("Griefer is banned on all servers")).toBeVisible();
  await expect(bans.getByRole("listitem")).toContainText("Broke the bridge. admin");
  await expect(ui.row(/lobby Up to date/)).toBeVisible();
  await expect(ui.row(/survival Up to date/)).toBeVisible();
  for (const server of [ids.lobby, ids.survival]) {
    await ui.open(`/servers/${server}/players`);
    await expect(bans.getByRole("listitem")).toContainText("Broke the bridge");
    await expect(bans.getByRole("listitem")).toContainText("All servers");
    await expect(bans.getByText("Not on this server yet")).toBeHidden();
    await expect(ui.button("Remove Griefer from bans")).toBeHidden();
  }
  // Another reason has to go to all servers too.
  await bans.getByLabel("Player name").fill("griefer");
  await expect(bans.getByText(/on the list for all servers already/)).toBeVisible();
  await bans.getByRole("checkbox", { name: "On all servers" }).check();
  await expect(bans.getByText(/on the list for all servers already/)).toBeHidden();
  await expect(bans.getByRole("button", { name: "Ban on all servers" })).toBeEnabled();
  await ui.link("Bans and whitelist").first().click();
  await ui.button("Remove Griefer from bans").click();
  await expect(bans).toContainText("Nobody");
  await ui.open(`/servers/${ids.lobby}/players`);
  await expect(bans).toContainText("Nobody");
});

test("says where the whitelist is off, and which servers wait or have a problem", async ({ ui, page }) => {
  await ui.enter("/players");
  const whitelist = page.getByRole("region", { name: "Whitelist", exact: true });
  await expect(ui.row(/survival Up to date/)).toBeVisible();
  await ui.hostStatus(ids.hostB, "offline");
  await ui.failNext("manage_players", "command_failed");
  await whitelist.getByLabel("Player name").fill("Alex");
  await whitelist.getByRole("button", { name: "Add", exact: true }).click();
  await expect(ui.text("The whitelist is off on 2 servers")).toBeVisible();
  await expect(ui.row(/survival Waits until it runs/)).toBeVisible();
  await expect(ui.row(/lobby Did not work.*Simulated failure/)).toBeVisible();
  await ui.hostStatus(ids.hostB, "online");
  await expect(ui.row(/survival Up to date/)).toBeVisible();
});

test("keeps an entry on one server, shares it later and takes it back", async ({ ui, page }) => {
  await ui.enter(`/servers/${ids.lobby}/players`);
  const bans = page.getByRole("region", { name: "Bans", exact: true });
  await bans.getByLabel("Player name").fill("Local");
  await bans.getByRole("button", { name: "Ban on this server" }).click();
  await expect(ui.button("Remove Local from bans")).toBeEnabled();
  await ui.button("Use Local on all servers").click();
  await expect(bans.getByRole("listitem")).toContainText("All servers");
  await ui.open(`/servers/${ids.survival}/players`);
  await expect(bans.getByRole("listitem")).toContainText("Local");
  await ui.button("Remove Local from bans on all servers").click();
  await ui.dialog(/^Lift the ban of Local/).getByRole("button", { name: "Lift the ban" }).click();
  await expect(bans).toContainText("Nobody");
});

test("only admins see the lists", async ({ ui }) => {
  await ui.enter("/servers", "operator");
  await expect(ui.link("Hosts")).toBeVisible();
  await expect(ui.link("Bans and whitelist")).toBeHidden();
});

test("shows who is online and kicks a player", async ({ ui, page }) => {
  await ui.enter(`/servers/${ids.lobby}`, "operator");
  await ui.link("See who is online").click();
  const online = page.getByRole("region", { name: "Online now" });
  await expect(online.getByRole("listitem")).toHaveCount(3);
  await expect(ui.heading("Bans")).toBeHidden(); // for Admins
  await ui.button("Kick Steve").click();
  await ui.dialog("Kick Steve?").getByLabel("Reason").fill("Be nice");
  await ui.dialog("Kick Steve?").getByRole("button", { name: "Kick" }).click();
  await expect(ui.text("Steve was kicked")).toBeVisible();
  await expect(online.getByRole("listitem")).toHaveCount(2);
  await expect(online).not.toContainText("Steve");
  await ui.button("Stop").click();
  await ui.dialog("Stop lobby?").getByRole("button", { name: "Stop" }).click();
  await expect(online).toContainText("nobody can be online");
});

test("shows who played, when and for how long", async ({ ui, page }) => {
  await ui.enter(`/servers/${ids.lobby}/players`, "operator");
  const history = page.getByRole("region", { name: "Player history" });
  const table = history.getByRole("table", { name: "Player history" });
  const names = table.locator("tbody").getByRole("row");
  await expect(names).toHaveCount(10);
  await expect(names.first()).toContainText(/^Alex.*Online/);
  await history.getByRole("button", { name: "More players" }).click();
  await expect(names).toHaveCount(11);
  await history.getByLabel("Sort by").selectOption("Time played");
  await expect(names.nth(1)).toContainText("Mira");
  await history.getByRole("button", { name: "24 hours" }).click();
  await expect(names).toHaveCount(4);
  await history.getByLabel("Find a player").fill("stev");
  await expect(names).toHaveCount(1);
  await history.getByRole("button", { name: "30 days" }).click();
  await ui.button("Visits of Steve").click();
  const visits = ui.dialog("Visits of Steve").getByRole("table").locator("tbody").getByRole("row");
  await expect(visits).toHaveCount(5);
  await expect(visits.first()).toContainText("Online");
  await page.keyboard.press("Escape");
  await history.getByLabel("Find a player").fill("nobody");
  await expect(history).toContainText("Nobody with that name");
  await history.getByRole("button", { name: "Visits", exact: true }).click();
  await expect(history.getByRole("table", { name: "Visits" }).locator("tbody").getByRole("row")).toHaveCount(20);
  await history.getByRole("button", { name: "Older visits" }).click();
  await expect(history.getByRole("table", { name: "Visits" }).locator("tbody").getByRole("row")).toHaveCount(22);
});
