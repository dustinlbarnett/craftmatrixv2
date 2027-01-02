import { expect, ids, password, test } from "./console";

const lobby = `/servers/${ids.lobby}`;

test("lists what waits for a restart, on the overview and before the restart", async ({ ui, page }) => {
  await ui.enter(`${lobby}/settings`);
  await ui.field("Memory").fill("5120");
  await ui.button("Save for next restart").click();
  await expect(ui.text("A change is waiting for the next restart")).toBeVisible();
  await ui.tab("Overview").click();
  await expect(page.getByRole("list", { name: "Waiting changes" })).toContainText("Memory: 4 GB to 5 GB");
  await ui.button("Restart").click();
  const dialog = ui.dialog("Restart lobby?");
  await expect(dialog.getByRole("list", { name: "Changes that go in use" })).toContainText("Memory: 4 GB to 5 GB");
  await dialog.getByRole("button", { name: "Restart" }).click();
  await expect(page.getByRole("list", { name: "Waiting changes" })).toBeHidden();
});

test("lets the person warn players before every restart", async ({ ui, page }) => {
  await ui.enter(`${lobby}/plugins`);
  await ui.field("Search plugins").fill("via");
  await ui.button("Search").click();
  await ui.button("Choose version of ViaVersion").click();
  await ui.button("Add and restart now").click();
  const dialog = ui.dialog("Restart lobby?");
  await expect(dialog.getByRole("list", { name: "Changes that go in use" })).toContainText("Install ViaVersion");
  await dialog.getByLabel("Warn players for").fill("5");
  const restart = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/plugin-changes"));
  await dialog.getByRole("button", { name: "Restart" }).click();
  expect((await restart).postDataJSON()).toMatchObject({ restart: true, warning_seconds: 5 });
  await expect(page.getByRole("dialog")).toBeHidden();
  await expect(ui.row(/^ViaVersion/)).toBeVisible();
});

test("goes back one step at a time with the browser, and keeps what was entered", async ({ ui, page }) => {
  await ui.enter("/servers");
  await ui.link("New server").click();
  await ui.choice(/^Paper 1.21.4/).check();
  await ui.field("Name").fill("creative");
  await ui.button("Continue").click();
  await ui.field("Memory").fill("3072");
  await page.goBack();
  await expect(ui.field("Name")).toHaveValue("creative");
  await page.goForward();
  await expect(ui.field("Memory")).toHaveValue("3072");
  await ui.button("Back").click();
  await expect(ui.field("Name")).toHaveValue("creative");
  await page.goBack();
  await expect(ui.heading("Servers")).toBeVisible();
  await page.goForward();
  await expect(ui.field("Name")).toHaveValue("creative");
  await ui.button("Start over").click();
  await expect(ui.field("Name")).toHaveValue("");
});

test("keeps a form while the person looks at another page", async ({ ui, page }) => {
  await ui.enter("/deploy");
  await ui.choice(/^Paper 1.21.4/).check();
  await ui.field("Name").fill("creative");
  await ui.button("Continue").click();
  await ui.field("Memory").fill("3072");
  await ui.link("Templates").click();
  await expect(ui.heading("Templates")).toBeVisible();
  await ui.link("Servers").click();
  await ui.link("New server").click();
  await expect(ui.text("What you entered before is still here")).toBeVisible();
  await expect(ui.field("Name")).toHaveValue("creative");
  await ui.button("Continue").click();
  await expect(ui.field("Memory")).toHaveValue("3072");
  await ui.button("Start over").click();
  await expect(ui.field("Name")).toHaveValue("");
  await ui.field("Name").fill("other");
  await ui.link("Cancel").click();
  await ui.link("New server").click();
  await expect(ui.field("Name")).toHaveValue("");

  await ui.link("Hosts").click();
  await ui.link("Add host").click();
  await ui.field("Name").fill("host-c");
  await ui.link("Change the range").click();
  await page.goBack();
  await expect(ui.field("Name")).toHaveValue("host-c");
});

