import { expect, test } from "vitest";
import { devices } from "@playwright/test";
import { deviceName } from "./device";

test("names a device by its browser and system", () => {
  const name = (device: string, touch = 0) => deviceName(devices[device]!.userAgent, touch);
  expect(name("iPhone 15")).toBe("iPhone");
  expect(name("Pixel 7")).toBe("Chrome on Android");
  expect(name("Desktop Edge")).toBe("Edge on Windows");
  expect(name("Desktop Firefox")).toBe("Firefox on Windows");
  expect(name("Desktop Safari")).toBe("Safari on Mac");
  expect(name("Desktop Safari", 5)).toBe("iPad");
});
