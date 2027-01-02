import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { queries } from "@/api";
import { useMay } from "@/app/session";
import { Columns, EntryList, LinkButton, Notice, Section, Stack, Status, Tag, Text, TextLink } from "@/components";
import { count } from "@/lib/format";
import { RestartButton } from "../packs/parts";
import { QueryView } from "../QueryView";
import { useServer } from "../servers/ServerPage";
import { useWaiting } from "../servers/waiting";
import { runsMods } from "../words";
import { KindSwitch } from "./KindSwitch";
import { addonRows, dataPackRows, pluginRows, resourcePackRows, type Row } from "./rows";

/** Everything that customizes a server, with a way to add more of each kind. */
export function CustomizationsTab() {
  const server = useServer();
  const waiting = useWaiting(server).some((w) => ["plugins", "pack", "addons"].includes(w.key));
  return (
    <Stack gap="loose">
      <KindSwitch view="customizations" />
      {waiting && <Notice title="Changes are waiting for the next restart" actions={<RestartButton />} />}
      {server.software === "bedrock" ? <Bedrock /> : <Java />}
    </Stack>
  );
}

function Java() {
  const server = useServer();
  const mods = runsMods(server);
  const plugins = useQuery(queries.plugins(server.id));
  const dataPacks = useQuery(queries.dataPacks(server.id));
  const resourcePack = useQuery(queries.resourcePack(server.id));
  const pack = plugins.data?.modpack;
  const waiting = resourcePack.data?.waiting;
  const offered = waiting?.state === "pending" ? waiting.pack : resourcePack.data?.active;
  const page = `/servers/${server.id}`;
  const word = mods ? "mod" : "plugin";
  return (
    <>
      <Columns min="wide">
        <Kind title={mods ? "Mods" : "Plugins"} word={word} manage={`${page}/plugins`} add={{ to: `${page}/plugins#add`, label: `Add ${word}s` }}
          query={plugins} rows={pluginRows} failed={plugins.data?.staged?.state === "failed"}
          description={pack ? `From ${pack.name ?? "a modpack"}. Players need the same mods.` : mods ? "New content. Players often need the same mods." : "New features. Players need nothing for them."} />
        <Kind title="Data packs" word="data pack" manage={`${page}/packs`} add={{ to: `${page}/packs#add`, label: "Add data packs" }} query={dataPacks} rows={dataPackRows}
          description="Changes to recipes, loot and landscapes." />
        <Kind title="Resource pack" word="resource pack" manage={`${page}/packs?view=resource-pack`} add={{ to: `${page}/packs?view=resource-pack#add`, label: offered ? "Change resource pack" : "Add resource pack" }}
          query={resourcePack} rows={resourcePackRows} failed={waiting?.state === "failed"}
          description="The look and sound of the game. One at a time." />
        <World />
      </Columns>
      <Elsewhere mods={mods} modpack={pack != null} />
    </>
  );
}

function Bedrock() {
  const server = useServer();
  const query = useQuery(queries.addons(server.id));
  const kind = { query, manage: `/servers/${server.id}/addons` };
  const browse = `/browse/addons?server=${server.id}`;
  return (
    <>
      <Columns min="wide">
        <Kind {...kind} title="Add-ons" word="add-on" add={{ to: browse, label: "Add add-ons" }} rows={(d) => addonRows(d, "addon")}
          description="A behavior pack and a resource pack together." />
        <Kind {...kind} title="Behavior packs" word="behavior pack" add={{ to: browse, label: "Add behavior packs" }} rows={(d) => addonRows(d, "behavior")}
          description="Changes to how the game works." />
        <Kind {...kind} title="Resource packs" word="resource pack" add={{ to: browse, label: "Add resource packs" }} rows={(d) => addonRows(d, "resource")}
          description="How the game looks and sounds." />
        <World bedrock />
      </Columns>
      <Text tone="muted" size="small" block>Bedrock servers cannot run plugins or mods, and add-ons take their place.</Text>
    </>
  );
}

const shown = 6;
const nextWords = { added: "Added at the next restart", changed: "Changes at the next restart", removed: "Goes at the next restart" };

type KindProps<T> = {
  title: string;
  /** One of them. */
  word: string;
  description: string;
  /** The page where they are managed. */
  manage: string;
  /** The button shows the first word, because the title says the rest. */
  add: { to: string; label: string };
  query: UseQueryResult<T>;
  rows: (data: T) => Row[];
  /** Whether the server did not start with the last change. */
  failed?: boolean;
};

function Kind<T>({ title, word, description, manage, add, query, rows, failed }: KindProps<T>) {
  const admin = useMay("admin", useServer().id);
  return (
    <Section title={title} description={description} actions={admin && <LinkButton small icon={add.label.startsWith("Add") ? "add" : undefined} label={add.label} to={add.to}>{add.label.split(" ")[0]}</LinkButton>}>
      <QueryView query={query}>
        {(data) => {
          const list = rows(data);
          return (
            <Stack>
              {failed && <Notice tone="bad" title="The last change did not work" actions={<LinkButton small to={manage}>See why</LinkButton>}>The server went back to what it had before.</Notice>}
              {list.length === 0 ? <Text tone="muted">{`No ${title.toLowerCase()} yet`}</Text> : <>
                <EntryList label={title} entries={list.slice(0, shown).map((r) => ({
                  key: r.key, title: r.url ? <TextLink to={r.url}>{r.name}</TextLink> : r.name,
                  note: [r.version, r.next && nextWords[r.next]].filter(Boolean).join(". ") || undefined, end: <State row={r} />,
                }))} />
                <TextLink to={manage}>{list.length > shown ? `Show all ${count(list.length, word)}` : admin ? `Manage ${title.toLowerCase()}` : `Show ${title.toLowerCase()}`}</TextLink>
              </>}
            </Stack>
          );
        }}
      </QueryView>
    </Section>
  );
}

function State({ row }: { row: Row }): ReactNode {
  if (row.next === "removed") return null;
  if (row.problem) return <Status tone="warn">{row.problem}</Status>;
  if (!row.enabled) return <Status tone="idle">Off</Status>;
  return row.update ? <Tag>{`${row.update} available`}</Tag> : null;
}

function World({ bedrock = false }: { bedrock?: boolean }) {
  const server = useServer();
  const admin = useMay("admin");
  return (
    <Section title="World" description={bedrock ? "A world from the Bedrock game, as a .mcworld file." : "An adventure map or another finished world."}
      actions={admin && <LinkButton small icon="world" label="Replace world" to={`/${bedrock ? "import" : "browse/worlds"}?server=${server.id}`}>Replace</LinkButton>}>
      <Text tone="muted">{bedrock ? "It takes the place of the world that is there, and of its add-ons and packs. Settings stay." : `It takes the place of the world that is there, and of its data packs. ${runsMods(server) ? "Mods" : "Plugins"} and settings stay.`}</Text>
    </Section>
  );
}

/** Says where the kinds are that this server cannot use. */
function Elsewhere({ mods, modpack }: { mods: boolean; modpack: boolean }) {
  const admin = useMay("admin");
  const packs = admin ? <TextLink to="/browse/modpacks">modpack</TextLink> : "modpack";
  return (
    <Text tone="muted" size="small" block>
      {!mods ? <>Mods need a Fabric, Forge or NeoForge server. A {packs} becomes a new server of its own.</>
        : modpack ? "Plugins need a Paper server."
          : <>Plugins need a Paper server. A {packs} becomes a new server of its own.</>}
    </Text>
  );
}
