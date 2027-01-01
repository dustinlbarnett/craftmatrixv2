import { expect, ids, test, type Console } from "./console";

async function describe(ui: Console, template: RegExp, name: string) {
  await ui.choice(template).check();
  await ui.field("Name").fill(name);
}

test("deploys a server behind a proxy", async ({ ui, page }) => {
  await ui.enter("/servers");
  await ui.link("New server").click();
  await describe(ui, /^Paper 1.21.4/, "lobby");
  await expect(ui.text("Another server has this name.")).toBeVisible();
  await ui.field("Name").fill("creative");
  await ui.button("Continue").click();
  // There is one proxy, so it is chosen already.
  await expect(ui.field("Proxy")).toHaveValue(ids.proxy);
  await ui.check(/Players can land here/).check();
  await ui.check(/Restart main-proxy when the server is ready/).check();
  await ui.choice(/host-b/).check();
  await ui.button("Continue").click();
  await ui.field("Game mode").selectOption("Creative");
  await ui.field("Operators (optional)").fill("Steve, not-a-name");
  await expect(ui.text("Not a player name: not-a-name")).toBeVisible();
  await ui.field("Operators (optional)").fill("Steve");
  await ui.button("Continue").click();
  await expect(ui.text("Through main-proxy, as creative")).toBeVisible();
  await ui.check(/Minecraft EULA/).check();
  await ui.button("Deploy").click();
  await expect(page.getByRole("heading", { name: "Deploy creative", level: 1 })).toBeVisible();
  await expect(ui.text("Everything is done.")).toBeVisible();
  await expect(page.getByRole("list", { name: "Jobs" })).toContainText("Update proxy main-proxy");
  await ui.open(`/servers/${ids.proxy}/proxy`);
  await expect(ui.link("creative")).toBeVisible();
});

test("deploys a server for Java and Bedrock with its own proxy", async ({ ui, page }) => {
  await ui.enter("/deploy");
  await describe(ui, /^Java and Bedrock/, "island");
  await expect(ui.field("Name of the proxy")).toHaveValue("island-proxy");
  await ui.field("Name of the proxy").fill("lobby");
  await expect(ui.text("Another server has this name.")).toBeVisible();
  await ui.field("Name of the proxy").fill("island-door");
  await ui.button("Continue").click();
  // main-proxy has the port for Java on this host.
  await expect(ui.choice(/host-a.*The port is in use there/)).toBeDisabled();
  await ui.field("Port for Java").fill("25570");
  await ui.field("Port for Bedrock").fill("25570");
  await expect(ui.text("The two ports have to differ.")).toBeVisible();
  await ui.field("Port for Bedrock").fill("19132");
  await ui.choice(/host-a/).check();
  await expect(ui.field("Address for Bedrock players")).not.toHaveValue("");
  await ui.field("Address for Bedrock players").fill("192.168.1.20");
  await expect(ui.check(/Show on the local network/)).toBeChecked();
  await ui.button("Continue").click();
  await ui.field("Welcome message (optional)").fill("Our island");
  await ui.button("Continue").click();
  await expect(ui.text("At 192.168.1.20, port 19132")).toBeVisible();
  await ui.check(/Minecraft EULA/).check();
  await ui.button("Deploy").click();
  await expect(page.getByRole("heading", { name: "Deploy island", level: 1 })).toBeVisible();
  await expect(ui.text("Everything is done.")).toBeVisible();
  await expect(page.getByRole("list", { name: "Jobs" }).getByRole("listitem").first()).toContainText("island-door");
  await ui.open("/servers");
  await ui.link("island-door").first().click();
  await expect(ui.link("island")).toBeVisible();
  await expect(ui.text(/lists this proxy by itself/)).toBeVisible();
  await ui.tab("Servers").click();
  await expect(ui.field("Address for Bedrock players")).toBeVisible();
  await ui.tab("Settings").click();
  await expect(ui.check(/Show on the local network/)).toBeChecked();
  await expect(ui.field("Welcome message (optional)")).toHaveValue("Our island");
});

test("deploys a server on its own port", async ({ ui }) => {
  await ui.enter("/deploy");
  await describe(ui, /^Fabric 1.21.4/, "modded");
  await ui.button("Continue").click();
  await ui.choice(/^Directly/).check();
  // main-proxy has this port on host-a already.
  await ui.field("Port").fill("25565");
  await expect(ui.choice(/host-a.*The port is in use there/)).toBeDisabled();
  await ui.choice(/host-b/).check();
  await ui.button("Continue").click();
  await ui.button("Continue").click();
  await ui.check(/Minecraft EULA/).check();
  await ui.button("Deploy").click();
  await expect(ui.heading("modded")).toBeVisible();
  await expect(ui.button("Restart")).toBeEnabled();
});

test("deploys a proxy", async ({ ui }) => {
  await ui.enter("/deploy");
  await describe(ui, /^Velocity/, "second-proxy");
  await ui.button("Continue").click();
  await ui.field("Port").fill("25570");
  await ui.choice(/host-a/).check();
  await ui.button("Continue").click();
  await ui.button("Continue").click();
  await expect(ui.check(/Minecraft EULA/)).toBeHidden();
  await ui.button("Deploy").click();
  await ui.tab("Servers").click();
  await expect(ui.text("No servers yet")).toBeVisible();
});

