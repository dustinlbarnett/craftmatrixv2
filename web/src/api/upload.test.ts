import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { ApiError } from "./client";
import { pieceSize, postFile } from "./upload";

type Sent = { url: string; headers: Record<string, string>; size: number };
type Answer = { status: number; body?: unknown } | "lost";

let sent: Sent[] = [];
let answers: Answer[] = [];

beforeEach(() => {
  sent = [];
  vi.useFakeTimers();
  vi.stubGlobal("location", { origin: "https://panel.test" });
  vi.stubGlobal("XMLHttpRequest", class {
    upload: { onprogress?: (e: { loaded: number }) => void } = {};
    status = 0;
    responseText = "";
    headers: Record<string, string> = {};
    url = "";
    onload = () => {};
    onerror = () => {};
    onabort = () => {};
    onloadend = () => {};
    gone = false;
    open(_: string, url: string) { this.url = url; }
    setRequestHeader(name: string, value: string) { this.headers[name] = value; }
    getResponseHeader() { return null; }
    abort() { this.gone = true; this.onabort(); }
    send(body: Blob) {
      sent.push({ url: this.url, headers: this.headers, size: body.size });
      const answer = answers.shift()!;
      setTimeout(() => {
        if (this.gone) return;
        if (answer === "lost") return this.onerror();
        this.upload.onprogress?.({ loaded: body.size });
        this.status = answer.status;
        this.responseText = typeof answer.body === "string" ? answer.body : JSON.stringify(answer.body ?? "");
        this.onload();
      });
    }
  });
});
afterEach(() => { vi.useRealTimers(); vi.unstubAllGlobals(); });

const file = (size: number) => new Blob([new Uint8Array(size)]);
const upload = (f: Blob, more = {}) => {
  const result = postFile("/addon-files", f, { query: { file_name: "a b.mcaddon" }, ...more });
  result.catch(() => {});
  return result;
};
const offsets = () => sent.map((s) => Number(s.headers["Upload-Offset"]));

describe("sending a file", () => {
  test("a small one goes as it is", async () => {
    answers = [{ status: 201, body: { id: "1" } }];
    const result = upload(file(3));
    await vi.runAllTimersAsync();
    expect(await result).toEqual({ id: "1" });
    expect(sent).toHaveLength(1);
    expect(sent[0]!.url).toBe("/api/v1/addon-files?file_name=a+b.mcaddon");
    expect(sent[0]!.headers).not.toHaveProperty("Upload-Id");
  });

  test("a large one goes in pieces, again after a lost connection, and waits for the answer", async () => {
    const size = 2 * pieceSize + 5;
    answers = [{ status: 202 }, "lost", { status: 524, body: "<html>" }, { status: 202 }, { status: 202 }, { status: 202 }, { status: 201, body: { id: "1" } }];
    const progress: number[] = [];
    const result = upload(file(size), { onProgress: (n: number) => progress.push(n) });
    await vi.runAllTimersAsync();
    expect(await result).toEqual({ id: "1" });
    expect(offsets()).toEqual([0, pieceSize, pieceSize, pieceSize, 2 * pieceSize, size, size]);
    expect(sent.map((s) => s.size)).toEqual([pieceSize, pieceSize, pieceSize, pieceSize, 5, 0, 0]);
    expect(new Set(sent.map((s) => s.headers["Upload-Id"])).size).toBe(1);
    expect(sent[0]!.headers["Upload-Id"]).toMatch(/^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/);
    expect(sent[0]!.headers["Upload-Length"]).toBe(String(size));
    expect(progress.at(-1)).toBe(size);
  });

  test("a refusal ends it", async () => {
    answers = [{ status: 409, body: { code: "name_taken", message: "Taken" } }];
    const result = upload(file(pieceSize + 1));
    await vi.runAllTimersAsync();
    await expect(result).rejects.toEqual(new ApiError("name_taken", "Taken", 409));
    expect(sent).toHaveLength(1);
  });

  test("a proxy with a lower limit is named", async () => {
    answers = [{ status: 413, body: "<html>" }];
    const result = upload(file(pieceSize + 1));
    await vi.runAllTimersAsync();
    await expect(result).rejects.toThrow("at least 32 MB");
  });

  test("it stops when it is cancelled, also between two tries", async () => {
    answers = ["lost"];
    const stop = new AbortController();
    const result = upload(file(pieceSize + 1), { signal: stop.signal });
    await vi.advanceTimersByTimeAsync(500);
    stop.abort();
    await expect(result).rejects.toMatchObject({ code: "network" });
    expect(sent).toHaveLength(1);
  });
});
