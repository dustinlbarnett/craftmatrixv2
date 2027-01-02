import { expect, ids, test, type Console } from "./console";

const map = `/servers/${ids.survival}/map`;

async function turnOn(ui: Console, name = "survival") {
  await ui.button("Turn on map").click();
  await ui.check(/^I accept the Minecraft EULA/).check();
  await ui.button("Turn on").click();
  await expect(ui.page.getByRole("group", { name: /^Map of Overworld/ })).toBeVisible();
  await expect(ui.page.getByRole("dialog"), name).toHaveCount(0);
}

test("shows the world with its players, and turns the map off again", async ({ ui, page }) => {
  const asked: URL[] = [];
  page.on("response", (r) => { if (r.url().includes("/map/tile") && r.status() === 200) asked.push(new URL(r.url())); });
  await ui.enter(`/servers/${ids.survival}`);
  await ui.tab("Map").click();
  await expect(ui.text("The map is off.")).toBeVisible();
  await turnOn(ui);

  const world = page.getByRole("group", { name: /^Map of/ });
  await expect(ui.row(/^Alex Overworld/)).toBeVisible();
  await expect(world.getByText("Alex")).toBeVisible();
  await expect.poll(() => asked.length).toBeGreaterThan(0);
  // The middle of the picture has a color, so the tile was drawn.
  const painted = () => page.locator("canvas").evaluate((c: HTMLCanvasElement) => c.getContext("2d")!.getImageData(c.width / 2, c.height / 2, 1, 1).data[3]);
  await expect.poll(painted).toBe(255);

  // Far away, one picture shows more of the world.
  for (let n = 0; n < 4; n++) await ui.button("Zoom out").click();
  await expect.poll(() => asked.at(-1)!.searchParams.get("level")).toBe("3");
  await world.focus();
  for (let n = 0; n < 8; n++) await page.keyboard.press("+");

  await ui.button("Show Notch on the map").click();
  await expect(page.getByRole("group", { name: /^Map of Nether/ }).getByText("Notch")).toBeVisible();
  await expect(world.getByText("Alex")).toHaveCount(0);
  await ui.button("The End").click();
  await expect(world.getByRole("status")).toHaveText(/^Nothing is drawn here yet/);

  await ui.open(`/servers/${ids.survival}/plugins`);
  await expect(ui.row(/^BlueMap Draws the map of this server/)).toBeVisible();
  await ui.open(map);
  await ui.button("Turn off map").click();
  await ui.button("Turn off").click();
  await expect(ui.text("The map is off.")).toBeVisible();
});

test("the map follows a mouse", async ({ ui, page }) => {
  await ui.enter(map);
  await turnOn(ui);
  const world = page.getByRole("group", { name: /^Map of/ });
  const name = world.getByText("Alex");
  const from = (await name.boundingBox())!;
  const box = (await world.boundingBox())!;
  const middle = { x: box.x + box.width / 2, y: box.y + box.height / 2 };
  await page.mouse.move(middle.x, middle.y);
  await page.mouse.down();
  await page.mouse.move(middle.x + 120, middle.y + 60, { steps: 4 });
  await page.mouse.up();
  // Alex walks a few blocks in the meantime.
  await expect.poll(async () => Math.abs((await name.boundingBox())!.x - from.x - 120)).toBeLessThan(25);
  const scrolled = () => page.evaluate(() => scrollY);
  const before = await scrolled();
  await page.mouse.wheel(0, 400);
  await expect(world.getByText(/^-?\d+, -?\d+$/)).toBeVisible();
  expect(await scrolled()).toBe(before);
});

test("an operator sees the map but cannot turn it on, and a viewer has none", async ({ ui }) => {
  await ui.enter(map, "operator");
  await expect(ui.text("The map is off.")).toBeVisible();
  await expect(ui.button("Turn on map")).toHaveCount(0);
  await ui.enter(`/servers/${ids.survival}`, "viewer");
  await expect(ui.tab("Performance")).toBeVisible();
  await expect(ui.tab("Map")).toHaveCount(0);
  await ui.enter(`/servers/${ids.proxy}`);
  await expect(ui.tab("Map")).toHaveCount(0);
});
