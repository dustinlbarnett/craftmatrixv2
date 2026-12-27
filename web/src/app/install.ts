const reloadedKey = "craftmatrix.reloaded";

/** Lets browsers install the console as an app. The rest of it is in public/: manifest.webmanifest, sw.js and offline.html. */
export function startApp() {
  // Browsers refuse this without a trusted certificate. The console works the same without it.
  if (import.meta.env.PROD) navigator.serviceWorker?.register("/sw.js").catch(() => {});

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
}
