import AxeBuilder from "@axe-core/playwright";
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
