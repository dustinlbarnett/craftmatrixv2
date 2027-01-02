import { expect, test } from "vitest";
import { canZoom, levelFor, shadeTile, toBlock, toScreen, visibleTiles, zoomAt } from "./worldmap";

const screen = { width: 1000, height: 600 };

test("shows the tiles around the middle, the nearest first", () => {
  const tiles = visibleTiles({ x: 100, z: -100, scale: 1 }, screen, 1);
  expect(tiles[0]).toEqual({ level: 1, x: 0, z: -1 });
  expect(tiles.map((t) => `${t.x},${t.z}`).sort()).toEqual(["-1,-1", "-1,0", "0,-1", "0,0", "1,-1", "1,0"]);
  expect(visibleTiles({ x: 0, z: 0, scale: 0.01 }, screen, levelFor(0.01)).length).toBeLessThan(100);
  expect([8, 1, 0.5, 0.2, 0.1, 0.04, 0.01].map(levelFor)).toEqual([1, 1, 1, 2, 2, 3, 3]);
});

test("zooming keeps the block under the pointer, and ends somewhere", () => {
  const view = { x: 20, z: 30, scale: 1 };
  const closer = zoomAt(view, screen, 2, 700, 100);
  expect(closer.scale).toBe(2);
  expect(toBlock(closer, screen, 700, 100)).toEqual(toBlock(view, screen, 700, 100));
  expect(toScreen(view, screen, 20, 30)).toEqual({ left: 500, top: 300 });
  const most = zoomAt(view, screen, 1000);
  expect([canZoom(most, true), canZoom(most, false), canZoom(zoomAt(view, screen, 0), false)]).toEqual([false, true, false]);
});

test("slopes are shaded, also below zero and next to what is not drawn", () => {
  const data = new Uint8ClampedArray(501 * 1002 * 4);
  const set = (x: number, z: number, height: number) => {
    data.set([100, 100, 100, 255], (z * 501 + x) * 4);
    data.set([0, (height >> 8) & 255, height & 255, 255], ((z + 501) * 501 + x) * 4);
  };
  for (const [x, h] of [[0, -1], [1, 1], [2, 0], [3, 0]] as const) for (const z of [0, 1]) set(x, z, h);
  const out = shadeTile(data, 1);
  expect([0, 1, 2, 3].map((x) => out[x * 4])).toEqual([69, 110, 100, 100]);
  expect(out[4 * 4 + 3]).toBe(0);
});
