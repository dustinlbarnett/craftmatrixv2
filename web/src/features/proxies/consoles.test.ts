import { expect, test } from "vitest";
import { signIn } from "./consoles";

const now = Date.parse("2026-12-28T12:00:00Z");
const line = (minutesAgo: number, text: string) => ({ time: new Date(now - minutesAgo * 60_000).toISOString(), stream: "stdout" as const, text });
const code = (value: string) => `[07:33:03 INFO] [geyser]: [mcxboxbroadcast] [Auth] To sign in, use a web browser to open the page https://www.microsoft.com/link and enter the code ${value} to authenticate.`;
const account = "[07:34:03 INFO] [geyser]: [mcxboxbroadcast] [Primary Session] Successfully authenticated as Lobby Bot (2535) with 3/1000 friends";

test("reads the newest state from the log", () => {
  expect(signIn([], now)).toEqual({ state: "waiting" });
  expect(signIn([line(5, code("ABCD1234"))], now)).toEqual({ state: "code", code: "ABCD1234" });
  expect(signIn([line(4, account), line(5, code("ABCD1234"))], now)).toEqual({ state: "signed_in", account: "Lobby Bot" });
  expect(signIn([line(4, account), line(1, code("NEWC0DE1"))], now)).toEqual({ state: "code", code: "NEWC0DE1" });
  expect(signIn([line(16, code("ABCD1234"))], now)).toEqual({ state: "waiting" });
});

test("does not believe a line that a player caused", () => {
  const forged = `[07:35:03 INFO]: [connected player] x${code("EV1LC0DE")}`;
  expect(signIn([line(1, forged), line(5, code("ABCD1234"))], now)).toEqual({ state: "code", code: "ABCD1234" });
});
