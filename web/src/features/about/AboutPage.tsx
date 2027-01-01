import { useQuery } from "@tanstack/react-query";
import { queries, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { EmptyState, EntryList, Facts, Page, Section, Stack, Text, TextLink, Time } from "@/components";
import { QueryView } from "../QueryView";

/** Whoever changes CraftMatrix and lets others use it has to offer them that source code here. The AGPL asks for it. */
const source = "https://github.com/dustinlbarnett/craftmatrixv2";

export function AboutPage() {
  const updates = useQuery(queries.updates());
  const hosts = useQuery(queries.hosts());
  const everything = useMay("viewer");
  return (
    <Page title="About CraftMatrix" description="Runs Minecraft servers and Velocity proxies on your own machines.">
      <Section title="Version">
        <QueryView query={updates}>{(u) => <Own updates={u} />}</QueryView>
      </Section>
      {everything && <Section title="Host agents" description="Each host runs an agent, which has a version of its own.">
        <QueryView query={hosts}>
          {(all) => all.length === 0 ? <EmptyState title="No hosts yet" /> : (
            <EntryList label="Host agents" entries={all.map((h) => ({
              key: h.id, title: <TextLink to={`/hosts/${h.id}`}>{h.name}</TextLink>,
              note: h.agent_outdated && "Older than the control plane",
              end: h.agent_version ? <Text mono>{h.agent_version}</Text> : <Text tone="muted">Not connected yet</Text>,
            }))} />
          )}
        </QueryView>
      </Section>}
      <Section title="License">
        <Stack>
          <Text block>CraftMatrix is free software under the GNU Affero General Public License, version 3, and comes without any warranty. You can get its <TextLink to={source}>source code</TextLink>, change it and share it under that license.</Text>
          <Text block>It contains software by other people. <TextLink to="/licenses.html">Open source licenses</TextLink> has all license texts, and links to the source code.</Text>
          <Text block tone="muted">Not an official Minecraft product. Not approved by or associated with Mojang or Microsoft.</Text>
        </Stack>
      </Section>
    </Page>
  );
}

function Own({ updates: { control_plane: own, checked_at, unavailable } }: { updates: Schema["Updates"] }) {
  const newest = own.latest ? <TextLink to="/updates">{`Version ${own.latest} is available`}</TextLink>
    : !checked_at || unavailable.includes("CraftMatrix") ? "Not known"
    : <>No newer version found, checked <Time value={checked_at} /></>;
  return (
    <Facts items={[
      { label: "Control plane and console", value: <Text mono>{own.version}</Text> },
      { label: "Newest version", value: newest },
      { label: "Help", value: <TextLink to="/guide.html">Install guide</TextLink> },
    ]} />
  );
}
