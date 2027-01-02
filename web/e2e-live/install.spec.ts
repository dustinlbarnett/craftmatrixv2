import { readFileSync } from "node:fs";
import { expect, test, type Page } from "@playwright/test";
import { Console } from "../e2e/console";
import { addressOf, codeFor, onHost, ping, run } from "./lab";

// Follows the install guide from the first sign-in to a removed host. The
// control plane was installed by deploy/test/run.sh, and both hosts are clean.
test.describe.configure({ mode: "serial" });

const password = "correct horse battery";
let page: Page;
let ui: Console;
let key = "";
const problems: string[] = [];

test.beforeAll(async ({ browser, contextOptions, baseURL }) => {
  // This browser does not trust the machine's own certificate, so the service worker could not be used anyway.
  page = await (await browser.newContext({ ...contextOptions, baseURL, serviceWorkers: "block" })).newPage();
  page.on("pageerror", (e) => problems.push(e.message));
  // A blocked file or style would show up here, too. The network changes because
  // Docker runs on the same machine as this browser, not because of the console.
  page.on("console", (m) => m.type() === "error" && !/status of 4\d\d|ERR_NETWORK_CHANGED/.test(m.text()) && problems.push(m.text()));
  page.on("response", (r) => r.status() >= 500 && problems.push(`${r.status()} ${r.url()}`));
  ui = new Console(page, "default");
});

// eslint-disable-next-line no-empty-pattern -- Playwright wants a pattern here
test.afterEach(async ({}, info) => {
  if (info.status !== info.expectedStatus) await page.screenshot({ path: info.outputPath("page.png"), fullPage: true });
  expect(problems).toEqual([]);
});

const running = (name: string) => expect(page.getByRole("row", { name: new RegExp(`^${name} .*Running`) })).toBeVisible({ timeout: 5 * 60_000 });

/** Opens a tab of the server on screen. The main menu has links of the same names. */
const openTab = (name: string) => page.getByRole("navigation", { name: "Sections" }).getByRole("link", { name, exact: true }).click();

async function signIn() {
  await ui.field("User name").fill("dustin");
  await ui.field("Password").fill(password);
  // Like a person, press again if the network changed at that moment.
  await expect(async () => {
    if (!(await ui.field("6-digit code").isVisible())) await ui.button("Continue").click({ timeout: 2_000 });
    await expect(ui.field("6-digit code")).toBeVisible({ timeout: 5_000 });
  }).toPass({ timeout: 60_000 });
  // A code works once, so wait for one that was not used yet.
  const used = codeFor(key);
  await expect.poll(() => codeFor(key), { timeout: 35_000 }).not.toBe(used);
  await ui.field("6-digit code").fill(codeFor(key));
  await ui.button("Sign in").click();
}

test("the installer's token creates the first admin", async () => {
  const token = /first admin: (\S+)/.exec(await run("./craftmatrix", ["token"]))![1]!;
  await page.goto("/");
  await ui.field("Setup token").fill(token);
  await ui.field("User name").fill("dustin");
  await ui.field("New password").fill(password);
  await ui.button("Create account").click();
  await expect(ui.heading("Sign in")).toBeVisible();
  await ui.field("User name").fill("dustin");
  await ui.field("Password").fill(password);
  await ui.button("Continue").click();
  key = (await page.getByRole("figure", { name: "Key to type instead" }).locator("pre").textContent())!;
  await ui.field("6-digit code from the app").fill(codeFor(key));
  await ui.button("Turn on").click();
  await ui.check("I saved these codes somewhere safe").check();
  await ui.button("Go to the console").click();
  await expect(ui.heading("Servers")).toBeVisible();
  expect(await run("./craftmatrix", ["token"])).toContain("exists already");
});

test("the console opens the guide of this version", async () => {
  await page.goto("/hosts/new");
  const guide = page.waitForEvent("popup");
  await ui.link("install guide").click();
  const opened = await guide;
  await expect(opened.getByRole("heading", { name: "Add a game host" })).toBeInViewport();
  await opened.close();
});

