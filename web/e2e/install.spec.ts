import AxeBuilder from "@axe-core/playwright";
import { devices } from "@playwright/test";
import { Console, expect, test } from "./console";

test.describe("with the service worker", () => {
  test.use({ serviceWorkers: "allow" });

  test("browsers can install the console as an app", async ({ ui, page }) => {
    await ui.enter("/servers");
    const devtools = await page.context().newCDPSession(page);
    expect((await devtools.send("Page.getAppManifest")).errors).toEqual([]);
    expect((await devtools.send("Page.getInstallabilityErrors")).installabilityErrors.map((e) => e.errorId).filter((e) => e !== "in-incognito")).toEqual([]);
    const manifest = await (await page.request.get("/manifest.webmanifest")).json();
    for (const { src, sizes } of [...manifest.icons, { src: "/apple-touch-icon.png", sizes: "180x180" }]) {
      const size = await page.evaluate(async (url) => {
        const image = await createImageBitmap(await (await fetch(url)).blob());
        return `${image.width}x${image.height}`;
      }, src);
      expect(size, src).toBe(sizes);
    }
  });

  test("the app says when there is no connection, and stores nothing else", async ({ ui, page }) => {
    await ui.enter("/servers");
    await expect(ui.heading("Servers")).toBeVisible();
    await page.waitForFunction(() => navigator.serviceWorker.controller);
    await page.context().setOffline(true);
    await page.goto("/hosts");
    await expect(ui.heading("No connection")).toBeVisible();
    const { violations } = await new AxeBuilder({ page }).analyze();
    expect(violations.map((v) => v.id)).toEqual([]);
    const stored = await page.evaluate(async () => {
      const caches = await Promise.all((await window.caches.keys()).map((name) => window.caches.open(name)));
      return (await Promise.all(caches.map((c) => c.keys()))).flat().map((r) => new URL(r.url).pathname);
    });
    expect(stored).toEqual(["/offline.html"]);

    await page.context().setOffline(false);
    await ui.link("Try again").click();
    await expect(ui.heading("Hosts")).toBeVisible();
    await ui.open("/hosts");
  });
});

test("an open app starts again when an update replaced its files", async ({ page, theme }) => {
  const ui = new Console(page, theme); // the missing file is an error on the page, until it starts again
  await ui.enter("/servers");
  let gone = 0;
  await page.route("**/assets/HostsPage-*.js", (route) => (gone++ ? route.continue() : route.fulfill({ status: 404 })));
  await ui.link("Hosts").click();
  await expect(ui.heading("Hosts")).toBeVisible();
  expect(gone).toBe(2);
});

test("the window has the color of the navigation", async ({ ui, page, theme }) => {
  test.skip(theme !== "default", "the second theme has one mode");
  await page.emulateMedia({ colorScheme: "light" });
  await ui.enter("/servers");
  const color = page.locator('meta[name="theme-color"]');
  await expect(color).toHaveAttribute("content", "rgb(27, 34, 48)");
  await ui.menu("Account: admin", "Dark");
  await expect(color).toHaveAttribute("content", "rgb(11, 14, 18)");
  await ui.menu("Account: admin", "Match device");
  await expect(color).toHaveAttribute("content", "rgb(27, 34, 48)");
  await page.emulateMedia({ colorScheme: "dark" });
  await expect(color).toHaveAttribute("content", "rgb(11, 14, 18)");
});

const offer = "Install CraftMatrix as an app";

for (const [name, steps] of [["iPhone 15", /Choose Share/], ["Pixel 7", /Open the browser's menu/]] as const) {
  test.describe(name, () => {
    const { userAgent, viewport, isMobile, hasTouch } = devices[name]!;
    test.use({ userAgent, viewport, isMobile, hasTouch });

    test("offers the app until the person says no", async ({ ui, page }) => {
      await ui.enter("/servers");
      await expect(ui.text(offer)).toBeVisible();
      await expect(ui.text(steps)).toBeVisible();
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
      const { violations } = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"]).analyze();
      expect(violations.map((v) => v.id)).toEqual([]);
      const guide = page.waitForEvent("popup");
      await ui.link("Show me how").click();
      await expect((await guide).getByRole("heading", { name: "Install the console as an app" })).toBeInViewport();

      await ui.button("Not now").click();
      await expect(ui.text(offer)).toBeHidden();
      await ui.open("/hosts");
      await expect(ui.heading("Hosts")).toBeVisible();
      await expect(ui.text(offer)).toBeHidden();
    });
  });
}

test.describe("Android", () => {
  test.use({ userAgent: devices["Pixel 7"]!.userAgent });

  test("opens the browser's install dialog", async ({ ui, page }) => {
    await ui.enter("/servers");
    await expect(ui.text(offer)).toBeVisible();
    await page.evaluate(() => {
      const event = new Event("beforeinstallprompt", { cancelable: true });
      dispatchEvent(Object.assign(event, { prompt: async () => { document.body.dataset.asked = String(event.defaultPrevented); } }));
    });
    await ui.button("Install").click();
    await expect(page.locator("body")).toHaveAttribute("data-asked", "true");
    await expect(ui.text(offer)).toBeHidden();
  });

  test("offers nothing inside the app", async ({ ui, page }) => {
    await page.addInitScript(() => {
      const real = window.matchMedia.bind(window);
      window.matchMedia = (query) => (query === "(display-mode: standalone)" ? { ...real(query), matches: true } : real(query));
    });
    await ui.enter("/servers");
    await expect(ui.heading("Servers")).toBeVisible();
    await expect(ui.text(offer)).toBeHidden();
  });
});

test("offers nothing on a computer", async ({ ui }) => {
  await ui.enter("/servers");
  await expect(ui.heading("Servers")).toBeVisible();
  await expect(ui.text(offer)).toBeHidden();
});
