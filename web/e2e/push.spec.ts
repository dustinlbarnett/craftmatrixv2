import type { Page } from "@playwright/test";
import { expect, ids, test } from "./console";

/** Stands in for the browser's push service, which tests cannot reach. */
async function standIn(page: Page) {
  await page.addInitScript(() => {
    let current: unknown = null;
    PushManager.prototype.getSubscription = async () => current as PushSubscription | null;
    PushManager.prototype.subscribe = async (options) => {
      const key = options!.applicationServerKey as Uint8Array<ArrayBuffer>;
      const endpoint = "https://push.example/1";
      current = {
        endpoint, options: { applicationServerKey: key.buffer }, unsubscribe: async () => { current = null; return true; },
        toJSON: () => ({ endpoint, keys: { p256dh: "A".repeat(87), auth: "A".repeat(22) } }),
      };
      return current as PushSubscription;
    };
    Notification.requestPermission = async () => "granted";
  });
}

// The small browser that tests normally use refuses all notifications.
test.use({ channel: "chromium", serviceWorkers: "allow", permissions: ["notifications"] });

test("turns alerts on for this device, and off when signing out", async ({ ui, page }) => {
  await standIn(page);
  await ui.enter("/alerts", "operator");
  await ui.button("Turn on").click();
  const list = page.getByRole("list", { name: "Your devices" });
  await expect(list).toContainText("Chrome on Windows (this device)");
  await expect(list).toContainText("Everything");
  await ui.button("Edit Chrome on Windows").click();
  await ui.field("Name").fill("Desk");
  await ui.check("Failures").uncheck();
  await ui.button("Save").click();
  await expect(list).toContainText("Desk (this device)");
  await expect(list).toContainText("Only offline and performance");
  await ui.menu("Account: operator", "Sign out");
  await expect(page).toHaveURL(/sign-in/);
  expect(await page.evaluate(async () => (await (await navigator.serviceWorker.ready).pushManager.getSubscription()) ?? localStorage.getItem("craftmatrix.push"))).toBeNull();
});

test("a message becomes a notification that opens its page", async ({ ui, page }) => {
  await ui.enter("/servers");
  await page.waitForFunction(() => navigator.serviceWorker.controller);
  const devtools = await page.context().newCDPSession(page);
  const found = new Promise<string>((done) => devtools.on("ServiceWorker.workerRegistrationUpdated", ({ registrations }) => registrations[0] && done(registrations[0].registrationId)));
  await devtools.send("ServiceWorker.enable");
  // Reading the notifications while Chrome is about to show one can lose it, so this waits first.
  const worker = page.context().serviceWorkers()[0]!;
  await worker.evaluate(() => {
    const scope = self as unknown as { registration: ServiceWorkerRegistration; done: number };
    const show = scope.registration.showNotification.bind(scope.registration);
    scope.done = 0;
    scope.registration.showNotification = async (...what) => { await show(...what); scope.done++; };
  });
  const done = () => worker.evaluate(() => (self as unknown as { done: number }).done);
  const link = `/hosts/${ids.hostA}`;
  const origin = new URL(page.url()).origin;
  const shown = () => page.evaluate(async () => (await (await navigator.serviceWorker.ready).getNotifications()).map((n) => [n.title, n.body, n.tag, n.data.link]));
  await devtools.send("ServiceWorker.deliverPushMessage", { origin, registrationId: await found, data: JSON.stringify({ title: "host-a is offline", body: "Look", link, tag: "1", time: new Date().toISOString() }) });
  await expect.poll(done).toBe(1);
  expect(await shown()).toEqual([["host-a is offline", "Look", "1", link]]);
  await devtools.send("ServiceWorker.deliverPushMessage", { origin, registrationId: await found, data: "not JSON" });
  await expect.poll(done).toBe(2);
  expect((await shown()).map((n) => n[0]).sort()).toEqual(["CraftMatrix has an alert", "host-a is offline"]);

  await worker.evaluate(async () => {
    const scope = self as unknown as { registration: ServiceWorkerRegistration; clients: { matchAll: () => Promise<{ focus: () => Promise<void> }[]> } };
    const [open] = await scope.clients.matchAll();
    open!.focus = async () => {}; // only a real click may do that
    scope.clients.matchAll = async () => [open!];
    const [notification] = await scope.registration.getNotifications({ tag: "1" });
    dispatchEvent(new (self as unknown as { NotificationEvent: new (type: string, init: object) => Event }).NotificationEvent("notificationclick", { notification }));
  });
  await expect(ui.heading("host-a")).toBeVisible();
});
