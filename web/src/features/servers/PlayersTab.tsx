import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, queries, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, CheckboxField, Columns, ConfirmDialog, EntryList, IconButton, Notice, Row, Section, Stack, Tag, Text, TextLink } from "@/components";
import { AddPlayer } from "../players/AddPlayer";
import { adding, removing as removingFrom, together, type Entry, type ListName } from "../players/lists";
import { useShare } from "../players/useShare";
import { QueryView } from "../QueryView";
import { OnlinePlayers } from "./OnlinePlayers";
import { PlayerHistory } from "./PlayerHistory";
import { useServer } from "./ServerPage";

type Change = Schema["PlayerChange"];
type OnChange = (c: Change) => Promise<unknown>;

export function PlayersTab() {
  const server = useServer();
  const admin = useMay("admin", server.id);
  const bedrock = server.software === "bedrock";
  return (
    <Stack gap="loose">
      <OnlinePlayers />
      <PlayerHistory key={server.id} />
      {admin && (bedrock ? <BedrockPlayers /> : <JavaPlayers />)}
    </Stack>
  );
}

function useChange() {
  const server = useServer();
  return useAction((c: Change) => call(api.POST("/instances/{id}/players", { params: { path: { id: server.id } }, body: { changes: [c] } })), { changes: [["instance", server.id]] });
}

/** Why nothing can be changed for a moment. */
const Busy = () => <Notice title="Wait a moment">The server is busy with another change, such as a restart. You can change its lists again once that is done.</Notice>;

/** Bedrock servers have no bans, and the lists for all servers are for Java players. */
function BedrockPlayers() {
  const server = useServer();
  const change = useChange();
  const off = server.state !== "running" || server.active_job_id !== null || change.isPending;
  const list = { off, onChange: (c: Change) => change.mutateAsync(c) };
  return (
    <>
      {server.active_job_id ? <Busy /> : server.state !== "running" && <Notice>Start the server to change its lists.</Notice>}
      <QueryView query={useQuery(queries.players(server.id))}>
        {(p) => (
          <Columns>
            <Names {...list} bedrock title="Whitelist" names={p.whitelist} add="whitelist_add" remove="whitelist_remove"
              description={server.settings.whitelist_enabled ? "Only these players can join." : "The whitelist is off, so everyone can join. Turn it on under Settings. Bedrock servers have no bans, so this is the way to keep players out."} />
            <Names {...list} bedrock title="Operators" names={p.operators} add="operator_add" remove="operator_remove" description="They can use every command in the game. A player has to join once before you can add them." />
          </Columns>
        )}
      </QueryView>
    </>
  );
}

const nobody: Pick<Schema["SharedPlayers"], "whitelist" | "bans"> = { whitelist: [], bans: [] };

