import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, CheckboxField, DataTable, Dialog, EmptyState, EntryList, Form, FormActions, Notice, Row, Section, Stack, Status, SwitchField, Text, TextLink } from "@/components";
import { RestartButton } from "../packs/parts";
import { QueryView } from "../QueryView";
import { useServer } from "../servers/ServerPage";

type Lobby = Schema["Lobby"];
type Target = Lobby["servers"][number];

const states: Record<Target["state"], { tone: "good" | "warn" | "bad"; text: string }> = {
  online: { tone: "good", text: "Open" }, starting: { tone: "warn", text: "Closed while it starts" }, offline: { tone: "bad", text: "Closed, the server is down" },
};

/** Portals in a lobby to the other servers behind its proxy. */
export function PortalsTab() {
  const server = useServer();
  const admin = useMay("admin", server.id);
  // Spots are marked in the game, which nobody tells the console.
  const query = useQuery({ ...queries.lobby(server.id), refetchInterval: (q) => (q.state.data?.state === "on" && server.state === "running" ? 15_000 : false) });
  return (
    <QueryView query={query}>
      {(lobby) => {
        if (lobby.state === "not_supported") return <EmptyState title="No portals here">They need a server with Paper for Minecraft 1.20 or newer.</EmptyState>;
        if (lobby.state === "off") return <Off lobby={lobby} />;
        return (
          <Stack gap="loose">
            {lobby.state === "waiting" && <Notice title="The portals are there after the next restart" actions={<RestartButton />}>The plugin for them is installed when the server restarts.</Notice>}
            {!lobby.proxy_id && <Notice tone="warn" title="This server is behind no proxy">Portals lead to the other servers behind the same proxy, so there are none now.</Notice>}
            {lobby.proxy_answers === false && <Notice tone="bad" title="The portals do not work">The proxy does not answer the lobby. In its velocity.toml, <Text mono>bungee-plugin-message-channel</Text> has to be true, which it is unless someone changed it.</Notice>}
            <Targets lobby={lobby} />
            {admin && lobby.state === "on" && <Guide lobby={lobby} />}
            {admin && <End lobby={lobby} />}
          </Stack>
        );
      }}
    </QueryView>
  );
}

function Off({ lobby }: { lobby: Lobby }) {
  const server = useServer();
  const admin = useMay("admin", server.id);
  const [open, setOpen] = useState(false);
  return (
    <Section title="Portals to your other servers" description="Players walk through a portal in this server to get to another one. Each server behind the same proxy gets a portal by itself, and it goes when the server does.">
      <Row spread>
        <Text tone="muted">There are none now.</Text>
        {admin && <Button kind="primary" onClick={() => setOpen(true)} disabled={server.active_job_id !== null}>Turn on portals</Button>}
      </Row>
      {open && <Change lobby={lobby} on onClose={() => setOpen(false)} />}
    </Section>
  );
}

function Targets({ lobby }: { lobby: Lobby }) {
  const server = useServer();
  const admin = useMay("admin", server.id);
  const save = useAction((hidden: string[]) => call(api.PUT("/instances/{id}/lobby", { params: { path: { id: server.id } }, body: { hidden } })), { changes: [["instance", server.id, "lobby"]] });
  const hidden = lobby.servers.filter((s) => s.hidden).map((s) => s.backend_id);
  const spot = (s: Target) => s.hidden ? "None wanted" : s.spot !== null ? `Spot ${s.spot}` : lobby.spots === null ? "Not known now" : "No free spot";
  return (
    <Section title="Where portals lead" flush description="These are the other servers behind the proxy. Changes reach the lobby within seconds, without a restart.">
      <DataTable label="Servers with a portal" rows={lobby.servers} rowKey={(s) => s.backend_id}
        empty={<EmptyState title="No other servers">Add servers to the proxy, and they get a portal here.</EmptyState>}
        columns={[
          { header: "Server", cell: (s) => (s.server_id ? <TextLink to={`/servers/${s.server_id}`}>{s.alias}</TextLink> : <Text strong>{s.alias}</Text>) },
          { header: "Place", cell: (s) => (!s.hidden && s.spot === null && lobby.spots !== null ? <Status tone="warn">{spot(s)}</Status> : <Text tone={s.hidden || s.spot === null ? "muted" : undefined}>{spot(s)}</Text>) },
          { header: "Portal", cell: (s) => (s.hidden || (lobby.spots !== null && s.spot === null) ? <Text tone="muted">None</Text> : <Status tone={states[s.state].tone}>{states[s.state].text}</Status>) },
          {
            header: "Wanted",
            cell: (s) => admin
              ? <SwitchField hideLabel label={`Portal to ${s.alias}`} checked={!s.hidden} disabled={save.isPending} onChange={(on) => save.mutate(on ? hidden.filter((id) => id !== s.backend_id) : [...hidden, s.backend_id])} />
              : <Text>{s.hidden ? "No" : "Yes"}</Text>,
          },
        ]} />
    </Section>
  );
}