test("goes on with a form at the same step after the session ran out", async ({ ui, page }) => {
  const csrf = await ui.enter("/deploy");
  await ui.choice(/^Paper 1.21.4/).check();
  await ui.field("Name").fill("creative");
  await ui.button("Continue").click();
  await ui.choice(/host-a/).check();
  await ui.check(/Restart main-proxy when the server is ready/).check();
  await ui.button("Continue").click();
  await ui.field("Player limit (optional)").fill("12");
  await ui.field("Whitelist (optional)").fill("Alex");
  await ui.button("Continue").click();
  const facts = page.getByRole("main");
  await expect(facts).toContainText("Player limit12");
  await expect(facts).toContainText("Players on the whitelistAlex");
  await ui.check(/Minecraft EULA/).check();
  await page.request.delete("/api/v1/auth/session", { headers: { "X-CSRF-Token": csrf } });
  await ui.button("Deploy").click();
  await ui.field("User name").fill("admin");
  await ui.field("Password").fill(password);
  await ui.button("Continue").click();
  await ui.field("6-digit code").fill("000000");
  await ui.button("Sign in").click();
  await expect(ui.check(/Minecraft EULA/)).toBeChecked();
  const request = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/instances"));
  await ui.button("Deploy").click();
  expect((await request).postDataJSON()).toMatchObject({ name: "creative", initial_whitelist: ["Alex"] });
  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Servers" }).click();
  await ui.link("New server").click();
  await expect(ui.field("Name")).toHaveValue("");
});

test("shows an upload again when the person comes back, and says elsewhere that it failed", async ({ ui, page }) => {
  let answer = () => {};
  const held = new Promise<void>((done) => { answer = done; });
  await page.route("**/data-packs?*", async (route) => {
    if (route.request().method() !== "PUT") return route.continue();
    await held;
    await route.fulfill({ status: 400, json: { code: "invalid_request", message: "This is not a data pack." } });
  });
  await ui.enter(`${lobby}/packs`);
  await ui.field("File").first().setInputFiles({ name: "castle.zip", mimeType: "application/zip", buffer: Buffer.alloc(5_000) });
  await ui.button("Upload and add").click();
  await expect(page.getByRole("progressbar", { name: /castle\.zip/ })).toBeVisible();
  await ui.tab("Overview").click();
  await expect(ui.heading("Right now")).toBeVisible();
  await page.goBack();
  await expect(page.getByRole("progressbar", { name: /castle\.zip/ })).toBeVisible();
  await ui.link("Hosts").click();
  await expect(ui.heading("Hosts")).toBeVisible();
  answer();
  await expect(ui.text("castle.zip was not added. This is not a data pack.")).toBeVisible();
  await ui.link("Open the page").click();
  await expect(page.getByText("castle.zip was not added", { exact: true })).toBeVisible();
  // The message is gone, because the page says it now.
  await expect(ui.text("castle.zip was not added")).toHaveCount(1);
});

test("goes on with the upload of an archive on other pages", async ({ ui, page }) => {
  let go = () => {};
  const held = new Promise<void>((done) => { go = done; });
  await page.route("**/uploads/**", async (route) => { await held; await route.continue(); });
  await ui.enter("/import");
  await ui.field("Host").selectOption("host-a");
  await ui.field("Archive").setInputFiles({ name: "world.zip", mimeType: "application/zip", buffer: Buffer.alloc(300_000) });
  await ui.button("Continue").click();
  await ui.button("Start upload").click();
  await expect(ui.button("Pause")).toBeVisible();
  await ui.link("Hosts").click();
  go();
  await expect(ui.text("world.zip is uploaded.")).toBeVisible();
  await ui.link("Go on").click();
  await expect(ui.heading("What was found")).toBeVisible();
});

