import { expect, ids, test } from "./console";

const lobby = `/servers/${ids.lobby}`;

test("lists what is out of date, and updates it with a restart", async ({ ui, page }) => {
  await ui.enter("/servers");
  await expect(ui.link(/^Updates \d/)).toContainText("5");
  await ui.row(/^lobby/).getByRole("link", { name: "Updates for lobby: Minecraft 26.3, Paper" }).click();
  await expect(ui.heading("Updates")).toBeVisible();
  await expect(ui.text("Version 0.2.0")).toBeVisible();
  await expect(ui.text("Agent on host-b")).toBeVisible();
  const row = ui.row(/^main-proxy .* Velocity 4.4.1 build 1 Has 4.4.0 build 9/);
  await row.getByRole("button", { name: "Restart to update main-proxy" }).click();
  await ui.button("Restart").click();
  await expect(row).toBeHidden();
  await expect(ui.link(/^Updates \d/)).toContainText("4");
  await ui.button("Check now").click();
  await expect(ui.text(/^Checked (just now|less than|now|a few|[0-9]+ sec)/i)).toBeVisible();
  await expect(page.getByRole("button", { name: "Check now" })).toBeEnabled();
});

test("updates the agent of a host from the list", async ({ ui, page }) => {
  await ui.enter("/updates");
  const agent = page.getByRole("list", { name: "CraftMatrix" }).getByRole("listitem").filter({ hasText: "Agent on host-b" });
  await expect(agent.getByRole("link", { name: "Open host" })).toBeVisible();
  await ui.failNext("updateAgent", "start_failed");
  await agent.getByRole("button", { name: "Update agent for host-b" }).click();
  await ui.dialog("Update the agent on host-b?").getByRole("button", { name: "Update agent" }).click();
  await expect(agent).toContainText("Updating to 0.2.0-mock. Servers keep running");
  await expect(agent.getByRole("button")).toHaveCount(0);
  await expect(agent).toContainText("so version 0.1.0-mock runs again");
  await agent.getByRole("button", { name: "Try again for host-b" }).click();
  await ui.dialog("Update the agent on host-b?").getByRole("button", { name: "Update agent" }).click();
  await expect(agent).toContainText("Updating to 0.2.0-mock");
  await expect(agent).toBeHidden();
});

test("updates the agents of all hosts at once", async ({ ui, page }) => {
  await ui.signIn();
  await page.request.post(`/__mock/hosts/${ids.hostA}/outdated`);
  // A third host cannot be updated from here, and one of the others refuses the first try.
  await page.route("**/api/v1/hosts", async (route) => {
    const response = await route.fetch();
    const { items } = await response.json();
    await route.fulfill({ response, json: { items: [...items, { ...items[0], id: "00000000-0000-4000-8000-0000000000ff", name: "host-c", status: "offline", agent_outdated: true }] } });
  });
  let refused = false;
  await page.route(`**/api/v1/hosts/${ids.hostA}/agent-update`, async (route) => {
    if (refused) return route.fallback();
    refused = true;
    await route.fulfill({ status: 409, json: { code: "instance_busy", message: "A job is running on this host. Update the agent when it is done" } });
  });
  await ui.open("/updates");
  const agent = (host: string) => page.getByRole("list", { name: "CraftMatrix" }).getByRole("listitem").filter({ hasText: `Agent on ${host}` });
  await ui.button("Update all agents").click();
  const ask = ui.dialog("Update the agents on 2 hosts?");
  await expect(ask.getByRole("listitem")).toHaveText([/^host-a/, /^host-b/]);
  await expect(ask).toContainText("Not included: host-c.");
  await ask.getByRole("button", { name: "Update all agents" }).click();
  const rest = ui.dialog("Some updates did not start");
  await expect(rest.getByRole("listitem")).toHaveText([/^host-aA job is running on this host/]);
  await expect(agent("host-b")).toBeHidden(); // done, while the other one waits
  await rest.getByRole("button", { name: "Try again" }).click();
  await expect(rest).toBeHidden();
  await expect(agent("host-a")).toContainText("Updating to 0.2.0-mock");
  await expect(agent("host-a")).toBeHidden();
  await expect(agent("host-c")).toBeVisible();
  await expect(ui.button("Update all agents")).toBeHidden();
});

