/** The largest resource pack in MB that the game of players downloads. */
export function largestPack(version: string | null): number {
  const minor = Number(version?.match(/^1\.(\d+)/)?.[1] ?? 99);
  return minor < 15 ? 50 : minor < 18 ? 100 : 250;
}

/** Whether an address only works at home, such as http://192.168.1.5:8080. */
export function isPrivateAddress(address: string): boolean {
  if (!URL.canParse(address)) return false;
  const { hostname } = new URL(address);
  return /^(10|127|192\.168|172\.(1[6-9]|2\d|3[01])|169\.254)\./.test(hostname) || /^\[(::1|f[cde])/.test(hostname) || hostname === "localhost" || !/[.:]/.test(hostname) || /\.(local|lan|home|internal|home\.arpa)$/.test(hostname);
}

/** The part of an address that says whose it is. A person can also set one that is no address at all. */
export const hostOf = (address: string) => (URL.canParse(address) ? new URL(address).host : address);

/** The name that a file gets on the server. */
export const packName = (name: string) => name.replace(/\.zip$/i, "").replace(/[^A-Za-z0-9._+-]+/g, "-").replace(/^[^A-Za-z0-9]+/, "").slice(0, 117) + ".zip";

/** Sends a file as it is. */
export const asFile = (file: File) => ({
  body: file as unknown as string, bodySerializer: (b: unknown) => b as BodyInit, headers: { "Content-Type": "application/octet-stream" },
});
