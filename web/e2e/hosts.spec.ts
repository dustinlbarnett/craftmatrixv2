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

test("removes only an empty host", async ({ ui }) => {
  await ui.enter(`/hosts/${ids.hostB}`);
  await ui.menu("More actions for host-b", "Remove host");
  await expect(ui.text("This host still has servers.")).toBeVisible();
  await expect(ui.button("Remove host")).toBeDisabled();
  await ui.button("Cancel").click();

  await ui.link("survival").click();
  await ui.menu("More actions for survival", "Remove server");
  await ui.field("Type survival to confirm").fill("survival");
  await ui.check(/Also restart main-proxy/).check();
  await ui.button("Remove server").click();
  await expect(ui.row(/^survival/)).toBeHidden();
  await ui.open(`/hosts/${ids.hostB}`);
  await ui.menu("More actions for host-b", "Remove host");
  await expect(ui.text("Data from removed servers is still on this host")).toBeVisible();
  await ui.check("Leave this data on the host").check();
  await ui.button("Remove host").click();
  await expect(ui.heading("Hosts")).toBeVisible();
  await expect(ui.link("host-b")).toBeHidden();
});
