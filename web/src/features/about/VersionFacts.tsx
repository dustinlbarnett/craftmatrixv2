import type { Schema } from "@/api";
import { Facts, Text, TextLink, Time } from "@/components";

/** Which version runs, and whether there is a newer one. */
export function VersionFacts({ updates: { control_plane: own, checked_at, unavailable }, columns }: { updates: Schema["Updates"]; columns?: boolean }) {
  const newest = own.latest ? <TextLink to="/updates">{`Version ${own.latest} is available`}</TextLink>
    : !checked_at || unavailable.includes("CraftMatrix") ? "Not known"
    : <>No newer version found, checked <Time value={checked_at} /></>;
  return (
    <Facts columns={columns} items={[
      { label: "Control plane and console", value: <Text mono>{own.version}</Text> },
      { label: "Newest version", value: newest },
      { label: "Help", value: <TextLink to="/guide.html">Install guide</TextLink> },
    ]} />
  );
}