for (const [host, engine, port, address] of [["one", "docker", "19443", "10.98.0.10"], ["two", "podman", "29443", "10.98.0.20"]] as const) {
  test(`one command connects a clean host with ${engine}`, async () => {
    await page.goto("/hosts");
    await ui.link("Add host").first().click();
    await ui.field("Name").fill(host);
    await ui.field("Address").fill(new URL(test.info().project.use.baseURL!).hostname);
    await ui.field("Agent port").fill(port);
    await ui.choice(/Yes, use it/).check();
    await ui.field("Private address of this host (optional)").fill(address);
    await ui.button("Continue").click();
    const command = (await page.getByRole("figure", { name: "Install command" }).locator("pre").textContent())!;
    const token = (await page.getByRole("figure", { name: "One-time token" }).locator("pre").textContent())!;
    // A person answers these questions at the terminal.
    const answers = ` --yes --engine ${engine} --subnet 10.98.0.0/24`;
    const out = await onHost(host, `cd /root && ${command.replace("sudo ", "")}${answers}`, `${token}\n`);
    expect(out).toContain("Connected.");
    await expect(ui.text(`${host} is connected`)).toBeVisible();
    await ui.link("Open host").click();
    await expect(page.getByRole("list", { name: "Agent checks" })).toContainText("Firewall");
    await expect(page.getByRole("list", { name: "Agent checks" })).not.toContainText("Problem");
    await expect(ui.text(engine === "docker" ? /^Docker / : /^Podman .*rootless/).first()).toBeVisible();
    await expect(ui.text("There is a newer agent")).toBeHidden();
    await run("deploy/test/hosts.sh", ["load", host]);
  });
}

async function deploy(template: RegExp, name: string, host: string, join: () => Promise<void>) {
  await page.goto("/deploy");
  await ui.choice(template).check();
  await ui.field("Name").fill(name);
  await ui.button("Continue").click();
  await join();
  await ui.field("Memory").fill("1024");
  await ui.choice(new RegExp(`^${host}`)).check();
  await ui.button("Continue").click();
  await ui.button("Continue").click();
  if (!template.source.includes("Velocity")) await ui.check(/Minecraft EULA/).check();
  await ui.button("Deploy").click();
}

test("deploys a proxy, a server beside it and one on the other host", async () => {
  await deploy(/^Velocity/, "main-proxy", "one", () => ui.field("Port").fill("25565"));
  await expect(ui.heading("main-proxy")).toBeVisible();
  await page.goto("/servers");
  await running("main-proxy");
  for (const [name, host] of [["lobby", "one"], ["survival", "two"]] as const) {
    await deploy(/^Paper/, name, host, async () => {
      await ui.field("Proxy").selectOption("main-proxy");
      await ui.check(/Players can land here/).check();
      await ui.check(/Restart main-proxy when the server is ready/).check();
    });
    await expect(ui.text("Everything is done.")).toBeVisible({ timeout: 6 * 60_000 });
  }
  await page.goto("/servers");
  for (const name of ["main-proxy", "lobby", "survival"]) await running(name);
  expect((await ping(await addressOf("one"), 25565)).players.max).toBeGreaterThan(0);
  await expect(ping(await addressOf("two"), 25600)).rejects.toThrow();
});

test("updates an outdated agent, and leaves its servers alone", async () => {
  // The agent also runs short-lived containers of its own, which have another label.
  const started = () => onHost("one", "docker inspect -f '{{.State.StartedAt}}' $(docker ps -q --filter label=craftmatrix.instance)");
  const before = await started();
  // The same program under an older version of the same length, as if it was installed a while ago.
  const version = (await onHost("one", "craftmatrix-agent version")).trim();
  const older = version.replace(/\d/, "0").replace(/\.\d/, ".0");
  expect(older).not.toBe(version);
  await onHost("one", `sed -i 's/${version.replaceAll(".", "\\.")}/${older}/g' /usr/local/bin/craftmatrix-agent && systemctl restart craftmatrix-net craftmatrix-agent`);
  expect((await onHost("one", "craftmatrix-agent version")).trim()).toBe(older);
  await page.goto("/hosts");
  await ui.link("one").click();
  await ui.button("Update agent").click({ timeout: 60_000 });
  await ui.dialog(/Update the agent/).getByRole("button", { name: "Update agent" }).click();
  await expect(ui.text(`Updating the agent to ${version}`)).toBeVisible();
  await expect(page.getByRole("definition").filter({ hasText: version })).toBeVisible({ timeout: 3 * 60_000 });
  await expect(ui.text("Updating the agent")).toBeHidden({ timeout: 60_000 });
  await expect(ui.text("The agent was not updated")).toBeHidden();
  expect((await onHost("one", "craftmatrix-agent version")).trim()).toBe(version);
  expect(await started()).toBe(before);
});

test("restarts, stops and starts a server", async () => {
  await page.goto("/servers");
  await ui.link("survival").click();
  await ui.button("Restart").click();
  await ui.dialog("Restart survival?").getByRole("button", { name: "Restart" }).click();
  await expect(page.getByRole("list", { name: "Steps" })).toBeVisible();
  await expect(ui.button("Stop")).toBeEnabled({ timeout: 4 * 60_000 });
  await ui.button("Stop").click();
  await ui.dialog("Stop survival?").getByRole("button", { name: "Stop" }).click();
  await expect(ui.button("Start")).toBeVisible({ timeout: 4 * 60_000 });
  await ui.button("Start").click();
  await expect(ui.button("Restart")).toBeEnabled({ timeout: 4 * 60_000 });
});

