import { expect, test } from "vitest";
import { devices } from "@playwright/test";
import { deviceName, fileFilter } from "./device";

test("names a device by its browser and system", () => {
  const name = (device: string, touch = 0) => deviceName(devices[device]!.userAgent, touch);
  expect(name("iPhone 15")).toBe("iPhone");
  expect(name("Pixel 7")).toBe("Chrome on Android");
  expect(name("Desktop Edge")).toBe("Edge on Windows");
  expect(name("Desktop Firefox")).toBe("Firefox on Windows");
  expect(name("Desktop Safari")).toBe("Safari on Mac");
  expect(name("Desktop Safari", 5)).toBe("iPad");
});

test("lets an iPad choose files that it does not know", () => {
  const filter = (device: string, accept: string, touch = 0) => fileFilter(accept, devices[device]!.userAgent, touch);
  const addon = ".mcaddon,.mcpack,.zip";
  expect(filter("Desktop Safari", addon, 5)).toBeUndefined(); // an iPad
  expect(filter("iPhone 15", addon)).toBeUndefined();
  expect(filter("iPhone 15", ".zip,.gz")).toBe(".zip,.gz");
  expect(filter("Desktop Safari", addon)).toBe(addon);
});
