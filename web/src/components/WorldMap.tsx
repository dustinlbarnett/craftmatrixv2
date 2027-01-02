import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent, type PointerEvent } from "react";
import { blocksPerTile, canZoom, levelFor, shadeTile, toBlock, toScreen, visibleTiles, zoomAt, type Size, type TileAt, type View } from "@/lib/worldmap";
import { IconButton } from "./Button";
import css from "./WorldMap.module.css";

export type MapMarker = { key: string; name: string; x: number; z: number; /** In degrees. 0 is south and 90 is west. */ yaw: number };

type Props = {
  label: string;
  /** Names the world. A new one starts over with new pictures. */
  world: string;
  address: (tile: TileAt) => string;
  view: View;
  onView: (view: View) => void;
  markers: MapMarker[];
  chosen?: string;
  /** Shown while nothing around here is drawn. */
  blank: string;
};

/** Pictures are asked for again after this time, because the world changes. */
const freshFor = 60_000;
const atOnce = 4;
const kept = 150;

type Picture = { tile: TileAt; image: HTMLCanvasElement | null; asked: number; loading: boolean; /** The server has answered. */ known: boolean };

async function load(address: string, level: number, signal: AbortSignal): Promise<HTMLCanvasElement | null> {
  const answer = await fetch(address, { signal, credentials: "same-origin" });
  if (answer.status === 204) return null;
  if (!answer.ok) throw new Error(answer.statusText);
  // Without this, the browser could change the heights to match its screen.
  const picture = await createImageBitmap(await answer.blob(), { premultiplyAlpha: "none", colorSpaceConversion: "none" });
  const whole = new OffscreenCanvas(picture.width, picture.height).getContext("2d", { willReadFrequently: true })!;
  whole.drawImage(picture, 0, 0);
  picture.close();
  const shaded = shadeTile(whole.getImageData(0, 0, 501, 1002).data, level);
  const image = document.createElement("canvas");
  image.width = image.height = 500;
  image.getContext("2d")!.putImageData(new ImageData(shaded, 500, 500), 0, 0);
  return image;
}