test("changes the Minecraft version together with the plugins, and goes back", async ({ ui, page }) => {
  const csrf = await ui.signIn();
  const add = (project_id: string) => ({ action: "install", source: "hangar", project_id, version_id: "1.0.0" });
  await page.request.post(`/api/v1/instances/${ids.lobby}/plugin-changes`, { headers: { "X-CSRF-Token": csrf }, data: { restart: true, changes: [add("ViaVersion/ViaVersion"), add("ViaVersion/ViaBackwards")] } });
  await ui.open(lobby);
  await expect(ui.text("2 plugins with an update")).toBeVisible();
  await ui.button("Change version of Minecraft").click();
  await expect(ui.field("New version")).toHaveValue("26.3");
  await ui.field("New version").selectOption("Minecraft 26.4.1, test builds only");
  await expect(ui.text("Not finished yet")).toBeVisible();
  await ui.field("New version").selectOption("Minecraft 26.3");
  await expect(ui.field(/^ViaVersion/)).toHaveValue("update");
  await expect(ui.field(/^ViaBackwards/)).toHaveValue("keep");
  await ui.field(/^ViaBackwards/).selectOption("Turn it off");
  await expect(ui.text(/brings a newer Java/)).toBeVisible();
  await ui.button("Change to 26.3").click();
  await expect(ui.check(/Upgrade the world to Minecraft 26.3/)).toBeFocused();
  await ui.check(/Upgrade the world to Minecraft 26.3/).check();
  await ui.button("Change to 26.3").click();
  await expect(ui.heading("Change the version of lobby")).toBeVisible();
  await expect(ui.text("Everything is done.")).toBeVisible();
  await ui.open(`${lobby}/plugins`);
  await expect(ui.text("Paper 26.3 on host-a")).toBeVisible();
  await expect(ui.row(/^ViaVersion .* 1.1.0/)).toBeVisible();
  await expect(page.getByRole("switch", { name: "ViaBackwards is on" })).not.toBeChecked();

  await ui.open(`${lobby}/backups`);
  await ui.row(/Before a version change/).getByRole("button", { name: /^Restore/ }).click();
  await ui.check(/Also change lobby to Minecraft 1.21.4/).check();
  await expect(ui.check(/Back up lobby first/)).toBeDisabled();
  await ui.field("Type lobby to confirm").fill("lobby");
  await ui.button("Replace the files").click();
  await expect(ui.text("Everything is done.")).toBeVisible();
  await ui.open(lobby);
  await expect(ui.text("Paper 1.21.4 on host-a")).toBeVisible();
});

test("puts the world and version back if the new one does not start", async ({ ui }) => {
  await ui.enter(`${lobby}/settings`);
  await ui.button("Change version").click();
  await ui.check(/Upgrade the world/).check();
  await ui.failNext("configure_instance", "health_check_failed");
  await ui.button("Change to 26.3").click();
  await expect(ui.text("A step failed, so nothing has changed")).toBeVisible();
  await ui.open(lobby);
  await expect(ui.text("Paper 1.21.4 on host-a")).toBeVisible();
});

test("people without the rights see the updates but cannot install them", async ({ ui }) => {
  await ui.enter("/updates", "viewer");
  await expect(ui.row(/^lobby/)).toBeVisible();
  await expect(ui.button("Check now")).toBeHidden();
  await expect(ui.link("Open host")).toBeVisible();
  await expect(ui.button(/^Update agent/)).toBeHidden();
  await expect(ui.row(/^lobby/).getByRole("button")).toHaveCount(0);
});
