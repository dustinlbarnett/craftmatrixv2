import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, CheckboxField, DataTable, Dialog, EmptyState, Form, FormActions, Notice, Row, Section, Segments, Stack, Text, TextLink, WorldMap } from "@/components";
import type { View } from "@/lib/worldmap";
import { RestartButton } from "../packs/parts";
import { QueryView } from "../QueryView";
import { useServer } from "../servers/ServerPage";
import { dimensionName, tileAddress } from "./worlds";

type LiveMap = Schema["LiveMap"];
type Player = LiveMap["players"][number];

/** The world from above, with everyone who plays. */
export function MapTab() {
  const server = useServer();
  const query = useQuery({
    ...queries.map(server.id),
    // The server writes down where players are every 3 seconds.
    refetchInterval: (q) => (q.state.data?.state === "on" && server.state === "running" ? 4_000 : false),
  });
  return (
    <QueryView query={query}>
      {(map) => {
        if (map.state === "not_supported") return <EmptyState title="No map here">Only Java servers have one.</EmptyState>;
        if (map.state === "off") return <Off />;
        return (
          <Stack gap="loose">
            {map.state === "waiting"
              ? <Notice title="The map is there after the next restart" actions={<RestartButton />}>It is installed when the server restarts.</Notice>
              : map.maps.length === 0 ? <Notice title="The map is there once the server has started" />
                : <World map={map} />}
            <End />
          </Stack>
        );
      }}
    </QueryView>
  );
}

const about = "See the world from above and where everyone is, including spectators and invisible players. Only Operators and Admins can open the map.";

function Off() {
  const server = useServer();
  const admin = useMay("admin", server.id);
  const [open, setOpen] = useState(false);
  return (
    <Section title="A live map of this server" description={about}>
      <Row spread>
        <Text tone="muted">The map is off.</Text>
        {admin && <Button kind="primary" onClick={() => setOpen(true)} disabled={server.active_job_id !== null}>Turn on map</Button>}
      </Row>
      {open && <Change on onClose={() => setOpen(false)} />}
    </Section>
  );
}

function World({ map }: { map: LiveMap }) {
  const server = useServer();
  // Until somebody picks a world, this is the one with the most players.
  const [first] = useState(() => [...map.maps].sort((a, b) => count(map, b.id) - count(map, a.id))[0]!.id);
  const [world, setWorld] = useState(first);
  const [chosen, setChosen] = useState<string>();
  const [view, setView] = useState<View>(() => start(map, first));
  const open = map.maps.some((m) => m.id === world) ? world : map.maps[0]!.id;
  const show = (id: string, to: View) => { setWorld(id); setView(to); };
  const names = new Map(map.maps.map((m) => [m.id, dimensionName(m.dimension)]));
  return (
    <>
      <Section flush title={names.get(open)!} description={server.state === "running" ? "New parts show up about a minute after players find them." : "This is how the world looked when the server last ran."}
        actions={map.maps.length > 1 && <Segments label="World" value={open} onChange={(id) => { setChosen(undefined); show(id, start(map, id)); }}
          options={map.maps.map((m) => ({ value: m.id, label: names.get(m.id)! }))} />}>
        <WorldMap key={open} label={`Map of ${names.get(open)}`} world={`${server.id}/${open}`} address={(tile) => tileAddress(server.id, open, tile)} view={view} onView={setView} chosen={chosen}
          markers={map.players.filter((p) => p.map === open).map((p) => ({ key: p.uuid, name: p.name, x: p.x, z: p.z, yaw: p.yaw }))}
          blank="Nothing is drawn here yet. The map shows where players have been, and a large world takes a while at first." />
      </Section>
      <Section title="Who is where" flush>
        <DataTable<Player> label="Players on the map" rows={[...map.players].sort((a, b) => a.name.localeCompare(b.name))} rowKey={(p) => p.uuid}
          empty={<EmptyState title="Nobody is playing" />}
          columns={[
            { header: "Player", cell: (p) => <Text strong>{p.name}</Text> },
            { header: "World", cell: (p) => names.get(p.map) ?? p.map },
            { header: "Place", cell: (p) => <Text mono>{[p.x, p.y, p.z].map(Math.floor).join(", ")}</Text> },
            { header: "On the map", cell: (p) => <Button small label={`Show ${p.name} on the map`} onClick={() => { setChosen(p.uuid); show(p.map, { x: p.x, z: p.z, scale: Math.max(1, view.scale) }); }}>Show</Button> },
          ]} />
      </Section>
    </>
  );
}

const count = (map: LiveMap, id: string) => map.players.filter((p) => p.map === id).length;

/** Begins at a player if there is one, and else in the middle of the world. */
function start(map: LiveMap, id: string): View {
  const player = map.players.find((p) => p.map === id);
  return { x: player?.x ?? 0, z: player?.z ?? 0, scale: 0.5 };
}

function End() {
  const server = useServer();
  const admin = useMay("admin", server.id);
  const [open, setOpen] = useState(false);
  if (!admin) return null;
  return (
    <Row>
      <Button onClick={() => setOpen(true)} disabled={server.active_job_id !== null}>Turn off map</Button>
      {open && <Change on={false} onClose={() => setOpen(false)} />}
    </Row>
  );
}

function Change({ on, onClose }: { on: boolean; onClose: () => void }) {
  const server = useServer();
  const stopped = server.state === "stopped";
  const [now, setNow] = useState(!stopped);
  const [eula, setEula] = useState(false);
  const save = useAction(() => call(api.PUT("/instances/{id}/map", {
    params: { path: { id: server.id } }, body: { enabled: on, eula_accepted: on && eula, restart: now && !stopped, warning_seconds: 30 },
  })), { quiet: true, changes: [["instance", server.id], ["instances"]], onSuccess: onClose });
  return (
    <Dialog title={on ? `Turn on the map of ${server.name}?` : `Turn off the map of ${server.name}?`} onClose={onClose}
      description={on ? <>This installs <TextLink to="https://bluemap.bluecolored.de/">BlueMap</TextLink>, which draws the map on the host. No port is opened, and players notice nothing.</> : "This removes BlueMap and deletes what it has drawn. The world itself stays as it is."}>
      <Form onSubmit={() => save.mutate()}>
        {on && <Notice>Drawing a large world for the first time can keep one processor core busy for hours. The map needs about 30 MB of disk, and more as the world grows. Backups leave it out.</Notice>}
        {on && <CheckboxField label={<>I accept the <TextLink to="https://www.minecraft.net/eula">Minecraft EULA</TextLink> and own Minecraft: Java Edition</>} checked={eula} onChange={setEula} required
          hint="BlueMap downloads the game from Mojang to get the colors of blocks." />}
        {!stopped && <CheckboxField label={`Restart ${server.name} now`} checked={now} onChange={setNow} hint="Players in it are warned 30 seconds before. Otherwise the change waits for the next restart." />}
        {save.error && <Notice tone="bad">{messageOf(save.error)}</Notice>}
        <FormActions><Button onClick={onClose}>Cancel</Button><Button submit kind={on ? "primary" : "danger"} busy={save.isPending}>{on ? "Turn on" : "Turn off"}</Button></FormActions>
      </Form>
    </Dialog>
  );
}
