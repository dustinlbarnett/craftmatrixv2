import AxeBuilder from "@axe-core/playwright";
import { expect, ids, test } from "./console";

const lobby = `/servers/${ids.lobby}`;
const pages = [
  "/", "/servers", lobby, `${lobby}/performance`, `${lobby}/logs`, `${lobby}/customizations`, `${lobby}/plugins`, `${lobby}/packs`, `${lobby}/packs?view=resource-pack`, `${lobby}/map`, `${lobby}/players`, `${lobby}/settings`, `${lobby}/files`, `${lobby}/files?path=plugins/Demo`, `${lobby}/files?view=settings`, `${lobby}/files?file=bukkit.yml`, `${lobby}/files?file=server.properties`, `${lobby}/backups`, `${lobby}/backups?backup=${ids.lobbyBackup}`, `${lobby}/backups?backup=${ids.lobbyBackup}&path=plugins/Demo`,
  `/servers/${ids.proxy}/proxy`, "/browse/plugins", "/browse/mods", "/browse/server-mods", "/browse/server-modpacks", "/browse/modpacks", "/browse/resource-packs", "/browse/shaders", "/browse/skins", "/browse/customization", "/browse/bedrock-worlds", "/browse/addons", "/browse/worlds", "/browse/servers", "/hosts", `/hosts/${ids.hostA}`, "/hosts/new", "/updates", "/deploy", "/import", "/groups", "/players", "/activity", "/alerts", "/logs", "/data", "/templates", "/users", "/audit", "/settings", "/account", "/about", "/guide.html", "/licenses.html",
];

for (const mode of ["light", "dark"] as const) {
  test(`every screen is accessible in ${mode} mode`, async ({ ui, page }) => {
    test.setTimeout(90_000);
    await page.emulateMedia({ colorScheme: mode, reducedMotion: "reduce" });
    await ui.signIn();
    for (const path of pages) {
      await ui.open(path);
      await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
      await page.waitForLoadState("load");
      await expect(page.getByRole("status").filter({ hasText: /Loading|Reading/ })).toHaveCount(0);
      const { violations } = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"]).analyze();
      expect.soft(violations.map((v) => `${path}: ${v.id} ${v.nodes.slice(0, 3).map((n) => `${n.target} ${n.failureSummary?.split("\n")[1]}`).join("; ")}`)).toEqual([]);
    }
  });
}

test("every screen fits a phone", async ({ ui, page }) => {
  test.setTimeout(60_000);
  await page.setViewportSize({ width: 375, height: 800 });
  await ui.signIn();
  for (const path of pages) {
    await ui.open(path);
    await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
    await expect(page.getByRole("status").filter({ hasText: /Loading|Reading/ })).toHaveCount(0);
    expect.soft(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth), path).toBeLessThanOrEqual(0);
  }
});

test("charts fit a phone from the first moment", async ({ ui, page }) => {
  await page.setViewportSize({ width: 375, height: 800 });
  await page.addInitScript(() => {
    window.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} }; // one that never reports
  });
  await ui.signIn();
  await ui.open(`${lobby}/performance`);
  await expect(page.getByRole("img", { name: /^CPU/ })).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
});

test("the person chooses light or dark mode, or that of the device", async ({ ui, page, theme }) => {
  test.skip(theme !== "default", "the second theme has one mode");
  const ground = (color: string) => expect(page.locator("body")).toHaveCSS("background-color", color);
  const [light, dark] = ["rgb(243, 245, 248)", "rgb(15, 18, 22)"];
  await page.emulateMedia({ colorScheme: "light" });
  await ui.enter("/servers");
  await expect(ui.choice("Match device")).toBeChecked();
  await ground(light);
  await ui.choice("Dark mode").check();
  await ground(dark);

  await ui.open("/hosts");
  await expect(ui.choice("Dark mode")).toBeChecked();
  await ground(dark);

  await page.emulateMedia({ colorScheme: "dark" });
  await ui.choice("Light mode").check();
  await ground(light);
  await ui.choice("Match device").check();
  await ground(dark);
  await page.emulateMedia({ colorScheme: "light" });
  await ground(light);
});

