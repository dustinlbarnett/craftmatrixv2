import { useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { useLocation, useNavigate, useSearchParams } from "react-router";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import {
  Button, CheckboxField, ChoiceField, ConfirmDialog, EmptyState, EntryList, Facts, FileField, Form, FormActions, LinkButton, List, Loading, Notice, Page, Progress, Row, Section, SelectField, Stack, Text, Time, WizardSteps, useMissing,
} from "@/components";
import { bytes, count } from "@/lib/format";
import { receive } from "@/lib/handed";
import { worldFit } from "@/lib/version";
import { QueryView } from "../QueryView";
import { transferAt } from "@/lib/transfers";
import { useKept } from "../drafts";
import { canBackUp } from "../backups/targets";
import { whoIsOn, WarningFields } from "../servers/ServerActions";
import { software } from "../words";
import { Summary } from "./DeployPage";
import { emptyPlan, nameProblem, ownId, ownTemplate, toRequest, withAccess, withTemplate, type Plan } from "./plan";
import { EulaField, JoinFields, ResourceFields, TemplateFields, usePlacement, WorldVersion } from "./PlanFields";
import { hint, useUpload } from "./upload";

type Import = Schema["Import"];
type Content = Import["content"];
type World = NonNullable<Import["inspection"]>["worlds"][number];

const steps = ["What to import", "Files", "Server"];
const contents: Record<Content, { label: string; description: string; limit: number }> = {
  world: { label: "A world", description: "A world folder, or a .mcworld file from the Bedrock game. It gets a new server. Up to 4 GB.", limit: 4 },
  server: { label: "A whole server", description: "World, plugins and settings. Up to 20 GB.", limit: 20 },
  proxy: { label: "A Velocity proxy", description: "Its settings and plugins. Every server behind it is listed too, and you import those after it.", limit: 20 },
};
/** The same for a server that exists already, which only takes the world. */
const targeted: Partial<Record<Content, string>> = { world: "Only the world folder. Up to 4 GB.", server: "Only its world is used. Up to 20 GB." };
/** What a field for these files accepts. */
const archives = ".zip,.gz,.mcworld";
const isBedrock = (w: World | undefined) => w?.edition === "bedrock";
const versionOf = (w: World) => (w.minecraft_version ? `${isBedrock(w) ? "Bedrock" : "Minecraft"} ${w.minecraft_version}` : isBedrock(w) ? "Bedrock, version not known" : "Version not known");
const parent = { to: "/servers", label: "Servers" };

export function ImportPage() {
  const [search, setSearch] = useSearchParams();
  const id = search.get("id");
  const server = useQuery({ ...queries.instance(search.get("server") ?? ""), enabled: search.has("server") }).data;
  return (
    <Page title={server ? `Replace the world of ${server.name}` : "Import"} parent={server ? { to: `/servers/${server.id}`, label: server.name } : parent}
      description={server ? `Its settings${server.software === "bedrock" ? "" : " and plugins"} stay. Nothing changes until the last step.` : "Bring in a world or server that you already have. The original is not changed."}>
      {id ? <Running id={id} /> : search.has("server") && !server ? <Loading /> : <Start key={server?.id} server={server} onCreated={(created) => setSearch((s) => { s.set("id", created.id); return s; }, { replace: true })} />}
    </Page>
  );
}

/** Kept outside React, because a file cannot be stored in the address. */
let chosen: { importId: string; file: File } | null = null;

function Start({ server, onCreated }: { /** Gets the world, instead of a new server. */ server?: Schema["Instance"]; onCreated: (i: Import) => void }) {
  const [search] = useSearchParams();
  const wanted = search.get("content") as Content | null;
  const hosts = useQuery(queries.hosts());
  const imports = useQuery(queries.imports());
  const form = useKept(["import", server?.id, search.get("host"), wanted, search.get("backend")].join(" "), () => ({
    content: wanted && wanted in contents ? wanted : ("world" as Content), hostId: server?.host_id ?? search.get("host") ?? "", from: "upload" as "upload" | "folder", file: null as File | null, item: "",
  }));
  const { set } = form;
  const { content, hostId, from, file, item } = form.value;
  const bedrock = server?.software === "bedrock";
  useEffect(() => receive(/\.(zip|tar\.gz|mcworld)$/i, (given) => set({ file: given.at(-1)! })), []); // eslint-disable-line react-hooks/exhaustive-deps
  const folder = useQuery({ queryKey: ["host", hostId, "import-folder"], queryFn: () => call(api.GET("/hosts/{id}/import-folder", { params: { path: { id: hostId } } })), enabled: from === "folder" && hostId !== "" });
  const limit = contents[content].limit;
  const problem = !file ? null : !/\.(zip|tar\.gz|mcworld)$/.test(file.name) ? "Pack the folder as a .zip or .tar.gz file." : content !== "world" && file.name.endsWith(".mcworld") ? "A .mcworld file has only a world. Choose A world above." : file.size > limit * 1024 ** 3 ? `The file is over ${limit} GB. Put it in the import folder on the host instead.` : null;
  const create = useAction(() => call(api.POST("/imports", { body: { host_id: hostId, content, ...(from === "folder" ? { folder_item: item } : { filename: file!.name, size_bytes: file!.size }) } })), {
    quiet: true, changes: [["imports"]],
    onSuccess: (created) => {
      form.finish();
      if (file && from === "upload") chosen = { importId: created.id, file };
      onCreated(created);
    },
  });
  const { guard, notice } = useMissing(!hostId ? "Choose a host." : from === "upload" ? (file ? problem : "Choose an archive.") : item ? null : "Choose what to import from the folder on the host.");
  const open = imports.data?.filter((i) => ["uploading", "inspecting", "ready"].includes(i.state)) ?? [];
  return (
    <>
      <WizardSteps steps={steps} current={0} />
      {open.length > 0 && (
        <Section title="Not finished yet">
          <EntryList label="Unfinished imports" entries={open.map((i) => ({
            key: i.id, title: i.filename, note: <>{contents[i.content].label}, deleted <Time value={i.expires_at} /></>, end: <Button small onClick={() => onCreated(i)} label={`Continue with ${i.filename}`}>Continue</Button>,
          }))} />
        </Section>
      )}
      {form.notice}
      <Section>
        <Form onSubmit={guard(() => create.mutate())}>
          {server && content === "world" && <Notice actions={<LinkButton small icon="world" to={bedrock ? "/browse/bedrock-worlds" : `/browse/worlds?server=${server.id}`}>Browse worlds</LinkButton>}>Do you want a new one? CurseForge has adventure maps and finished worlds.</Notice>}
          <ChoiceField label="What do you have?" value={content} onChange={(c) => set({ content: c })} options={(Object.keys(contents) as Content[]).filter((c) => !server || (c !== "proxy" && !(bedrock && c === "server"))).map((c) => ({ value: c, label: contents[c].label, description: bedrock ? "A .mcworld file from the game, or a world folder. Up to 4 GB." : server ? targeted[c] : contents[c].description }))} />
          <SelectField label="Host" value={hostId} onChange={(h) => set({ hostId: h, item: "" })} placeholder="Choose a host" hint={server ? `${server.name} runs there` : "The files go straight to it, and the server runs there"} required disabled={server !== undefined}
            options={(hosts.data ?? []).map((h) => ({ value: h.id, label: h.status === "online" ? h.name : `${h.name} (not connected)`, disabled: h.status !== "online" }))} />
          <ChoiceField inline label="Where are the files?" value={from} onChange={(f) => set({ from: f })} options={[
            { value: "upload", label: "On this computer", description: "Upload one archive" },
            { value: "folder", label: "On the host", description: "Copied from its import folder. Best for large worlds" },
          ]} />
          {from === "upload"
            ? <><FileField required label="Archive" accept={archives} file={file} onChange={(f) => set({ file: f })} hint="A .zip, .tar.gz or .mcworld file. If it comes from a server, stop that first, so that the world is complete" />{problem && <Notice tone="bad">{problem}</Notice>}</>
            : !hostId ? <Text tone="muted">Choose a host to see its import folder.</Text> : (
              <QueryView query={folder}>
                {(f) => f.items.length === 0
                  ? <EmptyState title="The import folder is empty">{`Copy the server's folder to ${f.path} on the host.`}</EmptyState>
                  : <ChoiceField required label={`In ${f.path}`} value={item || null} onChange={(i) => set({ item: i })} options={f.items.map((x) => ({ value: x.name, label: x.name, description: <>{x.kind === "archive" ? "Archive" : "Folder"}, <Time value={x.modified_at} /></> }))} />}
              </QueryView>
            )}
          {create.error && <Notice tone="bad">{messageOf(create.error)}</Notice>}
          {!problem && notice}
          <FormActions><LinkButton to={server ? `/servers/${server.id}` : "/servers"} onClick={form.finish}>Cancel</LinkButton><Button submit kind="primary" busy={create.isPending}>Continue</Button></FormActions>
        </Form>
      </Section>
    </>
  );
}

function Running({ id }: { id: string }) {
  const query = useQuery({ ...queries.import(id), refetchInterval: (q) => (q.state.data?.state === "inspecting" ? 2_000 : false) });
  return (
    <QueryView query={query}>
      {(i) => (
        <>
          <WizardSteps steps={steps} current={i.state === "ready" ? 2 : 1} />
          {i.state === "uploading" && i.source === "upload" && <Sending item={i} />}
          {i.state === "uploading" && i.source === "curseforge" && <Fetching item={i} />}
          {(i.state === "inspecting" || (i.state === "uploading" && i.source === "folder")) && <Section><Loading label="Checking the files" /></Section>}
          {i.state === "rejected" && <Ended item={i} title="These files cannot be used">{i.error?.message}</Ended>}
          {i.state === "expired" && <Ended item={i} title="This import has expired">Unfinished imports are deleted after 24 hours.</Ended>}
          {i.state === "consumed" && <Section><EmptyState title="This import is done" actions={i.instance_id && <LinkButton kind="primary" to={`/servers/${i.instance_id}`}>Open the server</LinkButton>} /></Section>}
          {i.state === "ready" && <Configure item={i} />}
        </>
      )}
    </QueryView>
  );
}

/** Names the upload of an import. */
const place = (id: string) => `import ${id}`;

function useCancel(id: string) {
  const navigate = useNavigate();
  return useAction(() => call(api.DELETE("/imports/{id}", { params: { path: { id } } })), { changes: [["imports"]], done: "The import was canceled", onSuccess: () => {
    transferAt(place(id))?.stop();
    void navigate("/import");
  } });
}

function Ended({ item, title, children }: { item: Import; title: string; children: React.ReactNode }) {
  const cancel = useCancel(item.id);
  const pack = item.state === "rejected" && item.content !== "proxy";
  return (
    <Section>
      <EmptyState title={title} actions={<>{pack && <LinkButton to="/browse/modpacks">Browse modpacks</LinkButton>}<Button kind="primary" onClick={() => cancel.mutate()}>Start again</Button></>}>
        {children}{pack && " If this is the server pack of a modpack, add it under Browse modpacks."}
      </EmptyState>
    </Section>
  );
}

function Sending({ item }: { item: Import }) {
  const upload = useUpload(place(item.id));
  const { now } = upload;
  const { search } = useLocation();
  const cancel = useCancel(item.id);
  const [file, setFile] = useState<File | null>(chosen?.importId === item.id ? chosen.file : null);
  const size = item.size_bytes ?? 1;
  const wrong = file !== null && (file.name !== item.filename || file.size !== item.size_bytes);
  const idle = !now;
  return (
    <Section title={`Upload ${item.filename}`}>
      <Stack>
        {idle && !(chosen?.importId === item.id) && <FileField label="Choose the same file again to go on" accept={archives} file={file} onChange={setFile} />}
        {wrong && <Notice tone="bad">{`This is not the file that you started with. That was ${item.filename} with ${bytes(size)}.`}</Notice>}
        {now && <Progress label={`${bytes(now.sent)} of ${bytes(size)}`} value={(now.sent / size) * 100} />}
        {idle && item.received_bytes > 0 && <Text tone="muted">{`${bytes(item.received_bytes)} of ${bytes(size)} is on the host already.`}</Text>}
        {now?.state === "sending" && <Text tone="muted">{hint}</Text>}
        {now?.error && <Notice tone="warn" title="The upload is paused">{now.error}</Notice>}
        <Row spread>
          <Button kind="quiet" onClick={() => cancel.mutate()} busy={cancel.isPending}>Cancel import</Button>
          {idle && <Button kind="primary" icon="import" disabled={!file || wrong} onClick={() => upload.send(file!, item, `/import${search}`)}>Start upload</Button>}
          {now?.state === "sending" && <Button icon="pause" onClick={upload.pause}>Pause</Button>}
          {now?.state === "paused" && <Button kind="primary" onClick={upload.resume}>Resume</Button>}
        </Row>
      </Stack>
    </Section>
  );
}

/** The control plane downloads a world and sends it to the host, so nobody has to wait here. */
function Fetching({ item }: { item: Import }) {
  const cancel = useCancel(item.id);
  const size = item.size_bytes ?? 1;
  return (
    <Section title={`Download ${item.filename}`}>
      <Stack>
        {item.received_bytes === 0
          ? <Loading label={`Downloading ${bytes(size)} from CurseForge`} />
          : <Progress label={`${bytes(item.received_bytes)} of ${bytes(size)} is on the host`} value={(item.received_bytes / size) * 100} />}
        <Text tone="muted">You can leave this page. The download goes on, and waits for you under Import for 24 hours.</Text>
        <Row><Button kind="quiet" onClick={() => cancel.mutate()} busy={cancel.isPending}>Cancel import</Button></Row>
      </Stack>
    </Section>
  );
}

const modes = { modern: "Modern", legacy: "Legacy", bungeeguard: "BungeeGuard", none: "None" };

function Configure({ item }: { item: Import }) {
  const [search] = useSearchParams();
  const found = item.inspection!;
  const { value: { into, world }, set } = useKept(`import ${item.id}`, () => ({ into: search.has("server") ? "existing" : "new", world: "" }));
  const used = found.worlds.find((w) => w.path === world) ?? found.worlds[0];
  // An entry of a proxy that is taken over always gets a new server.
  const choice = item.content !== "proxy" && used && !search.has("proxy");
  return (
    <Stack gap="loose">
      <Section title="What was found">
        <Stack>
          <Facts items={[
            { label: "File", value: item.filename },
            { label: "Size when unpacked", value: bytes(found.unpacked_bytes) },
            ...(used ? [{ label: count(found.worlds.length, "world"), value: versionOf(used) }] : []),
            ...(found.proxy ? [{ label: "Servers behind it", value: String(found.proxy.backends.length) }, { label: "Player forwarding", value: modes[found.proxy.forwarding_mode] }] : []),
          ]} />
          {found.proxy && <EntryList label="Servers behind this proxy" entries={found.proxy.backends.map((b) => ({ key: b.alias, title: b.alias, note: `${b.address}:${b.port}`, end: found.proxy!.landing[0] === b.alias && <Text tone="muted">Players land here first</Text> }))} />}
          {found.warnings.length > 0 && <Notice tone="warn" title="Check these"><List items={found.warnings} /></Notice>}
          {found.worlds.length > 1 && <SelectField label="World to use" value={used!.path} onChange={(w) => set({ world: w })} options={found.worlds.map((w) => ({ value: w.path, label: `${w.path}, ${versionOf(w)}` }))} />}
          {isBedrock(used) && <Notice tone="info" title="The owner of this world starts anew">The game keeps the inventory and position of the person who made the world in a place of its own, which a server does not read. Let them put their things into a chest before the world is exported. Other players keep what they have.</Notice>}
          {choice && <ChoiceField inline label="Where should it go?" value={into} onChange={(i) => set({ into: i })} options={[
            { value: "new", label: "A new server", description: "Nothing else changes" },
            { value: "existing", label: "A server you have", description: item.content === "server" ? "Only the world. It replaces the one that is there" : "It replaces the world that is there" },
          ]} />}
        </Stack>
      </Section>
      {choice && into === "existing" ? <ReplaceWorld item={item} world={used} /> : <NewServer key={used?.path} item={item} used={used} />}
    </Stack>
  );
}

/** Replaces the world of a server on the host that has the files. */
function ReplaceWorld({ item, world }: { item: Import; world: World }) {
  const navigate = useNavigate();
  const [search] = useSearchParams();
  const cancel = useCancel(item.id);
  const instances = useQuery(queries.instances());
  const form = useKept(`import ${item.id} replace`, () => ({ picked: search.get("server") ?? "", first: true, upgrade: false, seconds: 30 as number | null, message: "" }));
  const { set } = form;
  const { picked, first, upgrade, seconds, message } = form.value;
  const [asking, setAsking] = useState(false);
  const bedrock = isBedrock(world);
  const wanted = instances.data?.find((i) => i.id === search.get("server"));
  const targets = instances.data?.filter((i) => i.kind === "server" && (i.software === "bedrock") === bedrock && i.host_id === item.host_id) ?? [];
  const target = targets.find((i) => i.id === picked);
  const fit = worldFit(world.minecraft_version, target?.minecraft_version, bedrock);
  const run = useAction((into: Schema["Instance"]) => call(api.POST("/imports/{id}/replace-world", {
    params: { path: { id: item.id } },
    body: {
      instance_id: into.id, confirm_name: into.name, world: item.inspection!.worlds.length > 1 ? world.path : null,
      backup_first: first, accept_world_upgrade: upgrade, warning_seconds: seconds ?? 0, ...(message ? { message } : {}),
    },
  })), { quiet: true, changes: [["imports"], ["instances"], ["jobs"], ["backups"]], onSuccess: (batch) => {
    form.finish();
    void navigate(`/activity/batches/${batch.id}`);
  } });
  const { guard, notice } = useMissing(!target ? "Choose a server." : !canBackUp(target) ? `${target.name} is not ready for this now.` : fit === "downgrade" ? "Choose a server with the version of the world or a newer one." : null);
  const stopped = target?.state === "stopped" || target?.state === "crashed";
  if (instances.isPending) return <Loading />;
  if (targets.length === 0) return <Section><EmptyState title={`No ${bedrock ? "Bedrock" : "Java"} server on this host`}>{`This is a ${bedrock ? "Bedrock" : "Java"} world, and the files are on one host, so only such a server there can take them.`} Make a new server, or start again with another host.</EmptyState></Section>;
  return (
    <Section title="The server that gets it">
      <Form onSubmit={guard(() => setAsking(true))}>
        {wanted && (wanted.software === "bedrock") !== bedrock && <Notice tone="warn">{`${wanted.name} cannot open this world, because it is from the ${bedrock ? "Bedrock" : "Java"} edition of the game.`}</Notice>}
        <SelectField label="Server" value={target?.id ?? ""} placeholder="Choose a server" onChange={(id) => set({ picked: id, upgrade: false })} hint="Only those on the host that has the files" required
          options={targets.map((i) => ({ value: i.id, label: `${i.name}, ${software(i)}${canBackUp(i) ? "" : i.active_job_id ? " (busy)" : " (not ready)"}`, disabled: !canBackUp(i) }))} />
        {target && (
          <>
            {fit === "downgrade" && <Notice tone="bad" title={`This world is from Minecraft ${world.minecraft_version}`}>{`${target.name} runs ${target.minecraft_version}, which is older and cannot open it. Change its version first, or make a new server.`}</Notice>}
            {fit === "upgrade" && <CheckboxField label={`Upgrade the world to Minecraft ${target.minecraft_version}`} hint={`It is from ${world.minecraft_version}. Adventure maps can break in another version, and then a new server is the better choice.`} checked={upgrade} onChange={(on) => set({ upgrade: on })} required />}
            {fit === "unknown" && <CheckboxField label="Open the world anyway" hint={`It is not certain that ${target.name} can open it, because ${world.minecraft_version ? `it is from ${world.minecraft_version}, which is not a full version of Minecraft` : "it does not say which Minecraft version saved it"}.`} checked={upgrade} onChange={(on) => set({ upgrade: on })} required />}
            <CheckboxField label={`Back up ${target.name} first`} hint="Kept for 7 days" checked={first} onChange={(on) => set({ first: on })} />
            {!stopped && <WarningFields seconds={seconds} onSeconds={(s) => set({ seconds: s })} message={message} onMessage={(m) => set({ message: m })} />}
          </>
        )}
        {notice}
        <FormActions><Button onClick={() => cancel.mutate()} busy={cancel.isPending}>Cancel import</Button><Button submit kind="primary">Replace world</Button></FormActions>
      </Form>
      {asking && target && (
        <ConfirmDialog title={`Replace the world of ${target.name}?`} danger action="Replace the world" typeName={target.name} busy={run.isPending} error={messageOf(run.error)} onClose={() => setAsking(false)} onConfirm={() => run.mutate(target)}
          description={`The world from ${item.filename} takes the place of the one that ${target.name} has now.`}>
          <Notice tone="warn" title="What belongs to the old world goes with it">
            {`That is everything built there, inventories, positions of players and ${bedrock ? "add-ons. Settings and the whitelist" : "data packs. Settings, plugins and their files"} stay. ${stopped ? "The server stays stopped." : whoIsOn(target, "restarts")}`}
          </Notice>
          {!first && <Notice tone="bad">There will be no backup, so the old world cannot be brought back.</Notice>}
          <Text tone="muted" size="small">{stopped ? "The world is opened the next time that the server starts." : "If the server does not start with the new world, it gets the old one back."}</Text>
        </ConfirmDialog>
      )}
    </Section>
  );
}

function NewServer({ item, used }: { item: Import; used?: World }) {
  const navigate = useNavigate();
  const [search] = useSearchParams();
  const cancel = useCancel(item.id);
  const hosts = useQuery(queries.hosts());
  const instances = useQuery(queries.instances());
  const templates = useQuery(queries.templates());
  const bedrock = isBedrock(used);
  const fits = (t: Schema["Template"]) => t.kind === kind && (t.software === "bedrock") === bedrock;
  const kind = item.content === "proxy" ? ("proxy" as const) : ("server" as const);
  const proxyId = item.content === "proxy" || bedrock ? null : search.get("proxy");
  const target = useQuery({ ...queries.proxy(proxyId ?? ""), enabled: proxyId !== null });
  // The entry of an imported proxy that this server takes over.
  const entry = target.data?.backends.find((b) => b.id === search.get("backend") && !b.server_id);
  const oldProxy = instances.data?.find((i) => i.id === proxyId);
  const own = item.content === "world" && !bedrock ? ownTemplate(used?.minecraft_version) : null;
  const form = useKept(`import ${item.id} new ${used?.path ?? ""}`, () => ({ plan: own ? withTemplate(emptyPlan, own) : emptyPlan }));
  // There is mostly one template for Bedrock, and it leaves the version open.
  const usual = bedrock && !form.value.plan.templateId ? templates.data?.find((t) => fits(t) && !t.minecraft_version) : undefined;
  const filled = usual ? withTemplate(form.value.plan, usual) : form.value.plan;
  const setPlan = (next: Plan) => form.set({ plan: next });
  const plan = item.content === "proxy" || bedrock ? filled : withAccess(filled, instances.data);
  const template = own && plan.templateId === own.id ? own : templates.data?.find((t) => t.id === plan.templateId);
  const found = item.inspection!;
  const placement = usePlacement(plan);
  const place = placement.data?.items.find((r) => r.host_id === item.host_id);
  const oldForwarding = found.proxy !== null && found.proxy?.forwarding_mode !== "modern";
  const deploy = useAction(() => {
    const { proxy, template_id, ...request } = toRequest(entry ? { ...plan, exposure: "proxy_only" } : plan, template!);
    return call(api.POST("/imports/{id}/deploy", {
      params: { path: { id: item.id } },
      body: {
        ...request, ...(template_id === ownId ? {} : { template_id }), world: found.worlds.length > 1 ? used!.path : null, accept_forwarding_change: plan.forwarding,
        ...(entry ? { replaces_backend: { proxy_id: proxyId!, backend_id: entry.id, confirm_restarts: true as const } } : proxy ? { proxy } : {}),
      },
    }));
  }, {
    quiet: true, changes: [["instances"], ["hosts"], ["imports"], ["instance"]],
    onSuccess: (out) => {
      form.finish();
      void navigate(out.batch ? `/activity/batches/${out.batch.id}` : `/servers/${out.instance.id}`);
    },
  });
  const fields = { plan, onChange: setPlan };
  const { guard, notice } = useMissing(
    !template ? "Choose a template." : !plan.name ? "Give the server a name." : nameProblem(plan.name, instances.data?.map((i) => i.name) ?? [])
      ?? (worldFit(used?.minecraft_version, template.minecraft_version, bedrock) === "downgrade" ? "Choose a template with the version of the world or a newer one."
        : !place ? "Wait until the host is checked." : !place.fits ? "Lower the memory, or choose another port." : null),
  );
  if (proxyId && target.isPending) return <Loading />;
  return (
      <Section title={kind === "proxy" ? "The new proxy" : "The new server"}>
        <Form onSubmit={guard(() => deploy.mutate())}>
          <TemplateFields {...fields} fits={fits} own={own} />
          {template && (
            <>
              <WorldVersion {...fields} world={used && (used.minecraft_version ?? null)} template={template} />
              <ResourceFields {...fields} />
              {entry ? (
                <CheckboxField required label={`Restart ${oldProxy?.name ?? "the proxy"} when the server is ready`} checked={plan.proxyRestart} onChange={(proxyRestart) => setPlan({ ...plan, proxyRestart })}
                  hint={`It takes over from ${entry.alias} and keeps that name and place. ${oldProxy ? whoIsOn(oldProxy, "restarts") : ""}`} />
              ) : <JoinFields {...fields} kind={kind} bedrock={bedrock} />}
              {place && !place.fits && <Notice tone="bad">This host has no room for it, or the port is in use there. Lower the memory or choose another port.</Notice>}
              {oldForwarding && (
                <Stack gap="tight">
                  <Notice tone="warn" title="This proxy does not use modern forwarding yet">The new proxy does. Servers behind it refuse players until they are switched over too, so do that before players use the new proxy.</Notice>
                  <CheckboxField required label="Switch to modern forwarding" checked={plan.forwarding} onChange={(forwarding) => setPlan({ ...plan, forwarding })} />
                </Stack>
              )}
              <Summary plan={entry ? { ...plan, exposure: "proxy_only", alias: entry.alias } : plan} template={template} host={hosts.data?.find((h) => h.id === item.host_id)?.name ?? ""} proxy={entry ? oldProxy?.name : instances.data?.find((i) => i.id === plan.proxyId)?.name} />
              {kind === "server" && <EulaField {...fields} />}
            </>
          )}
          {deploy.error && <Notice tone="bad">{messageOf(deploy.error)}</Notice>}
          {notice}
          <FormActions><Button onClick={() => cancel.mutate()} busy={cancel.isPending}>Cancel import</Button><Button submit kind="primary" busy={deploy.isPending}>Import</Button></FormActions>
        </Form>
      </Section>
  );
}