test("backs a running server up, and restores it", async () => {
  const server = page.url();
  await openTab("Backups");
  await ui.button("Back up now").click();
  await ui.field(/^Note/).fill("From the test");
  await ui.button("Back up").click();
  const made = ui.row(/From the test/);
  await expect(made.getByRole("button", { name: /^Restore/ })).toBeVisible({ timeout: 4 * 60_000 });
  await made.getByRole("button", { name: /^Restore/ }).click();
  await ui.field("Type survival to confirm").fill("survival");
  await ui.button("Replace the files").click();
  await expect(ui.text("Everything is done.")).toBeVisible({ timeout: 6 * 60_000 });
  await page.goto(server);
  await expect(ui.button("Restart")).toBeEnabled();
  await openTab("Backups");
  for (const row of [made, ui.row(/Before a restore/)]) {
    await row.getByRole("button", { name: /^Delete/ }).click();
    await ui.button("Delete for good").click();
    await expect(row).toBeHidden();
  }
});

test("changes settings, and shows files, logs and performance", async () => {
  await openTab("Settings");
  await ui.field("Welcome message (optional)").fill("Hello from the test");
  await ui.button("Save and restart now").click();
  const dialog = ui.dialog(/Restart survival/);
  await dialog.getByRole("button", { name: "Restart" }).click();
  // Its own button is off while it sends, and must not be taken for the one of the page.
  await expect(dialog).toBeHidden();
  await expect(ui.button("Restart")).toBeDisabled();
  await expect(ui.button("Restart")).toBeEnabled({ timeout: 4 * 60_000 });
  await openTab("Files");
  await ui.link("config").click();
  await expect(ui.link("paper-global.yml")).toBeVisible();
  await openTab("Console");
  await expect(page.getByRole("log", { name: "Log of survival" })).toContainText("[init]");
  await openTab("Performance");
  await expect(page.getByRole("img", { name: /^Memory over time/ })).toBeVisible({ timeout: 3 * 60_000 });
});

test("uploads, edits, downloads and deletes files", async () => {
  await openTab("Files");
  await ui.menu("New", "New folder");
  await ui.field("Name").fill("kits");
  await ui.button("Create folder").click();
  await expect(ui.text("This folder is empty")).toBeVisible();
  const large = Buffer.alloc(20 * 1024 * 1024, "0123456789abcdef-");
  const chooser = page.waitForEvent("filechooser");
  await ui.menu("Upload", "Upload files");
  await (await chooser).setFiles([{ name: "large.bin", mimeType: "application/octet-stream", buffer: large }, { name: "start.yml", mimeType: "text/plain", buffer: Buffer.from("kit: 1\n") }]);
  await expect(ui.text("Uploaded 2 files")).toBeVisible();
  const download = page.waitForEvent("download");
  await ui.menu("Actions for large.bin", "Download");
  expect(readFileSync(await (await download).path()).equals(large)).toBe(true);
  await ui.link("All files").click();
  const folder = page.waitForEvent("download");
  await ui.menu("Actions for kits", "Download as .zip");
  const archive = readFileSync(await (await folder).path());
  await ui.link("kits").click();
  const second = page.waitForEvent("filechooser");
  await ui.menu("Upload", "Upload files");
  await (await second).setFiles([{ name: "Copy.mcworld", mimeType: "application/octet-stream", buffer: archive }]);
  await expect(ui.text("Uploaded 1 file")).toBeVisible();
  await ui.menu("Actions for Copy.mcworld", "Unzip");
  await ui.button("Unzip").click();
  await ui.link("kits").last().click(); // Copy/kits, after the one in the path
  await expect(ui.row(/large\.bin/)).toContainText("20 MB");
  await ui.link("kits").first().click();
  await ui.link("start.yml").click();
  await ui.field("Text of kits/start.yml").fill("kit: 2");
  await ui.button("Save now").click();
  await expect(ui.button("Previous")).toBeVisible();
  await ui.link("All files").click();
  await ui.menu("Actions for kits", "Delete");
  await ui.field("Type kits to confirm").fill("kits");
  await ui.button("Delete").click();
  await expect(ui.link("kits")).toBeHidden();
  // The next test restarts the host, which could not answer an open list of files.
  await openTab("Overview");
});

