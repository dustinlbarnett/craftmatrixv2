import { expect, ids, test } from "./console";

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
  // The form is new, so it starts at the first step.
  await expect(ui.field("Name")).toHaveValue("");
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
