import type { Schema } from "@/api";
import { TextLink } from "@/components";
import type { Entry } from "./paths";

/** Says what looks after a file that cannot be changed freely, with a link to where it is done. */
export function ManagedBy({ entry, server }: { entry: Pick<Entry, "managed_by" | "access">; server: Schema["Instance"] }) {
  const to = (tab: string, label: string) => <TextLink to={`/servers/${server.id}/${tab}`}>{label}</TextLink>;
  switch (entry.managed_by) {
    case "settings": return <>Managed in {to("settings", "Settings")}</>;
    case "players": return <>Managed in {to("players", "Players")}</>;
    case "plugins": return <>Managed in {to("plugins", server.software === "fabric" || server.software === "forge" ? "Mods" : "Plugins")}</>;
    case "proxy": return server.kind === "proxy" ? <>Managed in {to("settings", "Settings")}</> : <>Connects this server to its proxy</>;
    case "platform": return <>Managed by the console</>;
    default: return null;
  }
}