test("the choice of dark mode counts in every tab, and before the console has loaded", async ({ ui, page, theme }) => {
  test.skip(theme !== "default", "the second theme has one mode");
  await page.emulateMedia({ colorScheme: "light" });
  await ui.enter("/servers");
  const other = await page.context().newPage();
  await other.goto("/hosts");
  await other.getByRole("radio", { name: "Dark mode" }).check();
  await expect(ui.choice("Dark mode")).toBeChecked();
  await expect(page.locator("html")).toHaveAttribute("data-mode", "dark");

  await other.route("**/assets/*.js", (route) => route.abort());
  await other.reload();
  await expect(other.locator("html")).toHaveAttribute("data-mode", "dark");
});

const biomes = ["Forest", "Desert", "Cherry grove", "Ocean", "Ice spikes", "Crimson forest", "Warped forest", "The End"];

test("the person picks a color theme, which stays", async ({ ui, page, theme }) => {
  test.skip(theme !== "default", "it starts from the default theme");
  await page.emulateMedia({ colorScheme: "light" });
  await ui.enter("/servers");
  await ui.menu("Account: admin", "Color theme");
  await expect(ui.choice("CraftMatrix")).toBeChecked();
  await ui.choice("Ocean").check();
  await expect(page.locator("body")).toHaveCSS("background-color", "rgb(236, 244, 249)");
  await ui.choice("Dark mode").check();
  await expect(page.locator("body")).toHaveCSS("background-color", "rgb(8, 18, 25)");
  await ui.open("/hosts");
  await expect(page.locator("html")).toHaveAttribute("data-theme", "ocean");
  await ui.open("/account");
  await expect(ui.choice("Ocean")).toBeChecked();
  await ui.choice("CraftMatrix").check();
  await expect(page.locator("body")).toHaveCSS("background-color", "rgb(15, 18, 22)");
});

for (const mode of ["Light mode", "Dark mode"]) {
  test(`every color theme is readable: ${mode}`, async ({ ui, page, theme }) => {
    test.skip(theme !== "default", "it goes through the themes itself");
    test.setTimeout(90_000);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await ui.enter("/account");
    await ui.choice(mode).check();
    for (const biome of [...biomes, "CraftMatrix"]) {
      await ui.open("/account");
      await ui.choice(new RegExp(`^${biome}$`)).check();
      for (const path of ["/account", "/", "/servers", lobby, `${lobby}/logs`, `${lobby}/files?file=bukkit.yml`]) {
        await ui.open(path);
        await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
        await expect(page.getByRole("status").filter({ hasText: /Loading|Reading/ })).toHaveCount(0);
        const { violations } = await new AxeBuilder({ page }).withRules(["color-contrast"]).analyze();
        expect.soft(violations.flatMap((v) => v.nodes.map((n) => `${biome} ${path}: ${n.target} ${n.failureSummary?.split("\n")[1]}`))).toEqual([]);
      }
    }
  });
}

test("the choice of mode is in the menu of a phone", async ({ ui, page }) => {
  await page.setViewportSize({ width: 375, height: 800 });
  await ui.enter("/servers");
  await ui.button("Open menu").click();
  await ui.choice("Dark mode").check();
  await expect(page.locator("html")).toHaveAttribute("data-mode", "dark");
});

test("dialogs, menus and wizard steps are accessible", async ({ ui, page }) => {
  await page.emulateMedia({ reducedMotion: "reduce" });
  const check = async () => {
    // An open dialog hides the page behind it and keeps the focus, which axe cannot see. That is tested below.
    const { violations } = await new AxeBuilder({ page }).disableRules("aria-hidden-focus").withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"]).analyze();
    expect.soft(violations.map((v) => `${v.id} ${v.nodes[0]?.target}`)).toEqual([]);
  };
  await ui.enter(lobby);
  await ui.button("More actions for lobby").click();
  await check();
  await page.getByRole("menuitem", { name: "Force kill" }).click();
  await check();
  const dialog = ui.dialog("Force kill lobby?");
  for (let i = 0; i < 6; i++) {
    await page.keyboard.press("Tab");
    await expect(dialog.locator(":focus")).toHaveCount(1);
  }
  await page.keyboard.press("Escape");
  await expect(dialog).toBeHidden();
  await ui.open("/deploy");
  await ui.choice(/^Paper/).check();
  await ui.field("Name").fill("creative");
  await ui.button("Continue").click();
  await expect(ui.choice(/host-b/)).toBeVisible();
  await ui.field("Proxy").selectOption("main-proxy");
  await check();
  await ui.open("/groups");
  await ui.button("Edit Everything").click();
  await check();
});
