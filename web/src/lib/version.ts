/** Compares dotted versions such as 1.21.4. */
export function compareVersions(a: string, b: string): number {
  const [x, y] = [a, b].map((v) => v.split(".").map((n) => parseInt(n, 10) || 0));
  for (let i = 0; i < Math.max(x!.length, y!.length); i++) {
    const d = (x![i] ?? 0) - (y![i] ?? 0);
    if (d) return Math.sign(d);
  }
  return 0;
}

/** Whether it is a full version of the game. Worlds can also be from a snapshot, such as 24w14a. */
export const isRelease = (version: string | null | undefined): version is string => /^[0-9]+(\.[0-9]+){1,3}$/.test(version ?? "");

/** The release that a Bedrock version belongs to. Its worlds open with every correction of it, so 1.26.71.1 counts as 1.26.70. */
const bedrockRelease = (version: string) => {
  const [major = 0, minor = 0, patch = 0] = version.split(".").map(Number);
  return `${major}.${minor}.${Math.floor(patch / 10) * 10}`;
};

/** What loading a world on a server version means. */
export function worldFit(world: string | null | undefined, server: string | null | undefined, bedrock = false): "same" | "upgrade" | "downgrade" | "unknown" {
  if (!isRelease(world) || !server) return "unknown";
  const c = bedrock ? compareVersions(bedrockRelease(world), bedrockRelease(server)) : compareVersions(world, server);
  return c < 0 ? "upgrade" : c > 0 ? "downgrade" : "same";
}