test("keeps the unsaved servers of a proxy", async ({ ui }) => {
  await ui.enter(`/servers/${ids.proxy}/proxy`);
  await ui.field("Name for players").first().fill("hub");
  await ui.link("Logs").last().click();
  await ui.tab("Servers").click();
  await expect(ui.field("Name for players").first()).toHaveValue("hub");
});

test("gives a server its own port when there is no proxy", async ({ ui, page }) => {
  await page.route("**/api/v1/instances", async (route) => {
    const response = await route.fetch();
    const { items } = await response.json() as { items: { kind: string }[] };
    await route.fulfill({ response, json: { items: items.filter((i) => i.kind === "server") } });
  });
  await ui.enter("/deploy");
  await describe(ui, /^Paper/, "alone");
  await ui.button("Continue").click();
  await expect(ui.choice(/^Directly/)).toBeChecked();
});

test("does not offer a host without room", async ({ ui }) => {
  await ui.enter("/deploy");
  await describe(ui, /^Paper/, "huge");
  await ui.button("Continue").click();
  await ui.field("Memory").fill("102400");
  await expect(ui.choice(/host-a.*Not enough memory left/)).toBeDisabled();
  await ui.check(/Restart main-proxy when the server is ready/).check();
  await ui.button("Continue").click();
  await expect(ui.text("No host has room for it. Lower the memory, or add a host.")).toBeVisible();
});

test("imports a world from an upload", async ({ ui }) => {
  await ui.enter("/servers");
  await ui.link("Import").click();
  await ui.field("Host").selectOption("host-a");
  await ui.field("Archive").setInputFiles({ name: "world.rar", mimeType: "application/octet-stream", buffer: Buffer.from("x") });
  await expect(ui.text("Pack the folder as a .zip or .tar.gz file.")).toBeVisible();
  await ui.field("Archive").setInputFiles({ name: "world.zip", mimeType: "application/zip", buffer: Buffer.alloc(300_000) });
  await ui.button("Continue").click();
  await ui.button("Start upload").click();
  await expect(ui.heading("What was found")).toBeVisible();
  await describe(ui, /^Paper 1.21.4/, "old-world");
  // The world is from 1.20.4, so going up has to be accepted.
  await ui.check("Upgrade the world").check();
  await ui.check(/Restart main-proxy when the server is ready/).check();
  await ui.check(/Minecraft EULA/).check();
  await ui.button("Import").click();
  await expect(ui.text("Everything is done.")).toBeVisible();
  await ui.open("/servers");
  await ui.link("old-world").click();
  await expect(ui.button("Restart")).toBeEnabled();
});

test("explains files that cannot be imported", async ({ ui }) => {
  await ui.enter("/import");
  await ui.failNext("inspect", "unsafe_archive");
  await ui.field("Host").selectOption("host-a");
  await ui.choice(/On the host/).check();
  await ui.choice(/world\.zip/).check();
  await ui.button("Continue").click();
  await expect(ui.text("These files cannot be used")).toBeVisible();
  await ui.button("Start again").click();
  await expect(ui.text("What do you have?")).toBeVisible();
});

test("imports a proxy and then the servers behind it", async ({ ui, page }) => {
  await ui.enter("/import");
  await ui.choice(/A Velocity proxy/).check();
  await ui.field("Host").selectOption("host-b");
  await ui.choice(/On the host/).check();
  await ui.choice(/old-proxy/).check();
  await ui.button("Continue").click();
  await expect(page.getByRole("list", { name: "Servers behind this proxy" })).toContainText("Old Lobby");
  await describe(ui, /^Velocity/, "old-proxy");
  await ui.check("Switch to modern forwarding").check();
  await ui.button("Import").click();
  await expect(ui.heading("old-proxy")).toBeVisible();
  await expect(ui.button("Restart")).toBeEnabled();
  await ui.tab("Servers").click();

  const outside = page.getByRole("list", { name: "Servers outside the platform" });
  await expect(outside.getByRole("listitem")).toHaveCount(4);
  await outside.getByRole("listitem").filter({ hasText: "Old Lobby" }).getByRole("button", { name: "Choose host" }).click();
  await ui.field("Host").selectOption("host-b");
  await ui.button("Save").click();
  await expect(outside.getByRole("listitem").filter({ hasText: "Old Lobby" }).getByRole("link", { name: "Import" })).toBeVisible();

  await outside.getByRole("listitem").filter({ hasText: "skyblock" }).getByRole("link", { name: "Import" }).click();
  await expect(ui.field("Host")).toHaveValue(ids.hostB);
  await expect(ui.choice(/A whole server/)).toBeChecked();
  await ui.choice(/On the host/).check();
  await ui.choice(/old-survival/).check();
  await ui.button("Continue").click();
  await describe(ui, /^Paper 1.21.4/, "skyblock");
  await ui.check("Upgrade the world").check();
  await ui.check(/Restart old-proxy when the server is ready/).check();
  await ui.check(/Minecraft EULA/).check();
  await ui.button("Import").click();
  await expect(ui.text("Everything is done.")).toBeVisible();
});
