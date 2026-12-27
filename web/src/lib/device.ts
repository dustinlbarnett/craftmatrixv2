/** Such as "Chrome on Android". */
export function deviceName(agent: string, touch = 0): string {
  const browser = /Edg/.test(agent) ? "Edge" : /OPR/.test(agent) ? "Opera" : /SamsungBrowser/.test(agent) ? "Samsung Internet" : /Firefox|FxiOS/.test(agent) ? "Firefox" : /Chrome|CriOS/.test(agent) ? "Chrome" : /Safari/.test(agent) ? "Safari" : "Browser";
  const system = /iPhone/.test(agent) ? "iPhone" : /iPad/.test(agent) || (/Macintosh/.test(agent) && touch > 1) ? "iPad" : /Android/.test(agent) ? "Android" : /Windows/.test(agent) ? "Windows" : /Macintosh/.test(agent) ? "Mac" : /CrOS/.test(agent) ? "ChromeOS" : /Linux/.test(agent) ? "Linux" : null;
  if (system === "iPhone" || system === "iPad") return system; // the app there has no browser that a person knows of
  return system ? `${browser} on ${system}` : browser;
}
