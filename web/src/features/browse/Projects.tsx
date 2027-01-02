import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, queries, type Schema } from "@/api";
import { Button, Dialog, EmptyState, Form, FormActions, LinkButton, SelectField, TextField, useToast } from "@/components";
import { useAddress } from "@/lib/address";
import { isRelease } from "@/lib/version";
import { AddDataPack } from "../packs/DataPacks";
import { AddResourcePack } from "../packs/ResourcePack";
import { ProjectSearch, sourcesFor, uploadPage, VersionDialog, type Project, type Wanted } from "../plugins/FindPlugins";
import { ForServer } from "../servers/ServerPage";
import { QueryView } from "../QueryView";
import { software, softwareNames } from "../words";
import { narrowed, runs, serversFor, type Kind } from "./sections";

type Instance = Schema["Instance"];

const words: Record<Kind, Wanted["kind"]> = { plugin: "plugin", mod: "mod", data_pack: "data pack", resource_pack: "resource pack" };
/** Tells the packs from what the software of a server runs. */
const packOf = (kind: Kind) => (kind === "data_pack" || kind === "resource_pack" ? kind : undefined);
/** All kinds of server take packs, so their software makes no difference. */
const bySoftware = (kind: Kind) => (packOf(kind) ? [] : runs[kind]);
const labelOf = (s: Instance) => `${s.name}, ${software(s)}`;

/** Finds something for any server, or for the one that is chosen as a filter. Adding it asks which server gets it. */
export function Projects({ kind, players }: { kind: Kind; /** Only mods that players need not install, or only the others. */ players?: "nothing" | "required" }) {
  const servers = serversFor(kind, useQuery(queries.instances()).data ?? []);
  const [{ fits, version: sent }, setAsked] = useAddress({ fits: "", version: "" });
  const setSent = (v: string) => setAsked({ version: v });
  const [version, setVersion] = useState(sent);
  const narrow = narrowed(fits, kind, servers);
  const { server } = narrow;
  const content = packOf(kind);
  const plugins = useQuery({ ...queries.plugins(server?.id ?? ""), enabled: server !== undefined && !content }).data;
  const dataPacks = useQuery({ ...queries.dataPacks(server?.id ?? ""), enabled: server !== undefined && kind === "data_pack" }).data;
  const resourcePack = useQuery({ ...queries.resourcePack(server?.id ?? ""), enabled: server !== undefined && kind === "resource_pack" }).data;
  const pack = resourcePack?.waiting?.state === "pending" ? resourcePack.waiting.pack : resourcePack?.active;
  const installed = plugins ? (plugins.staged?.state === "staged" ? [...plugins.items, ...plugins.staged.items] : plugins.items) : (dataPacks?.items ?? (pack ? [pack] : []));
  const hasVersion = !server && narrow.software !== "velocity"; // a proxy has none of its own
  const wrong = hasVersion && version.trim() !== "" && !isRelease(version.trim());
  const minecraft = hasVersion ? sent : "";
  return (
    <ProjectSearch kind={words[kind]} of={kind} description={server ? `Shows only what fits ${labelOf(server)}.` : "Pick one, and then the server that gets it."}
      sources={players === "nothing" ? ["modrinth"] : content ? ["modrinth", "curseforge"] : sourcesFor(kind === "mod" ? "fabric" : narrow.software)}
      name={["browse", kind, players, narrow.software, server?.id, minecraft]}
      ask={(query) => server
        ? call(api.GET("/instances/{id}/plugins/search", { params: { path: { id: server.id }, query: { content, players, ...query } } }))
        : call(api.GET("/projects", { params: { query: { kind, players, software: content ? undefined : narrow.software || undefined, minecraft_version: minecraft || undefined, ...query } } }))}
      installed={installed}
      add={(project, onClose) => <AddTo project={project} kind={kind} servers={servers} server={server} onClose={onClose} />}
      byHand={server ? `upload it on the page of ${server.name}` : "upload it on the page of the server that gets it"}
      filtered={fits !== "" || minecraft !== ""} invalid={wrong} onSend={() => setSent(version.trim())}
      filters={<>
        <SelectField label="Fits" value={fits} onChange={(f) => setAsked({ fits: f })} placeholder="Any server"
          options={[...bySoftware(kind).map((s) => ({ value: s as string, label: s === "velocity" ? "Any Velocity proxy" : `Any ${softwareNames[s]} server` })), ...servers.map((s) => ({ value: s.id, label: labelOf(s) }))]} />
        {hasVersion && <TextField label="Minecraft version" value={version} onChange={(v) => { setVersion(v); if (!v) setSent(""); }} placeholder="Any" maxLength={20} error={wrong ? "Write it like 1.21.1" : null} />}
      </>} />
  );
}

/** Asks for the server first, unless there is one, and then for the version. */
function AddTo({ project, kind, servers, server: given, onClose }: { project: Project; kind: Kind; servers: Instance[]; server?: Instance; onClose: () => void }) {
  const say = useToast();
  const [chosen, setChosen] = useState<string | null>(null);
  // From the list, so that it is up to date.
  const server = given ?? servers.find((s) => s.id === chosen);
  if (!server) return <ChooseServer project={project} kind={kind} servers={servers} onChoose={setChosen} onClose={onClose} />;
  const props = { project, onClose, onAdded: () => say("good", `${project.name} goes to ${server.name}`, uploadPage(server.id, packOf(kind))) };
  return (
    <ForServer server={server}>
      {kind === "data_pack" ? <AddDataPack project={project} onClose={onClose} /> : kind === "resource_pack" ? <AddResourcePack {...props} /> : <VersionDialog {...props} />}
    </ForServer>
  );
}

const needed: Record<Kind, string> = { plugin: "a Paper server or a Velocity proxy", mod: "a Fabric, Forge or NeoForge server", data_pack: "a Java server", resource_pack: "a Java server" };

function ChooseServer({ project, kind, servers, onChoose, onClose }: { project: Project; kind: Kind; servers: Instance[]; onChoose: (id: string) => void; onClose: () => void }) {
  const [picked, setPicked] = useState(servers.length === 1 ? servers[0]!.id : "");
  const loaded = useQuery(queries.instances());
  return (
    <Dialog title={`Add ${project.name}`} description="Next you see the versions that fit the server." onClose={onClose}>
      <QueryView query={loaded}>
        {() => servers.length === 0
          ? <EmptyState title="No server can use it yet" actions={<LinkButton kind="primary" icon="add" to="/deploy">New server</LinkButton>}>{`It needs ${needed[kind]}.`}</EmptyState>
          : (
            <Form onSubmit={() => onChoose(picked)}>
              <SelectField label="Server" value={picked} onChange={setPicked} placeholder="Choose a server" required options={servers.map((s) => ({ value: s.id, label: labelOf(s) }))} />
              <FormActions><Button onClick={onClose}>Cancel</Button><Button submit kind="primary">Continue</Button></FormActions>
            </Form>
          )}
      </QueryView>
    </Dialog>
  );
}
