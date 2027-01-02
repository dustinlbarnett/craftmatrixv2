import { expect, ids, test } from "./console";

test("the name in the corner leads to the numbers, the version and what is new", async ({ ui, page }) => {
  await ui.enter("/hosts");
  await ui.link("CraftMatrix").click();
  await expect(ui.heading("Home")).toBeVisible();
  await expect(page).toHaveURL(/\/(\?.*)?$/);

  const numbers = page.getByRole("list", { name: "Numbers" });
  await expect(numbers.getByRole("link", { name: "Servers 2 2 running" })).toBeVisible();
  await expect(numbers.getByRole("link", { name: "Proxies 1 1 running" })).toBeVisible();
  await expect(numbers.getByRole("link", { name: /^Players online \d+ On / })).toBeVisible();
  await expect(numbers.getByRole("link", { name: "Hosts 2 2 online" })).toBeVisible();
  await expect(page.getByRole("definition").filter({ hasText: "0.1.0-mock" })).toBeVisible();
  await expect(ui.link("Version 0.2.0 is available")).toHaveAttribute("href", "/updates");

  await expect(page.getByRole("heading", { level: 3 })).toHaveCount(2);
  await expect(ui.heading("December 25, 2026")).toBeHidden();
  await ui.button("Show older changes").click();
  await expect(ui.heading("December 25, 2026")).toBeVisible();

  // The numbers follow what happens.
  await ui.hostStatus(ids.hostB, "offline");
  await expect(numbers.getByRole("link", { name: "Hosts 2 1 offline" })).toBeVisible();
  await numbers.getByRole("link", { name: /^Hosts/ }).click();
  await expect(ui.heading("Hosts")).toBeVisible();
});

test("the name leads home on a phone too", async ({ ui, page }) => {
  await page.setViewportSize({ width: 375, height: 800 });
  await ui.enter("/servers", "viewer");
  await ui.link("CraftMatrix").click();
  await expect(ui.heading("Home")).toBeVisible();
});

test("someone with a single server only sees numbers about it", async ({ ui, page }) => {
  await ui.enter("/", "friend");
  const numbers = page.getByRole("list", { name: "Numbers" });
  await expect(numbers.getByRole("link", { name: "Servers 1 1 running" })).toBeVisible();
  await expect(numbers.getByRole("link", { name: /^(Hosts|Proxies)/ })).toHaveCount(0);
});

test("a number that cannot be read is not a zero", async ({ ui, page }) => {
  await page.route("**/api/v1/hosts", (route) => route.fulfill({ status: 400, json: { error: { code: "invalid", message: "No" } } }));
  await ui.enter("/");
  await expect(page.getByRole("link", { name: "Hosts - Could not be loaded" })).toBeVisible();
});
