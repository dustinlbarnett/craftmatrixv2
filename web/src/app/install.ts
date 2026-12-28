import { useSyncExternalStore } from "react";
import { hand } from "@/lib/handed";

/** The service worker, or nothing if the browser refused it. */
export let worker: Promise<ServiceWorkerRegistration | undefined> = Promise.resolve(undefined);

/** Opens files that the person opened with the installed app. Only Chrome and Edge on a computer have this. The manifest says which files. */
type Launches = { setConsumer: (use: (launch: { files?: readonly { getFile: () => Promise<File> }[] }) => void) => void };

const reloadedKey = "craftmatrix.reloaded";

/** Lets browsers install the console as an app. The rest of it is in public/: manifest.webmanifest, sw.js and offline.html. */
export function startApp() {
  // Browsers refuse this without a trusted certificate. The console works the same without it.
  if (import.meta.env.PROD && navigator.serviceWorker) worker = navigator.serviceWorker.register("/sw.js").catch(() => undefined);

  // An installed app can stay open while the control plane is updated, and the
  // screens it has not loaded yet are then gone. A new start gets the new version.
  addEventListener("vite:preloadError", () => {
    try {
      if (Date.now() - Number(sessionStorage.getItem(reloadedKey)) < 10_000) return; // it did not help
      sessionStorage.setItem(reloadedKey, String(Date.now()));
    } catch {
      return; // without storage, this could go on forever
    }
    location.reload();
  });

  (window as { launchQueue?: Launches }).launchQueue?.setConsumer(({ files = [] }) => {
    void Promise.all(files.map((f) => f.getFile())).then(hand, () => undefined); // gone, or not allowed
  });

  addEventListener("beforeinstallprompt", (e) => {
    if (!device) return; // a computer's browser offers it in its own way
    e.preventDefault();
    prompt = e as InstallPrompt;
    changed();
  });
  addEventListener("appinstalled", hideOffer);
}

/** What a browser gives to a page that may open its install dialog. Not in Safari and Firefox. */
type InstallPrompt = Event & { prompt: () => Promise<unknown> };

const hiddenKey = "craftmatrix.install-hidden";
export const device = findDevice();
let prompt: InstallPrompt | undefined;
let hidden = isHidden();
const listeners = new Set<() => void>();

function changed() {
  for (const tell of listeners) tell();
}

function findDevice(): "android" | "apple" | undefined {
  if (/Android/.test(navigator.userAgent)) return "android";
  // An iPad says that it is a Mac, but no Mac has a touch screen.
  if (/iPhone|iPad|iPod/.test(navigator.userAgent) || (/Macintosh/.test(navigator.userAgent) && navigator.maxTouchPoints > 1)) return "apple";
}

export function isApp(): boolean {
  return matchMedia("(display-mode: standalone)").matches || !!(navigator as { standalone?: boolean }).standalone;
}

function isHidden(): boolean {
  if (isApp()) return true;
  try {
    return localStorage.getItem(hiddenKey) !== null;
  } catch {
    return false;
  }
}

/** Stops offering the app in this browser, for good. */
export function hideOffer() {
  hidden = true;
  try {
    localStorage.setItem(hiddenKey, "yes");
  } catch {
    // It then comes back with the next page load.
  }
  changed();
}

/** Opens the browser's install dialog. It works once, so the offer goes away whatever the answer is. */
export async function install() {
  try {
    await prompt?.prompt();
  } finally {
    hideOffer();
  }
}

type Offer = "button" | "android" | "apple" | undefined;
const offer = (): Offer => (hidden || !device ? undefined : prompt ? "button" : device);

/** How to install the console on this phone or tablet: with a button, or by hand. Nothing on a computer, or if it is not wanted. */
export function useInstallOffer(): Offer {
  return useSyncExternalStore((tell) => {
    listeners.add(tell);
    return () => listeners.delete(tell);
  }, offer);
}
