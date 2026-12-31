/** Such as "Chrome on Android". */
export function deviceName(agent: string, touch = 0): string {
  const browser = /Edg/.test(agent) ? "Edge" : /OPR/.test(agent) ? "Opera" : /SamsungBrowser/.test(agent) ? "Samsung Internet" : /Firefox|FxiOS/.test(agent) ? "Firefox" : /Chrome|CriOS/.test(agent) ? "Chrome" : /Safari/.test(agent) ? "Safari" : "Browser";
  const system = /iPhone/.test(agent) ? "iPhone" : /iPad/.test(agent) || (/Macintosh/.test(agent) && touch > 1) ? "iPad" : /Android/.test(agent) ? "Android" : /Windows/.test(agent) ? "Windows" : /Macintosh/.test(agent) ? "Mac" : /CrOS/.test(agent) ? "ChromeOS" : /Linux/.test(agent) ? "Linux" : null;
  if (system === "iPhone" || system === "iPad") return system; // the app there has no browser that a person knows of
  return system ? `${browser} on ${system}` : browser;
}

/**
 * What a file field may filter by. An iPhone or iPad only knows the endings of
 * common files, and does not let anyone choose the others. The page checks the
 * name anyway, so there the field takes every file if one of the endings is rare.
 */
export function fileFilter(accept: string, agent: string, touch = 0): string | undefined {
  const apple = /iPhone|iPad|iPod/.test(agent) || (/Macintosh/.test(agent) && touch > 1);
  return apple && accept.split(",").some((ending) => ![".zip", ".gz", ".jar"].includes(ending)) ? undefined : accept;
}