test("keeps the account in view on a tablet on its side", async ({ ui, page }) => {
  await page.setViewportSize({ width: 1080, height: 690 });
  await ui.enter("/servers");
  await expect(ui.button("Account: admin")).toBeInViewport({ ratio: 1 });
  await ui.link("Settings").click();
  await expect(ui.heading("Settings")).toBeVisible();
  await expect(ui.button("Account: admin")).toBeInViewport({ ratio: 1 });
  await page.setViewportSize({ width: 810, height: 600 });
  await ui.button("Open menu").click();
  await expect(ui.button("Account: admin")).toBeInViewport({ ratio: 1 });
});

test("says how players join once a server for both editions is up", async ({ ui }) => {
  await ui.enter("/deploy");
  await ui.choice(/^Java and Bedrock/).check();
  await ui.field("Name").fill("family");
  await ui.button("Continue").click();
  await ui.field("Port for Java").fill("25570"); // main-proxy has the usual one on this host
  await ui.choice(/host-a/).check();
  await ui.field("Address for Bedrock players").fill("play.example.com");
  await ui.check(/Show it to Xbox/).check();
  await ui.button("Continue").click();
  await ui.button("Continue").click();
  await ui.check(/Minecraft EULA/).check();
  await ui.button("Deploy").click();
  await expect(ui.text("Everything is done.")).toBeVisible();
  await expect(ui.field("Address for Java players")).toContainText(":25570");
  await expect(ui.field("Address for Bedrock players")).toContainText("play.example.com");
  await expect(ui.link("Sign in for consoles")).toBeVisible();
  await ui.link("Open family").click();
  await expect(ui.heading("family")).toBeVisible();
});

test("points at what is missing", async ({ ui, page }) => {
  await ui.enter("/deploy");
  await ui.button("Continue").click();
  await expect(ui.choice(/^Paper 1.21.4/)).toBeVisible();
  expect(await page.evaluate(() => (document.activeElement as HTMLInputElement).type)).toBe("radio");
  await ui.choice(/^Paper 1.21.4/).check();
  await ui.field("Name").fill("lobby");
  await ui.button("Continue").click();
  await expect(ui.field("Name")).toBeFocused();
  await ui.open("/import");
  await ui.button("Continue").click();
  await expect(ui.field("Host")).toBeFocused();
});