test("servers come back after their host restarts", async () => {
  const id = new URL(page.url()).pathname.split("/")[2];
  const podman = "cd / && runuser -u craftmatrix -- env HOME=/var/lib/craftmatrix XDG_RUNTIME_DIR=/run/user/$(id -u craftmatrix) podman";
  const started = () => onHost("two", `${podman} inspect -f '{{.State.Running}} {{.State.StartedAt}}' cm-${id}`).catch(() => "");
  const before = await started();
  expect(before).toMatch(/^true /);
  await run("docker", ["restart", "-t", "120", "cm-e2e-two"]);
  await expect.poll(async () => { const now = await started(); return now.startsWith("true ") && now !== before; }, { timeout: 3 * 60_000 }).toBe(true);
  await page.goto("/servers");
  await running("survival");
});

test("a backup restores the control plane, and hosts reconnect", async () => {
  await run("./craftmatrix", ["backup", "backups/e2e.tar.gz"]);
  await page.goto("about:blank"); // an open page would report that the console is gone
  await run("./craftmatrix", ["uninstall", "--yes", "--delete-data"]);
  expect((await ping(await addressOf("one"), 25565)).players.max).toBeGreaterThan(0);
  await run("./craftmatrix", ["restore", "backups/e2e.tar.gz", "--yes"]);
  await page.context().clearCookies();
  await page.goto("/servers");
  await signIn();
  for (const name of ["main-proxy", "lobby", "survival"]) await running(name);
});

async function remove(name: string, proxy: boolean) {
  await page.goto("/servers");
  await ui.link(name).click();
  await ui.menu(`More actions for ${name}`, "Remove server");
  await ui.field(`Type ${name} to confirm`).fill(name);
  if (proxy) await ui.check(/Also restart main-proxy/).check();
  await ui.button("Remove server").click();
  await expect(ui.row(new RegExp(`^${name}`))).toBeHidden({ timeout: 4 * 60_000 });
  await ui.link("Backups and data").click();
  await ui.button(`Delete ${name}`).click();
  await ui.field(`Type ${name} to confirm`).fill(name);
  await ui.button("Delete in 7 days").click();
  await deleteNow(name);
}

async function deleteNow(name: string) {
  await ui.button(`Delete ${name} now`).click();
  await ui.field(`Type ${name} to confirm`).fill(name);
  await ui.check(/cannot be undone/).check();
  await ui.button("Delete for good").click();
  await expect(page.getByRole("dialog")).toBeHidden(); // it hides the list, also when it shows an error
  await expect(ui.button(`Delete ${name} now`)).toBeHidden({ timeout: 2 * 60_000 });
}

test("copies a running server to the other host", async () => {
  await ui.link("lobby").click();
  await ui.menu("More actions for lobby", "Copy server");
  await ui.field("Name").fill("twin");
  await ui.choice(/^two/).check();
  await ui.choice(/^Directly/).check();
  await ui.field("Port").fill("25570");
  await ui.button("Copy server").click();
  await expect(ui.text("Everything is done.")).toBeVisible({ timeout: 6 * 60_000 });
  expect((await ping(await addressOf("two"), 25570)).players.max).toBeGreaterThan(0);
  await page.goto("/servers");
  for (const name of ["lobby", "twin"]) await running(name);
  await remove("twin", false);
});

test("moves a server and its files to the other host", async () => {
  await page.goto("/servers");
  await ui.link("survival").click();
  const server = page.url();
  await ui.menu("More actions for survival", "Move to another host");
  await ui.choice(/^one/).check();
  await ui.check(/Also restart main-proxy/).check();
  await ui.button("Move server").click();
  await expect(ui.text("Everything is done.")).toBeVisible({ timeout: 6 * 60_000 });
  await page.goto(server);
  await expect(ui.text(/ on one$/)).toBeVisible();
  await expect(ui.button("Restart")).toBeEnabled();
  // The editor only shows the first lines, so look at the file itself.
  const id = new URL(server).pathname.split("/")[2];
  expect(await onHost("one", `docker exec cm-${id} cat /data/server.properties`)).toContain("Hello from the test");
  await ui.link("Backups and data").click();
  await deleteNow("survival"); // what it left on the old host
});

test("removes a server but keeps its world, then deletes that", async () => {
  await remove("survival", true);
});

test("removes an empty host, and its agent", async () => {
  await page.goto("/hosts");
  await ui.link("two").click();
  await ui.menu("More actions for two", "Remove host");
  await ui.button("Remove host").click();
  await expect(ui.link("two")).toBeHidden();
  await onHost("two", "craftmatrix-agent uninstall --yes --delete-data && test ! -e /etc/craftmatrix");
});
