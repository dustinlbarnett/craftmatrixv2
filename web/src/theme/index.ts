import { useSyncExternalStore } from "react";
import "@fontsource-variable/schibsted-grotesk";
import "@fontsource-variable/jetbrains-mono";
import "./default.css";
import "./biomes.css";
import "./test.css";
import "./base.css";

export type Mode = "system" | "light" | "dark";
type Look = { mode: Mode; theme: string };

/** The themes that a person can pick. */
export const themes = [
  { name: "default", label: "CraftMatrix" },
  { name: "forest", label: "Forest" },
  { name: "desert", label: "Desert" },
  { name: "cherry", label: "Cherry grove" },
  { name: "ocean", label: "Ocean" },
  { name: "ice", label: "Ice spikes" },
  { name: "crimson", label: "Crimson forest" },
  { name: "warped", label: "Warped forest" },
  { name: "end", label: "The End" },
];
const known = (name: string | null | undefined) => name === "test" || themes.some((t) => t.name === name);

// public/look.js reads these too.
const modeKey = "craftmatrix.mode";
const themeKey = "craftmatrix.theme";
const listeners = new Set<() => void>();
let look = savedLook();

function read(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null; // storage can be blocked, and the look is not worth failing for
  }
}

function save(key: string, value: string) {
  try {
    localStorage.setItem(key, value);
  } catch {
    // The choice then lasts until the page closes.
  }
}

function savedLook(): Look {
  const mode = read(modeKey);
  const theme = [read(themeKey), import.meta.env.VITE_THEME as string | undefined].find(known);
  return { mode: mode === "light" || mode === "dark" ? mode : "system", theme: theme ?? "default" };
}

export function setMode(mode: Mode) {
  save(modeKey, mode);
  apply({ ...look, mode });
}

export function setTheme(theme: string) {
  save(themeKey, theme);
  apply({ ...look, theme });
}

/** The person's choices, also after they change in another tab. */
export function useLook(): Look {
  return useSyncExternalStore((tell) => {
    listeners.add(tell);
    return () => listeners.delete(tell);
  }, () => look);
}

function apply(next: Look) {
  look = next;
  const { dataset } = document.documentElement;
  dataset.theme = look.theme;
  if (look.mode === "system") delete dataset.mode;
  else dataset.mode = look.mode;
  colorWindow();
  for (const tell of listeners) tell();
}

/** Gives the window of the installed app, or the bar of a phone's browser, the color of the navigation. */
function colorWindow() {
  const probe = document.createElement("div");
  probe.style.color = "var(--color-nav)";
  document.documentElement.append(probe);
  document.querySelector<HTMLMetaElement>('meta[name="theme-color"]')!.content = getComputedStyle(probe).color;
  probe.remove();
}

/** Call before the first render. `?theme=test` picks another theme for one page load. */
export function startTheme() {
  const wanted = new URLSearchParams(location.search).get("theme");
  apply(wanted && known(wanted) ? { ...look, theme: wanted } : look);
  matchMedia("(prefers-color-scheme: dark)").addEventListener("change", colorWindow);
  addEventListener("storage", (e) => {
    if (e.key === modeKey || e.key === themeKey || e.key === null) apply(savedLook());
  });
}
