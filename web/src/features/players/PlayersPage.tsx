import { useQuery } from "@tanstack/react-query";
import { queries, type Schema } from "@/api";
import { Columns, DataTable, EmptyState, EntryList, IconButton, Inset, Notice, Page, Section, Stack, Status, Text, TextLink, Time } from "@/components";
import { count } from "@/lib/format";
import { QueryView } from "../QueryView";
import { AddPlayer } from "./AddPlayer";
import { adding, removing, type ListName } from "./lists";
import { useShare } from "./useShare";

type Shared = Schema["SharedPlayers"];
type Server = Schema["SharedPlayerServer"];

/** The bans and whitelist that cover every server. */
export function PlayersPage() {
  const query = useQuery(queries.sharedPlayers());
  return (
    <Page title="Bans and whitelist" description="These cover all your servers, also new ones. Each server can have more of its own, under Players.">
      <QueryView query={query}>
        {(shared) => (
          <>
            <Columns>
              <SharedList list="whitelist" title="Whitelist" players={shared.whitelist} hint="They can join every server whose whitelist is on." />
              <SharedList list="bans" title="Bans" players={shared.bans} hint="They cannot join any server. Someone who is online is thrown out." />
            </Columns>
            <Servers shared={shared} />
          </>
        )}
      </QueryView>
    </Page>
  );
}

function SharedList({ list, title, players, hint }: { list: ListName; title: string; players: Shared[ListName]; hint: string }) {
  const share = useShare();
  return (
    <Section title={title} description={hint}>
      <Stack>
        {players.length === 0 ? <Text tone="muted">Nobody</Text> : (
          <EntryList label={title} entries={players.map((p) => ({
            key: p.name, title: p.name, note: <>{p.reason && `${p.reason}. `}{p.added_by}, <Time value={p.added_at} /></>,
            end: <IconButton icon="close" label={`Remove ${p.name} from ${title.toLowerCase()}`} disabled={share.isPending} onClick={() => share.mutate(removing(list, p.name))} />,
          }))} />
        )}
        <AddPlayer ban={list === "bans"} busy={share.isPending} onAdd={(p) => share.mutateAsync(adding(list, [p]))} />
      </Stack>
    </Section>
  );
}

function Servers({ shared: { servers, whitelist } }: { shared: Shared }) {
  const open = servers.filter((s) => !s.whitelist_enabled);
  return (
    <Section title="Servers" description="A server gets changes within seconds, or once it runs." flush>
      {whitelist.length > 0 && open.length > 0 && (
        <Inset><Notice tone="warn" title={`The whitelist is off on ${count(open.length, "server")}`}>Everyone who is not banned can join there. Turn it on in the settings of each server.</Notice></Inset>
      )}
      <DataTable label="Servers" rows={servers} rowKey={(s) => s.instance_id} empty={<EmptyState title="No servers yet">New servers get these lists by themselves.</EmptyState>} columns={[
        { header: "Server", cell: (s) => <TextLink to={`/servers/${s.instance_id}/players`}>{s.name}</TextLink> },
        { header: "Lists", cell: (s) => <Progress server={s} /> },
        { header: "Whitelist", cell: (s) => s.whitelist_enabled ? "On" : <>Off. <TextLink to={`/servers/${s.instance_id}/settings`}>Change</TextLink></> },
      ]} />
    </Section>
  );
}

function Progress({ server: s }: { server: Server }) {
  switch (s.state) {
    case "synced": return <Status tone="good">Up to date</Status>;
    case "failed": return <Stack gap="none"><Status tone="bad">Did not work. It is tried again</Status><Text tone="muted" size="small">{s.problem}</Text></Stack>;
    case "waiting": return s.running ? <Status tone="busy">Updating</Status> : <Status tone="idle">Waits until it runs</Status>;
  }
}
