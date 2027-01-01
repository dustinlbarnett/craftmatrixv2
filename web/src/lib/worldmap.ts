/** Where a map is looked at: the block in the middle, and how many pixels a block has. */
export type View = { x: number; z: number; scale: number };
export type Size = { width: number; height: number };
export type TileAt = { level: number; x: number; z: number };

/** Blocks across a tile of each level, which always has 500 pixels. */
const size = 500;
export const levels = [1, 2, 3] as const;
export const blocksPerPixel = (level: number) => 5 ** (level - 1);
export const blocksPerTile = (level: number) => size * blocksPerPixel(level);

const closest = 8;
const farthest = 0.01;
const limit = (scale: number) => Math.min(closest, Math.max(farthest, scale));

/** The level whose pixels are about as large as those of the screen. */
export const levelFor = (scale: number) => (scale >= 0.35 ? 1 : scale >= 0.07 ? 2 : 3);

export function visibleTiles(view: View, screen: Size, level: number): TileAt[] {
  const blocks = blocksPerTile(level);
  const across = screen.width / 2 / view.scale;
  const down = screen.height / 2 / view.scale;
  const out: TileAt[] = [];
  for (let z = Math.floor((view.z - down) / blocks); z * blocks < view.z + down; z++)
    for (let x = Math.floor((view.x - across) / blocks); x * blocks < view.x + across; x++) out.push({ level, x, z });
  const middle = (t: TileAt) => Math.hypot((t.x + 0.5) * blocks - view.x, (t.z + 0.5) * blocks - view.z);
  return out.sort((a, b) => middle(a) - middle(b));
}

export const toScreen = (view: View, screen: Size, x: number, z: number) => ({ left: screen.width / 2 + (x - view.x) * view.scale, top: screen.height / 2 + (z - view.z) * view.scale });

export const toBlock = (view: View, screen: Size, left: number, top: number) => ({ x: view.x + (left - screen.width / 2) / view.scale, z: view.z + (top - screen.height / 2) / view.scale });

/** Zooms so that the block under a point of the screen stays there. */
export function zoomAt(view: View, screen: Size, factor: number, left = screen.width / 2, top = screen.height / 2): View {
  const scale = limit(view.scale * factor);
  const at = toBlock(view, screen, left, top);
  return { scale, x: at.x - (left - screen.width / 2) / scale, z: at.z - (top - screen.height / 2) / scale };
}

export const canZoom = (view: View, closer: boolean) => (closer ? view.scale < closest : view.scale > farthest);

/**
 * Makes the picture of a tile from what the server sends: colors above, and
 * below them the height of each block in green and blue. Slopes that face north
 * and west are lighter, like on a map in the game.
 */
export function shadeTile(data: Uint8ClampedArray, level: number): Uint8ClampedArray<ArrayBuffer> {
  const wide = size + 1;
  const out = new Uint8ClampedArray(size * size * 4);
  const height = (x: number, z: number) => {
    const at = ((z + wide) * wide + x) * 4;
    const v = data[at + 1]! * 256 + data[at + 2]!;
    return v > 32767 ? v - 65536 : v;
  };
  for (let z = 0; z < size; z++) {
    for (let x = 0; x < size; x++) {
      const from = (z * wide + x) * 4;
      const to = (z * size + x) * 4;
      if (data[from + 3] === 0) continue;
      const h = height(x, z);
      // The next block may not be drawn, and then it has no height.
      const slope = (data[from + 7] ? h - height(x + 1, z) : 0) + (data[from + wide * 4 + 3] ? h - height(x, z + 1) : 0);
      const shade = Math.min(0.04, Math.max(-0.2, (slope / blocksPerPixel(level)) * 0.06)) * 255;
      for (let c = 0; c < 3; c++) out[to + c] = data[from + c]! + shade;
      out[to + 3] = data[from + 3]!;
    }
  }
  return out;
}