/** A world from above, to be moved and zoomed with a mouse, fingers or keys. */
export function WorldMap({ label, world, address, view, onView, markers, chosen, blank }: Props) {
  const frame = useRef<HTMLDivElement>(null);
  const canvas = useRef<HTMLCanvasElement>(null);
  const pictures = useRef(new Map<string, Picture>());
  const [size, setSize] = useState<Size>({ width: 0, height: 0 });
  const [arrived, setArrived] = useState(0); // counts pictures, so that each is drawn
  const [pointed, setPointed] = useState<{ x: number; z: number } | null>(null);
  const [empty, setEmpty] = useState(false);
  const wanted = useRef(() => {});
  const fingers = useRef(new Map<number, { left: number; top: number }>());

  // Handlers that are added once read the newest state from here.
  const now = useRef({ view, size, onView });
  useLayoutEffect(() => { now.current = { view, size, onView }; });

  useLayoutEffect(() => {
    const element = frame.current!;
    const measure = () => setSize({ width: element.clientWidth, height: element.clientHeight });
    const watch = new ResizeObserver(measure);
    watch.observe(element);
    measure();
    // React cannot keep the page from scrolling along.
    const wheel = (e: WheelEvent) => {
      e.preventDefault();
      const box = element.getBoundingClientRect();
      const { view: v, size: s, onView: change } = now.current;
      change(zoomAt(v, s, Math.exp(-Math.max(-100, Math.min(100, e.deltaY * (e.deltaMode ? 30 : 1))) / 250), e.clientX - box.left, e.clientY - box.top));
    };
    element.addEventListener("wheel", wheel, { passive: false });
    return () => { watch.disconnect(); element.removeEventListener("wheel", wheel); };
  }, []);

  useEffect(() => {
    const all = pictures.current;
    const stop = new AbortController();
    const more = () => {
      const { view: v, size: s } = now.current;
      if (stop.signal.aborted || document.hidden || !s.width) return;
      for (const tile of visibleTiles(v, s, levelFor(v.scale))) {
        if ([...all.values()].filter((p) => p.loading).length >= atOnce) return;
        const key = `${tile.level}/${tile.x}/${tile.z}`;
        const old = all.get(key);
        if (old && (old.loading || Date.now() - old.asked < freshFor)) continue;
        const entry: Picture = { tile, image: old?.image ?? null, known: old?.known ?? false, asked: Date.now(), loading: true };
        all.delete(key); // the newest are last
        all.set(key, entry);
        void load(address(tile), tile.level, stop.signal)
          .then((image) => { entry.image = image; entry.known = true; }, () => { entry.asked = Date.now() - freshFor + 5_000; })
          .then(() => {
            entry.loading = false;
            if (stop.signal.aborted) return;
            for (const k of all.keys()) { if (all.size <= kept) break; all.delete(k); }
            setArrived((n) => n + 1);
            more();
          });
      }
    };
    wanted.current = more;
    more();
    const again = setInterval(more, 5_000);
    return () => { stop.abort(); clearInterval(again); all.clear(); };
    // The address only changes with the world.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [world]);

  useEffect(() => {
    wanted.current();
    const c = canvas.current!;
    const sharp = window.devicePixelRatio || 1;
    const width = Math.round(size.width * sharp);
    const height = Math.round(size.height * sharp);
    if (c.width !== width || c.height !== height) { c.width = width; c.height = height; }
    const draw = c.getContext("2d")!;
    draw.clearRect(0, 0, width, height);
    const level = levelFor(view.scale);
    // Pictures of other levels fill in until those of this one are there.
    const order = [...pictures.current.values()].sort((a, b) => Number(a.tile.level === level) - Number(b.tile.level === level) || b.tile.level - a.tile.level);
    for (const { tile, image } of order) {
      if (!image) continue;
      const blocks = blocksPerTile(tile.level);
      const from = toScreen(view, size, tile.x * blocks, tile.z * blocks);
      const to = toScreen(view, size, (tile.x + 1) * blocks, (tile.z + 1) * blocks);
      const left = Math.round(from.left * sharp);
      const top = Math.round(from.top * sharp);
      const right = Math.round(to.left * sharp);
      const bottom = Math.round(to.top * sharp);
      if (right <= 0 || bottom <= 0 || left >= width || top >= height) continue;
      draw.imageSmoothingEnabled = right - left < 1000;
      draw.drawImage(image, left, top, right - left, bottom - top);
    }
    const here = visibleTiles(view, size, level).map((t) => pictures.current.get(`${t.level}/${t.x}/${t.z}`));
    setEmpty(here.length > 0 && here.every((p) => p?.known && !p.image));
  }, [view, size, arrived, world]);

  const at = (e: PointerEvent) => {
    const box = frame.current!.getBoundingClientRect();
    return { left: e.clientX - box.left, top: e.clientY - box.top };
  };
  const down = (e: PointerEvent) => {
    if (e.button !== 0 || (e.target as Element).closest("button")) return;
    frame.current!.setPointerCapture(e.pointerId);
    fingers.current.set(e.pointerId, at(e));
  };
  const move = (e: PointerEvent) => {
    const to = at(e);
    const from = fingers.current.get(e.pointerId);
    if (e.pointerType === "mouse") setPointed(toBlock(view, size, to.left, to.top));
    if (!from) return;
    const other = [...fingers.current].find(([id]) => id !== e.pointerId)?.[1];
    fingers.current.set(e.pointerId, to);
    // Two fingers each move the map half as far, and spreading them zooms.
    const part = other ? 2 : 1;
    const v = now.current.view;
    let next: View = { ...v, x: v.x - (to.left - from.left) / part / v.scale, z: v.z - (to.top - from.top) / part / v.scale };
    if (other) {
      const apart = (p: { left: number; top: number }) => Math.max(20, Math.hypot(p.left - other.left, p.top - other.top));
      next = zoomAt(next, size, apart(to) / apart(from), (to.left + other.left) / 2, (to.top + other.top) / 2);
    }
    now.current.view = next; // the other finger can move before this is shown
    onView(next);
  };
  const up = (e: PointerEvent) => fingers.current.delete(e.pointerId);

  const keys = (e: KeyboardEvent) => {
    if (e.ctrlKey || e.metaKey || e.altKey || e.target !== e.currentTarget) return;
    const step = 80 / view.scale;
    const next = ({
      ArrowLeft: { ...view, x: view.x - step }, ArrowRight: { ...view, x: view.x + step }, ArrowUp: { ...view, z: view.z - step }, ArrowDown: { ...view, z: view.z + step },
      "+": zoomAt(view, size, 1.5), "=": zoomAt(view, size, 1.5), "-": zoomAt(view, size, 1 / 1.5),
    } as Record<string, View>)[e.key];
    if (!next) return;
    e.preventDefault();
    onView(next);
  };

  return (
    <div ref={frame} className={css.map} role="group" aria-label={`${label}. Move it with the arrow keys, and zoom with plus and minus.`} tabIndex={0} onKeyDown={keys}
      onPointerDown={down} onPointerMove={move} onPointerUp={up} onPointerCancel={up} onPointerLeave={() => setPointed(null)}>
      <canvas ref={canvas} className={css.picture} aria-hidden="true" />
      {markers.map((m) => {
        const { left, top } = toScreen(view, size, m.x, m.z);
        if (left < -100 || top < -40 || left > size.width + 100 || top > size.height + 20) return null;
        return (
          <div key={m.key} className={`${css.marker} ${m.key === chosen ? css.chosen : ""}`} style={{ transform: `translate(${left}px, ${top}px)` }}>
            <svg viewBox="-12 -12 24 24" className={css.dot} style={{ transform: `rotate(${m.yaw}deg)` }} aria-hidden="true"><path d="M0 10 L7 -7 L0 -3 L-7 -7 Z" /></svg>
            <span className={css.name}>{m.name}</span>
          </div>
        );
      })}
      {empty && <p className={css.blank} role="status">{blank}</p>}
      <div className={css.zoom}>
        <IconButton icon="add" label="Zoom in" disabled={!canZoom(view, true)} onClick={() => onView(zoomAt(view, size, 2))} />
        <IconButton icon="less" label="Zoom out" disabled={!canZoom(view, false)} onClick={() => onView(zoomAt(view, size, 0.5))} />
      </div>
      {pointed && <span className={css.place} aria-hidden="true">{Math.floor(pointed.x)}, {Math.floor(pointed.z)}</span>}
    </div>
  );
}
