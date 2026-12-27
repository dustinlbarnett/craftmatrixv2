import { useSyncExternalStore } from "react";
import "@fontsource-variable/schibsted-grotesk";
import "@fontsource-variable/jetbrains-mono";
import "./default.css";
import "./test.css";
import "./base.css";

export type Mode = "system" | "light" | "dark";

const themes = ["default", "test"];
const modeKey = "craftmatrix.mode"; // public/mode.js reads it too
const listeners = new Set<() => void>();
let mode = savedMode();

function read(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null; // storage can be blocked, and the look is not worth failing for
  }
}

function savedMode(): Mode {
  const saved = read(modeKey);
  return saved === "light" || saved === "dark" ? saved : "system";
}

export function setMode(next: Mode) {
  try {
    localStorage.setItem(modeKey, next);
  } catch {
    // The choice then lasts until the page closes.
  }
  applyMode(next);
}

/** The person's choice, also after it changes in another tab. */
export function useMode(): Mode {
  return useSyncExternalStore((tell) => {
    listeners.add(tell);
    return () => listeners.delete(tell);
  }, () => mode);
}

function applyMode(next: Mode) {
  mode = next;
  if (mode === "system") delete document.documentElement.dataset.mode;
  else document.documentElement.dataset.mode = mode;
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
  const wanted = new URLSearchParams(location.search).get("theme") ?? import.meta.env.VITE_THEME ?? "default";
  document.documentElement.dataset.theme = themes.includes(wanted) ? wanted : "default";
  applyMode(mode);
  matchMedia("(prefers-color-scheme: dark)").addEventListener("change", colorWindow);
  addEventListener("storage", (e) => {
    if (e.key === modeKey || e.key === null) applyMode(savedMode());
  });
}
