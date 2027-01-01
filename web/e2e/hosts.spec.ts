import { expect, ids, test } from "./console";

test("adds a host and waits until it is connected", async ({ ui, page }) => {
  await ui.enter("/hosts");
  await ui.link("Add host").click();
  await ui.failNext("enroll", "enrollment_failed");
  await ui.field("Name").fill("host-c");
  await ui.field("Address").fill("192.0.2.12");
  await ui.button("Continue").click();
  await expect(page.getByRole("figure", { name: "Install command" })).toBeVisible();
  await expect(page.getByRole("figure", { name: "One-time token" })).toContainText("cme1.");
  await expect(ui.text("Something answered, but it did not pass the checks")).toBeVisible();
  await ui.button("Get a new token").click();
  await expect(ui.text("host-c is connected")).toBeVisible();
  await ui.link("Open host").click();
  await expect(ui.heading("host-c")).toBeVisible();
  await expect(ui.text("WireGuard").first()).toBeVisible();

  // Without one of its own, the endpoint follows the address.
  await ui.menu("More actions for host-c", "Edit");
  await ui.field("Address").first().fill("203.0.113.50");
  const sent = page.waitForRequest((r) => r.method() === "PATCH");
  await ui.button("Save").click();
  expect((await sent).postDataJSON()).toMatchObject({ agent_address: "203.0.113.50", wireguard_endpoint: null }); // it follows the address
  await expect(ui.text("203.0.113.50:9443")).toBeVisible();
});

test("adds a host on an existing private network", async ({ ui }) => {
  await ui.enter("/hosts/new");
  await ui.field("Name").fill("host-c");
  await ui.field("Address").fill("192.0.2.12");
  await ui.choice(/Yes, use it/).check();
  await ui.field("Private address of this host (optional)").fill("10.8.0.12");
  await ui.button("Continue").click();
  await ui.button("The host cannot reach the control plane").click();
  await expect(ui.text("ARM64")).toBeVisible();
  await expect(ui.text("host-c is connected")).toBeVisible();
});

test("adds a host behind a firewall and opens it later", async ({ ui, page }) => {
  await ui.enter("/settings");
  await ui.field("Where they reach the control plane (optional)").fill("direct.example:4000");
  await ui.button("Save").last().click();
  await expect(ui.text("Saved")).toBeVisible();
  await ui.open("/hosts/new");
  await ui.field("Name").fill("basement");
  await ui.check(/behind a firewall or router/).check();
  await expect(ui.text("direct.example:4000")).toBeVisible();
  await expect(ui.choice(/Yes, use it/)).toBeHidden();
  await ui.button("Continue").click();
  await expect(page.getByRole("figure", { name: "Install command" })).toContainText("--control-plane-wireguard direct.example:4000");
  await ui.link("Open host").click();
  await expect(ui.text("Behind a firewall. It connects to the control plane")).toBeVisible();

  await ui.menu("More actions for basement", "Edit");
  await ui.check(/Behind a firewall or router/).uncheck();
  await ui.field("Address").fill("192.0.2.12");
  await ui.button("Save").click();
  await expect(page.getByRole("figure", { name: "Install command" })).not.toContainText("--control-plane-wireguard ");
  await ui.button("Close").click();
  await expect(ui.text("192.0.2.12:9443")).toBeVisible();
});

test("edits, repairs and enrolls a host again", async ({ ui, page }) => {
  await ui.enter(`/hosts/${ids.hostB}`);
  await ui.menu("More actions for host-b", "Edit");
  await ui.field("Name").fill("basement");
  await ui.button("Save").click();
  await expect(ui.heading("basement")).toBeVisible();
  await ui.menu("More actions for basement", "Update or repair the agent");
  await expect(page.getByRole("figure", { name: "Install command" })).toBeVisible();
  await ui.button("Close").click();
  await ui.menu("More actions for basement", "Enroll again");
  await ui.button("Create token").click();
  await expect(page.getByRole("figure", { name: "One-time token" })).toBeVisible();
});

test("updates an outdated agent", async ({ ui, page }) => {
  await ui.enter("/hosts");
  await ui.failNext("updateAgent", "start_failed");
  await ui.button("Update agent").click();
  await ui.dialog("Update the agent on host-b?").getByRole("button", { name: "Update agent" }).click();
  await expect(ui.text("Updating the agent to 0.2.0-mock")).toBeVisible();
  await expect(ui.text("so version 0.1.0-mock runs again")).toBeVisible();
  await ui.link("host-b").click();
  await expect(page.getByRole("heading", { name: "host-b", level: 1 })).toBeVisible(); // the list has the same button
  await ui.button("Try again").click();
  await ui.button("Update agent").click();
  await expect(ui.text("Updating the agent to 0.2.0-mock")).toBeVisible();
  await expect(page.getByRole("definition").filter({ hasText: "0.2.0-mock" })).toBeVisible();
  await expect(ui.text("Updating the agent")).toBeHidden();
  await expect(ui.text("The agent was not updated")).toBeHidden();
});

test("shows the command for an agent that cannot be updated from the console", async ({ ui, page }) => {
  await page.route(`**/api/v1/hosts/${ids.hostB}`, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...(await response.json()), agent_updatable: false } });
  });
  await ui.enter(`/hosts/${ids.hostB}`);
  await expect(ui.text("After that, you can update it from here.")).toBeVisible();
  await ui.button("Show the command").click();
  await expect(page.getByRole("figure", { name: "Install command" })).toBeVisible();
});

test("removes only an empty host", async ({ ui }) => {
  await ui.enter(`/hosts/${ids.hostB}`);
  await ui.menu("More actions for host-b", "Remove host");
  await expect(ui.text("This host still has servers.")).toBeVisible();
  await ui.button("Remove host").click();
  await expect(ui.text("Remove its servers first.")).toBeVisible();
  await ui.button("Cancel").click();

  await ui.link("survival").click();
  await ui.menu("More actions for survival", "Remove server");
  await ui.field("Type survival to confirm").fill("survival");
  await ui.check(/Also restart main-proxy/).check();
  await ui.button("Remove server").click();
  await expect(ui.row(/^survival/)).toBeHidden();
  await ui.open(`/hosts/${ids.hostB}`);
  await ui.menu("More actions for host-b", "Remove host");
  await expect(ui.text("This host still holds data")).toBeVisible();
  await ui.check("Leave this data on the host").check();
  await ui.button("Remove host").click();
  await expect(ui.heading("Hosts")).toBeVisible();
  await expect(ui.link("host-b")).toBeHidden();
});
