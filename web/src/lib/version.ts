/** Compares dotted versions such as 1.21.4. */
export function compareVersions(a: string, b: string): number {
  const [x, y] = [a, b].map((v) => v.split(".").map((n) => parseInt(n, 10) || 0));
  for (let i = 0; i < Math.max(x!.length, y!.length); i++) {
    const d = (x![i] ?? 0) - (y![i] ?? 0);
    if (d) return Math.sign(d);
  }
  return 0;
}

/** What loading a world on a server version means. */
export function worldFit(world: string | null | undefined, server: string | null | undefined): "same" | "upgrade" | "downgrade" | "unknown" {
  if (!world || !server) return "unknown";
  const c = compareVersions(world, server);
  return c < 0 ? "upgrade" : c > 0 ? "downgrade" : "same";
}