test("gives the focus back after a dialog", async ({ ui, page }) => {
  await ui.enter("/servers");
  await ui.button("Stop lobby").focus();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("dialog")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(ui.button("Stop lobby")).toBeFocused();
  await ui.open(lobby);
  await ui.button("More actions for lobby").focus();
  await page.keyboard.press("Enter");
  await page.getByRole("menuitem", { name: "Force kill" }).press("Enter");
  await expect(page.getByRole("dialog")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(ui.button("More actions for lobby")).toBeFocused();
});

test("keeps a dialog and what was entered after a click outside it", async ({ ui, page }) => {
  await ui.enter("/users");
  await ui.button("New user").click();
  await ui.field("User name").fill("robin");
  await page.mouse.click(5, 5);
  // Closing would take a moment, so a second click proves that the dialog took the first one.
  await ui.dialog("New user").getByRole("heading", { name: "New user" }).click();
  await expect(ui.field("User name")).toHaveValue("robin");
  await ui.button("Close").click();
  await expect(page.getByRole("dialog")).toBeHidden();
});

test("searches a long list of servers", async ({ ui, page }) => {
  await page.route("**/api/v1/instances", async (route) => {
    const response = await route.fetch();
    const { items } = await response.json() as { items: { id: string; name: string; state: string; kind: string }[] };
    const more = Array.from({ length: 8 }, (_, n) => ({ ...items.find((i) => i.kind === "server")!, id: crypto.randomUUID(), name: `event-${n}`, state: n === 3 ? "crashed" : "running" }));
    await route.fulfill({ response, json: { items: [...items, ...more] } });
  });
  await ui.enter("/servers");
  await ui.field("Search servers").fill("event");
  await expect(ui.row(/^event-/)).toHaveCount(8);
  await expect(ui.row(/^lobby/)).toBeHidden();
  await ui.field("Status").selectOption("Has a problem");
  await expect(ui.row(/^event-/)).toHaveCount(1);
  await ui.field("Search servers").fill("nothing");
  await expect(ui.text("No server matches")).toBeVisible();
});

test("puts the content before the filters on a phone", async ({ ui, page }) => {
  await page.setViewportSize({ width: 390, height: 664 });
  await ui.enter(`${lobby}/logs`);
  await expect(page.getByRole("log")).toBeInViewport();
  await expect(ui.field("Find text")).toBeHidden();
  await ui.button("Search and filter").click();
  await ui.field("Find text").fill("joined");
  await ui.button("Search").click();
  await expect(ui.button("Search and filter (on)")).toBeVisible();
  await ui.open("/servers");
  const card = await ui.row(/^lobby/).boundingBox();
  expect(card!.height).toBeLessThan(180);
});

test("says why the player lists cannot be changed for a moment", async ({ ui }) => {
  await ui.enter(`${lobby}/players`);
  await expect(ui.field("Player name").first()).toBeEnabled();
  await ui.holdJobs(true);
  await ui.button("Restart").click();
  await ui.dialog("Restart lobby?").getByRole("button", { name: "Restart" }).click();
  await expect(ui.text("The server is busy with another change")).toBeVisible();
  await expect(ui.text("Start the server to change")).toBeHidden();
});

test("offers the address to copy, and says when it is missing", async ({ ui, page }) => {
  await ui.enter("/deploy");
  await ui.choice(/^Bedrock/).check();
  await ui.field("Name").fill("pocket");
  await ui.button("Continue").click();
  await ui.choice(/host-a/).check();
  await ui.button("Continue").click();
  await ui.button("Continue").click();
  await ui.check(/Minecraft EULA/).check();
  await ui.button("Deploy").click();
  await expect(ui.button("Copy address for players")).toBeVisible();
  const host = await page.evaluate(async (id) => (await fetch(`/api/v1/hosts/${id}`)).json(), ids.hostA);
  await page.route(`**/hosts/${ids.hostA}`, (route) => route.fulfill({
    json: { ...host, agent_address: host.private_address, network: { ...host.network, behind_firewall: true } },
  }));
  await ui.open(new URL(page.url()).pathname);
  await expect(ui.text("The address for players is missing")).toBeVisible();
  await ui.link("Open settings").click();
  await expect(ui.field(/^Address for players/)).toBeVisible();
});

test("has fields on a phone that Safari does not zoom in on", async ({ ui, page }) => {
  await page.setViewportSize({ width: 390, height: 664 });
  await ui.enter("/deploy");
  expect(await ui.field("Name").evaluate((e) => parseFloat(getComputedStyle(e).fontSize))).toBeGreaterThanOrEqual(16);
  await ui.open(`${lobby}/logs`);
  expect(await ui.field("Command").evaluate((e) => parseFloat(getComputedStyle(e).fontSize))).toBeGreaterThanOrEqual(16);
  await ui.open(`${lobby}/files?file=server.properties`);
  const editor = page.locator(".cm-editor").first();
  await expect(editor).toBeVisible();
  expect(await editor.evaluate((e) => parseFloat(getComputedStyle(e).fontSize))).toBeGreaterThanOrEqual(16);
});

test("has room for the finger on the mark for updates", async ({ ui, page }) => {
  await ui.enter("/servers");
  const mark = page.getByRole("link", { name: /^Updates for/ }).first();
  const box = (await mark.boundingBox())!;
  await page.mouse.click(box.x + box.width + 10, box.y + box.height + 6);
  await expect(ui.heading("Updates")).toBeVisible();
});
