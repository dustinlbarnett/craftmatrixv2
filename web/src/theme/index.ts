import "@fontsource-variable/schibsted-grotesk";
import "@fontsource-variable/jetbrains-mono";
import "./default.css";
import "./test.css";
import "./base.css";

export type Mode = "system" | "light" | "dark";

const themes = ["default", "test"];
const modeKey = "craftmatrix.mode";

function read(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null; // storage can be blocked, and the look is not worth failing for
  }
}

export function getMode(): Mode {
  const saved = read(modeKey);
  return saved === "light" || saved === "dark" ? saved : "system";
}

export function setMode(mode: Mode) {
  try {
    localStorage.setItem(modeKey, mode);
  } catch {
    // The choice then lasts until the page closes.
  }
  applyMode(mode);
}

function applyMode(mode: Mode) {
  if (mode === "system") delete document.documentElement.dataset.mode;
  else document.documentElement.dataset.mode = mode;
  colorWindow();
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
  applyMode(getMode());
  matchMedia("(prefers-color-scheme: dark)").addEventListener("change", colorWindow);
}
