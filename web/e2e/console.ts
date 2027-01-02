import { spawn } from "node:child_process";
import { once } from "node:events";
import { createServer } from "node:net";
import { fileURLToPath } from "node:url";
import { test as base, expect, type Page } from "@playwright/test";
import { preview } from "vite";
import { mockBinary } from "./setup";

export { expect };

/** Fixed ids of the mock's sample data. */
const id = (end: string) => `00000000-0000-4000-8000-${end.padStart(12, "0")}`;
export const ids = { hostA: id("a1"), hostB: id("b1"), proxy: id("301"), lobby: id("302"), survival: id("303"), schedule: id("501"), lobbyBackup: id("903"), paper: id("201") };
export const password = "mock-password";
/** `friend` is an admin of the server survival, and sees nothing else. */
type Role = "admin" | "operator" | "viewer" | "friend";

/**
 * A port that nothing uses. Linux gives outgoing connections ports from 32768
 * on, so one from there could be taken before a test listens on it. Each
 * worker has a range of its own.
 */
async function freePort(worker: number): Promise<number> {
  for (;;) {
    const port = 20_000 + (worker % 60) * 200 + Math.floor(Math.random() * 200);
    const server = createServer();
    const free = await new Promise<boolean>((done) => server.once("error", () => done(false)).listen(port, "127.0.0.1", () => done(true)));
    if (!free) continue;
    await new Promise((done) => server.close(done));
    return port;
  }
}

export class Console {
  constructor(readonly page: Page, private readonly theme: string) {}

  /** Signs in through the API, because only one test is about signing in. */
  async signIn(role: Role = "admin") {
    const login = await this.page.request.post("/api/v1/auth/login", { data: { username: role, password } });
    const { csrf_token } = await login.json();
    await this.page.request.post("/api/v1/auth/mfa", { data: { code: "000000" }, headers: { "X-CSRF-Token": csrf_token } });
    return csrf_token as string;
  }

  /** Opens an address in the theme under test. */
  async open(path: string) {
    const url = new URL(path, "http://x");
    if (this.theme !== "default") url.searchParams.set("theme", this.theme);
    await this.page.goto(url.pathname + url.search);
  }

  async enter(path: string, role?: Role) {
    const csrf = await this.signIn(role);
    await this.open(path);
    return csrf;
  }

  /** Makes the next job of a type fail. */
  async failNext(type: string, code: string) {
    await this.page.request.post("/__mock/fail-next", { data: { type, code } });
  }

  /** Keeps jobs where they are, to look at something that would soon be over. */
  async holdJobs(held: boolean) {
    await this.page.request.post("/__mock/hold-jobs", { data: { held } });
  }

  async hostStatus(host: string, status: string) {
    await this.page.request.post(`/__mock/hosts/${host}/status`, { data: { status } });
  }

  /** Makes a server lag, or ends that. */
  async lag(server: string, lagging: boolean) {
    await this.page.request.post(`/__mock/servers/${server}/lag`, { data: { lagging } });
  }

  button = (name: string | RegExp) => this.page.getByRole("button", { name, exact: true });
  link = (name: string | RegExp) => this.page.getByRole("link", { name, exact: true });
  field = (name: string | RegExp) => this.page.getByLabel(name, { exact: true });
  choice = (name: string | RegExp) => this.page.getByRole("radio", { name });
  check = (name: string | RegExp) => this.page.getByRole("checkbox", { name });
  heading = (name: string | RegExp) => this.page.getByRole("heading", { name, exact: true });
  /** A tab of the open page. */
  tab = (name: string) => this.page.getByRole("navigation", { name: "Sections" }).getByRole("link", { name, exact: true });
  row = (name: string | RegExp) => this.page.getByRole("row", { name });
  dialog = (name: string | RegExp) => this.page.getByRole("dialog", { name });
  text = (text: string | RegExp) => this.page.getByText(text);

  async menu(of: string, item: string) {
    await this.button(of).click();
    await this.page.getByRole("menuitem", { name: item, exact: true }).click();
  }
}

type Fixtures = { theme: string; ui: Console; mock: void };

export const test = base.extend<Fixtures, { address: { console: string; mock: number } }>({
  theme: ["default", { option: true }],

  // Each worker has its own web server, which leads to its own mock API.
  // eslint-disable-next-line no-empty-pattern -- Playwright reads the fixtures from this pattern
  address: [async ({}, provide, { parallelIndex }) => {
    const port = await freePort(parallelIndex);
    const api = `http://127.0.0.1:${port}`;
    const proxy = { "/api": api, "/__mock": api };
    let own = port;
    while (own === port) own = await freePort(parallelIndex);
    const server = await preview({ root: fileURLToPath(new URL("..", import.meta.url)), logLevel: "silent", preview: { port: own, host: "127.0.0.1", strictPort: true, proxy } });
    await provide({ console: server.resolvedUrls!.local[0]!, mock: port });
    await server.close();
  }, { scope: "worker" }],

  baseURL: async ({ address }, provide) => provide(address.console),

  // A new mock for each test, so that jobs of an earlier test cannot reach into the next one.
  mock: [async ({ address }, provide) => {
    const mock = spawn(mockBinary, ["-listen", `127.0.0.1:${address.mock}`, "-step", "60ms"], { stdio: ["ignore", "ignore", "pipe"] });
    let output = "";
    mock.stderr.on("data", (text) => (output += text));
    const alive = () => expect(mock.exitCode, `the mock API stopped by itself: ${output}`).toBeNull();
    await expect(async () => {
      alive();
      expect((await fetch(`http://127.0.0.1:${address.mock}/api/v1/setup`)).ok).toBe(true);
    }).toPass({ intervals: [20], timeout: 5_000 });
    await provide();
    alive();
    const ended = once(mock, "exit");
    mock.kill();
    await ended;
  }, { auto: true }],

  ui: async ({ page, theme }, provide) => {
    const errors: string[] = [];
    page.on("pageerror", (e) => errors.push(e.message));
    await provide(new Console(page, theme));
    if (page.url().startsWith("http")) await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
    expect(errors).toEqual([]);
  },
});