function JavaPlayers() {
  const server = useServer();
  const everywhere = useMay("admin");
  const query = useQuery(queries.players(server.id));
  const shared = useQuery({ ...queries.sharedPlayers(), enabled: everywhere });
  const change = useChange();
  // The lists for all servers are on their way here with a job of their own.
  const updating = shared.data?.servers.some((s) => s.instance_id === server.id && s.state === "waiting");
  const off = server.state !== "running" || server.active_job_id !== null || updating || change.isPending;
  const list = { off, onChange: (c: Change) => change.mutateAsync(c) };
  return (
    <>
      {server.active_job_id || updating ? <Busy /> : server.state !== "running" && <Notice>Start the server to change its own entries. They live in the server's own files. Changes for all servers reach it once it runs.</Notice>}
      <QueryView query={query}>
        {(p) => {
          const lists = (all: typeof nobody) => (
              <Columns>
                <Shareable {...list} list="whitelist" title="Whitelist" add="whitelist_add" remove="whitelist_remove" entries={together(p.whitelist.map((name) => ({ name })), all.whitelist)}
                  hint={server.settings.whitelist_enabled ? "Only these players can join." : "The whitelist is off, so everyone can join. Turn it on under Settings."} />
                <Names {...list} title="Operators" names={p.operators} add="operator_add" remove="operator_remove" description="They can use every command in the game." />
                <Shareable {...list} list="bans" title="Bans" add="ban" remove="unban" entries={together(p.bans, all.bans)} hint="They cannot join." />
              </Columns>
          );
          return everywhere ? <QueryView query={shared}>{lists}</QueryView> : lists(nobody);
        }}
      </QueryView>
    </>
  );
}

/** A list that only this server has. */
function Names({ title, description, names, add, remove, bedrock, off, onChange }: {
  title: string; description: string; names: string[]; add: Change["action"]; remove: Change["action"]; bedrock?: boolean; off: boolean; onChange: OnChange;
}) {
  return (
    <Section title={title} description={description}>
      <Stack>
        {names.length === 0 ? <Text tone="muted">Nobody</Text> : (
          <EntryList label={title} entries={names.map((name) => ({
            key: name, title: name, end: <Remove name={name} from={title.toLowerCase()} off={off} onClick={() => onChange({ action: remove, name })} />,
          }))} />
        )}
        <AddPlayer ban={false} bedrock={bedrock} off={off} where={bedrock ? `to ${title.toLowerCase()}` : undefined} onAdd={(p) => onChange({ action: add, ...p })} />
      </Stack>
    </Section>
  );
}

/** A list of this server, with the entries that are meant for all servers. */
function Shareable({ list, title, hint, entries, add, remove, off, onChange }: {
  list: ListName; title: string; hint: string; entries: Entry[]; add: Change["action"]; remove: Change["action"]; off: boolean; onChange: OnChange;
}) {
  const [everywhere, setEverywhere] = useState(false);
  const sharing = useMay("admin");
  const share = useShare();
  const [removing, setRemoving] = useState<Entry | null>(null);
  // Here the name would change nothing, and a new reason for a ban would be lost.
  const covered = (name: string) => !everywhere && entries.some((e) => e.shared && e.name.toLowerCase() === name.toLowerCase())
    ? `${name} is on the list for all servers already.${list === "bans" ? " Tick On all servers to give a new reason." : ""}` : null;
  const own = entries.filter((e) => !e.shared);
  return (
    <Section title={title} description={hint}>
      <Stack>
        {entries.length === 0 ? <Text tone="muted">Nobody</Text> : (
          <EntryList label={title} entries={entries.map((e) => ({
            key: e.name, title: e.name, note: [e.reason, e.here ? null : "Not on this server yet"].filter(Boolean).join(". "),
            end: e.shared ? (
              <Row>
                <Tag>All servers</Tag>
                <IconButton icon="close" label={`Remove ${e.name} from ${title.toLowerCase()} on all servers`} disabled={share.isPending} onClick={() => setRemoving(e)} />
              </Row>
            ) : (
              <Row>
                {sharing && <IconButton icon="everywhere" label={`Use ${e.name} on all servers`} disabled={share.isPending} onClick={() => share.mutate(adding(list, [e]))} />}
                <Remove name={e.name} from={title.toLowerCase()} off={off} onClick={() => onChange({ action: remove, name: e.name })} />
              </Row>
            ),
          }))} />
        )}
        {sharing && own.length > 1 && <Row><Button small icon="everywhere" disabled={share.isPending} onClick={() => share.mutate(adding(list, own.slice(0, 1000)))}>Use all on all servers</Button></Row>}
        {own.length < entries.length && <Text tone="muted" size="small">See the lists for all servers under <TextLink to="/players">Bans and whitelist</TextLink>.</Text>}
        <AddPlayer ban={list === "bans"} where={`${list === "bans" ? "on" : "to"} ${everywhere ? "all servers" : "this server"}`} off={off && !everywhere} problem={covered} busy={share.isPending} onAdd={(p) => (everywhere ? share.mutateAsync(adding(list, [p])) : onChange({ action: add, ...p }))}>
          {sharing && <CheckboxField label="On all servers" checked={everywhere} onChange={setEverywhere} />}
        </AddPlayer>
        {removing && (
          <ConfirmDialog title={list === "bans" ? `Lift the ban of ${removing.name} everywhere?` : `Take ${removing.name} off every whitelist?`} action={list === "bans" ? "Lift the ban" : "Remove"} busy={share.isPending}
            description="This entry is for all servers, so it goes from each of them."
            onConfirm={() => share.mutate(removingFrom(list, removing.name), { onSuccess: () => setRemoving(null) })} onClose={() => setRemoving(null)} />
        )}
      </Stack>
    </Section>
  );
}

function Remove({ name, from, off, onClick }: { name: string; from: string; off: boolean; onClick: () => Promise<unknown> }) {
  return <IconButton icon="close" label={`Remove ${name} from ${from}`} disabled={off} onClick={() => void onClick().catch(() => { /* already reported */ })} />;
}