/** What has to be done in the game, because only there people see where a portal fits. */
function Guide({ lobby }: { lobby: Lobby }) {
  const server = useServer();
  return (
    <Section title="Mark spots in the game" description="A spot is a frame of 4 by 5 blocks. Mark a few more than you have servers, and new servers fill them.">
      <Stack>
        {lobby.spots === 0 && <Notice tone="warn">There is no spot yet, so there are no portals.</Notice>}
        <EntryList ordered label="How to mark a spot" entries={[
          { key: "join", title: "Join the lobby as an operator", note: <>Make yourself one on the <TextLink to={`/servers/${server.id}/players`}>Players</TextLink> tab.</> },
          { key: "look", title: "Look at the floor where the portal should stand", note: "It faces you, and needs 4 free blocks above the floor." },
          { key: "add", title: <Text mono>/portals add</Text>, note: "The first server without a portal gets the spot." },
        ]} />
        <Text tone="muted" size="small">Look at a portal and use <Text mono>/portals set survival</Text> to choose its server, or <Text mono>/portals remove</Text> to bring back the blocks from before. <Text mono>/portals list</Text> shows all of them.</Text>
      </Stack>
    </Section>
  );
}

function End({ lobby }: { lobby: Lobby }) {
  const server = useServer();
  const [open, setOpen] = useState(false);
  return (
    <Row>
      <Button onClick={() => setOpen(true)} disabled={server.active_job_id !== null}>Turn off portals</Button>
      {open && <Change lobby={lobby} on={false} onClose={() => setOpen(false)} />}
    </Row>
  );
}

function Change({ lobby, on, onClose }: { lobby: Lobby; on: boolean; onClose: () => void }) {
  const server = useServer();
  const stopped = server.state === "stopped";
  const [now, setNow] = useState(!stopped);
  const save = useAction(() => call(api.POST("/instances/{id}/plugin-changes", {
    params: { path: { id: server.id } },
    body: { restart: now && !stopped, changes: [on ? { action: "install", source: "craftmatrix", project_id: "lobby", version_id: lobby.plugin_version } : { action: "remove", source: "craftmatrix", project_id: "lobby" }] },
  })), { quiet: true, changes: [["instance", server.id], ["instances"]], onSuccess: onClose });
  return (
    <Dialog title={on ? `Turn on portals in ${server.name}?` : `Turn off portals in ${server.name}?`} onClose={onClose}
      description={on ? "This installs a small plugin that is part of CraftMatrix. Your other servers and the proxy need nothing." : "This removes the plugin for them."}>
      <Form onSubmit={() => save.mutate()}>
        {!on && <Notice>The frames stay in the world. To bring back the blocks from before, use <Text mono>/portals remove</Text> on each spot first.</Notice>}
        {!stopped && <CheckboxField label={`Restart ${server.name} now`} checked={now} onChange={setNow} hint="Players in it are warned 30 seconds before. Otherwise the change waits for the next restart." />}
        {save.error && <Notice tone="bad">{messageOf(save.error)}</Notice>}
        <FormActions><Button onClick={onClose}>Cancel</Button><Button submit kind={on ? "primary" : "danger"} busy={save.isPending}>{on ? "Turn on" : "Turn off"}</Button></FormActions>
      </Form>
    </Dialog>
  );
}
