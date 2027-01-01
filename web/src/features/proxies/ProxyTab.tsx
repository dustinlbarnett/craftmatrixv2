import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useNavigate } from "react-router";
import { api, call, codeOf, messageOf, queries, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import {
  Button, CheckboxField, ChoiceField, Dialog, EmptyState, EntryList, FieldRow, FormActions, Form, LinkButton, Loading, Notice, NumberField, OrderedEditor, Row, Section, SelectField, Stack, Status, Text, TextField, TextLink, useMissing,
} from "@/components";
import { count } from "@/lib/format";
import { useDraft } from "../drafts";
import { QueryView } from "../QueryView";
import { useServer } from "../servers/ServerPage";
import { ServerStatus } from "../servers/ServerTable";
import { software } from "../words";
import { BedrockPlayers } from "./Bedrock";
import { differs, freeAlias, leaving, toAssignment, toDraft, type Draft, type Entry, type Leaving } from "./draft";

type Config = Schema["ProxyConfig"];
type Backend = Schema["ProxyBackend"];
type Instance = Schema["Instance"];

export function ProxyTab() {
  const proxy = useServer();
  const query = useQuery(queries.proxy(proxy.id));
  return <QueryView query={query}>{(config) => <Stack gap="loose"><Editor key={config.revision} config={config} /><BedrockPlayers bedrock={config.bedrock} /></Stack>}</QueryView>;
}

function Editor({ config }: { config: Config }) {
  const proxy = useServer();
  const admin = useMay("admin");
  const instances = useQuery(queries.instances());
  const { value: draft, set: setDraft, forget, notice } = useDraft<Draft>(`proxy ${proxy.id}`, String(config.revision), toDraft(config), (d) => !differs(config, d));
  const [open, setOpen] = useState<"add" | "review" | null>(null);
  const changed = differs(config, draft);
  const setEntries = (entries: Entry[]) => setDraft({ ...draft, entries });
  const patch = (key: string, change: Partial<Entry>) => setEntries(draft.entries.map((e) => (e.key === key ? { ...e, ...change } : e)));
  const gone = leaving(config, draft).map((id) => instances.data?.find((i) => i.id === id)?.name ?? "a server");
  const outside = config.backends.filter((b) => !b.server_id && draft.entries.some((e) => e.backendId === b.id && !e.serverId));

  if (!admin) {
    return (
      <Section title="Servers behind this proxy">
        {config.backends.length === 0 ? <EmptyState title="No servers yet" /> : <EntryList label="Servers" entries={toDraft(config).entries.map((e) => ({ key: e.key, title: e.alias, note: e.landing ? "Players can land here" : undefined }))} />}
      </Section>
    );
  }
  return (
    <Stack gap="loose">
      {notice}
      {config.applied_revision < config.revision && <Notice>A change to this list is not in use yet. It applies when the proxy restarts from the console.</Notice>}
      {outside.length > 0 && <Outside entries={outside} onUse={(b) => patch(b.id, { serverId: b.known_server_id })} />}
      <Section title="Servers behind this proxy" description="Players land on the first ticked server that is up. They reach the others with /server and the name."
        actions={<Button icon="add" onClick={() => setOpen("add")}>Add servers</Button>}>
        <Stack>
          {draft.entries.length === 0 ? <EmptyState title="No servers yet" actions={<Button kind="primary" onClick={() => setOpen("add")}>Add servers</Button>}>Players cannot go anywhere until this proxy has a server.</EmptyState> : (
            <OrderedEditor label="Servers in order" items={draft.entries} itemKey={(e) => e.key} itemName={(e) => e.alias || "unnamed server"} onChange={setEntries} removeLabel="Take out">
              {(e) => {
                const server = instances.data?.find((i) => i.id === e.serverId);
                const from = config.backends.find((b) => b.id === e.backendId);
                return (
                  <FieldRow>
                    <TextField label="Name for players" value={e.alias} onChange={(alias) => patch(e.key, { alias })} maxLength={64} required />
                    <Stack gap="tight">
                      <Row spread>
                        {server ? <TextLink to={`/servers/${server.id}`}>{server.name}</TextLink> : <Text tone="muted">{from ? `Outside, ${from.address}:${from.port}` : "Unknown server"}</Text>}
                        {server && <ServerStatus instance={server} />}
                      </Row>
                      <CheckboxField label="Players can land here" checked={e.landing} onChange={(landing) => patch(e.key, { landing })} />
                    </Stack>
                  </FieldRow>
                );
              }}
            </OrderedEditor>
          )}
          {gone.length > 0 && <Notice tone="warn">{`Leaves this proxy: ${gone.join(", ")}`}</Notice>}
          <Domains draft={draft} onChange={setDraft} />
          <Row spread>
            <Text tone="muted">{changed ? "Nothing changes until you review and apply." : "No changes."}</Text>
            <Row><Button onClick={() => setDraft(toDraft(config))} disabled={!changed}>Reset</Button><Button kind="primary" onClick={() => setOpen("review")} disabled={!changed || proxy.active_job_id !== null}>Review changes</Button></Row>
          </Row>
        </Stack>
      </Section>
      {open === "add" && <AddServers draft={draft} onClose={() => setOpen(null)} onAdd={(entries) => { setEntries([...draft.entries, ...entries]); setOpen(null); }} />}
      {open === "review" && <Review config={config} draft={draft} onApplied={forget} onClose={() => setOpen(null)} />}
    </Stack>
  );
}

function Domains({ draft, onChange }: { draft: Draft; onChange: (d: Draft) => void }) {
  const set = (domains: Draft["domains"]) => onChange({ ...draft, domains });
  if (draft.entries.length === 0) return null;
  return (
    <Stack gap="tight">
      <Text strong>Domains</Text>
      <Text tone="muted" size="small">Players who connect with one of these addresses go straight to its server.</Text>
      {draft.domains.map((d) => {
        const update = (change: Partial<typeof d>) => set(draft.domains.map((x) => (x.key === d.key ? { ...x, ...change } : x)));
        return (
          <Stack key={d.key} gap="tight">
            <FieldRow>
              <TextField label="Domain" value={d.domain} onChange={(domain) => update({ domain })} placeholder="survival.example.com" mono />
              <SelectField label="Server" value={d.entries[0] ?? ""} placeholder="Choose a server" options={draft.entries.map((e) => ({ value: e.key, label: e.alias }))} onChange={(key) => update({ entries: [key, ...d.entries.slice(1).filter((k) => k !== key)] })} />
              <Button kind="quiet" onClick={() => set(draft.domains.filter((x) => x.key !== d.key))}>Remove domain</Button>
            </FieldRow>
            {d.entries.length > 1 && <Text tone="muted" size="small">{`If it is down: ${d.entries.slice(1).map((k) => draft.entries.find((e) => e.key === k)?.alias).filter(Boolean).join(", then ")}`}</Text>}
          </Stack>
        );
      })}
      <Row><Button small icon="add" onClick={() => set([...draft.domains, { key: crypto.randomUUID(), domain: "", entries: [] }])}>Add domain</Button></Row>
    </Stack>
  );
}

function AddServers({ draft, onAdd, onClose }: { draft: Draft; onAdd: (entries: Entry[]) => void; onClose: () => void }) {
  const instances = useQuery(queries.instances());
  const hosts = useQuery(queries.hosts());
  const [picked, setPicked] = useState<string[]>([]);
  const here = new Set(draft.entries.map((e) => e.serverId));
  const free = instances.data?.filter((i) => i.kind === "server" && i.software !== "bedrock" && !here.has(i.id)) ?? [];
  const why = (i: Instance) => {
    if (hosts.data?.find((h) => h.id === i.host_id)?.status !== "online") return "Its host is offline";
    return i.active_job_id ? "Something else is being done with it" : null;
  };
  const proxyName = (id: string) => instances.data?.find((p) => p.id === id)?.name ?? "another proxy";
  function add() {
    const entries: Entry[] = [];
    for (const i of free) {
      if (picked.includes(i.id)) entries.push({ key: i.id, alias: freeAlias(i.name, [...draft.entries, ...entries]), landing: draft.entries.length + entries.length === 0, serverId: i.id, backendId: null });
    }
    onAdd(entries);
  }
  const { guard, notice } = useMissing(picked.length === 0 ? "Choose at least one server." : null);
  return (
    <Dialog title="Add servers to this proxy" onClose={onClose}>
      {!instances.data ? <Loading /> : free.length === 0
        ? <EmptyState title="Every server is here already" actions={<LinkButton kind="primary" to="/deploy">New server</LinkButton>} />
        : (
          <Form onSubmit={guard(add)}>
            {free.map((i) => {
              const problem = why(i);
              return <CheckboxField key={i.id} label={i.name} checked={picked.includes(i.id)} disabled={problem !== null} onChange={(on) => setPicked(on ? [...picked, i.id] : picked.filter((x) => x !== i.id))}
                hint={problem ?? [software(i), i.proxy_id ? `Moves here from ${proxyName(i.proxy_id)}` : i.exposure === "direct" ? "Its own port will close" : null].filter(Boolean).join(". ")} />;
            })}
            {notice}
            <FormActions><Button onClick={onClose}>Cancel</Button><Button submit kind="primary">{picked.length > 1 ? `Add ${picked.length} servers` : "Add"}</Button></FormActions>
          </Form>
        )}
    </Dialog>
  );
}

function Review({ config, draft, onApplied, onClose }: { config: Config; draft: Draft; onApplied: () => void; onClose: () => void }) {
  const proxy = useServer();
  const navigate = useNavigate();
  const instances = useQuery(queries.instances());
  const out = leaving(config, draft);
  const [leave, setLeave] = useState<Leaving>(() => Object.fromEntries(out.map((id) => [id, { exposure: "proxy_only", port: 25565 }])));
  const [sure, setSure] = useState(false);
  const name = (id: string) => instances.data?.find((i) => i.id === id)?.name ?? "server";
  const at = { params: { path: { id: proxy.id } } };
  const body = toAssignment(config, draft, leave, { moves: true, restarts: true });
  const preview = useQuery({ queryKey: ["instance", proxy.id, "preview", body], queryFn: () => call(api.POST("/instances/{id}/proxy/preview", { ...at, body })), gcTime: 0, staleTime: 0 });
  const apply = useAction(() => call(api.PUT("/instances/{id}/proxy", { ...at, body })), { quiet: true, changes: [["instance"], ["instances"]], onSuccess: (batch) => { onApplied(); void navigate(`/activity/batches/${batch.id}`); } });
  const online = preview.data?.restarts.reduce((n, r) => n + r.players_online, 0) ?? 0;
  const error = apply.error ?? preview.error;
  const { guard, notice } = useMissing(preview.data ? (preview.data.problems.length > 0 ? "Solve the problems above first." : null) : preview.isError ? "Close this and try again." : "Wait until the changes are checked.");
  return (
    <Dialog title={`Change the servers behind ${proxy.name}?`} onClose={onClose} description="The servers restart one after another. If a step fails, everything goes back to how it was.">
      <Form onSubmit={guard(() => apply.mutate())}>
        {out.map((id) => {
          const to = leave[id]!;
          const set = (change: Partial<typeof to>) => setLeave({ ...leave, [id]: { ...to, ...change } });
          return (
            <Stack key={id} gap="tight">
              <ChoiceField inline label={`${name(id)} leaves. How do players reach it?`} value={to.exposure} onChange={(exposure) => set({ exposure })} options={[{ value: "proxy_only", label: "Not at all for now" }, { value: "direct", label: "On its own port" }]} />
              {to.exposure === "direct" && <NumberField label={`Port for ${name(id)}`} value={to.port} onChange={(port) => set({ port })} min={1024} max={65535} required />}
            </Stack>
          );
        })}
        {preview.isPending && <Loading label="Checking what this changes" />}
        {preview.data && preview.data.problems.length > 0 && <Notice tone="bad" title="This has to be solved first"><EntryList label="Problems" entries={preview.data.problems.map((p, i) => ({ key: String(i), title: p.message }))} /></Notice>}
        {preview.data && (
          <Section title="Restarts, in this order">
            <EntryList ordered label="Restarts" entries={preview.data.restarts.map((r) => ({ key: r.instance_id, title: r.name, note: r.kind === "proxy" ? "Proxy" : "Server", end: <Text tone="muted">{count(r.players_online, "player")} online</Text> }))} />
          </Section>
        )}
        {preview.data?.moves.map((m) => <Notice key={m.server_id} tone="warn">{`${name(m.server_id)} moves here from ${name(m.from_proxy_id)}.`}</Notice>)}
        {error && <Notice tone="bad" title={codeOf(error) === "stale_revision" ? "Someone else changed this list" : undefined}>{codeOf(error) === "stale_revision" ? "Close this and reload the page to see their change." : messageOf(error)}</Notice>}
        <CheckboxField label={online > 0 ? `${count(online, "player")} will be disconnected` : "These restart now"} checked={sure} onChange={setSure} required />
        {notice}
        <FormActions><Button onClick={onClose}>Cancel</Button><Button submit kind="primary" busy={apply.isPending}>Apply</Button></FormActions>
      </Form>
    </Dialog>
  );
}

/** Servers from an imported proxy that the platform does not run yet, each with one next step. */
function Outside({ entries, onUse }: { entries: Backend[]; onUse: (b: Backend) => void }) {
  const proxy = useServer();
  const [asking, setAsking] = useState<Backend | null>(null);
  const importTo = (b: Backend, content: "server" | "world") => `/import?content=${content}&proxy=${proxy.id}&backend=${b.id}${b.host_id ? `&host=${b.host_id}` : ""}`;
  return (
    <Section title="Not managed yet" description="The proxy sends players to these servers at their old address. Import them one at a time to manage them here.">
      <EntryList label="Servers outside the platform" entries={entries.map((b) => {
        const where = `${b.address}:${b.port}${b.version ? `, ${b.version}` : ""}`;
        const [text, action] = b.known_server_id
          ? ["The platform already runs a server at this address.", <Button key="use" small onClick={() => onUse(b)}>Use that server</Button>]
          : b.state === "not_supported"
            ? ["It cannot work with this proxy. Import its world into Paper, or take it out.", <LinkButton key="world" small to={importTo(b, "world")}>Import its world</LinkButton>]
            : b.state === "host_needed"
              ? ["The platform does not know which host this is.", <Button key="host" small onClick={() => setAsking(b)}>Choose host</Button>]
              : ["Stop the old server, then import its files.", <LinkButton key="import" small kind="primary" to={importTo(b, "server")}>Import</LinkButton>];
        return {
          key: b.id, title: b.alias, note: <>{where}. {text}</>,
          end: <Row>{b.online !== null && <Status tone={b.online ? "good" : "bad"}>{b.online ? "Answers" : "No answer"}</Status>}{action}</Row>,
        };
      })} />
      {asking && <ChooseHost entry={asking} importTo={importTo(asking, "server")} onClose={() => setAsking(null)} />}
    </Section>
  );
}

function ChooseHost({ entry, importTo, onClose }: { entry: Backend; importTo: string; onClose: () => void }) {
  const proxy = useServer();
  const hosts = useQuery(queries.hosts());
  const [host, setHost] = useState("");
  const save = useAction(() => call(api.PUT("/instances/{id}/proxy/address-host", { params: { path: { id: proxy.id } }, body: { address: entry.address!, host_id: host } })), { quiet: true, changes: [["instance", proxy.id]], onSuccess: onClose });
  return (
    <Dialog title={`Which host is ${entry.address}?`} description="The answer applies to every server with this address. An address such as localhost means the machine that ran the old proxy." onClose={onClose}>
      <Form onSubmit={() => save.mutate()}>
        <SelectField label="Host" value={host} onChange={setHost} placeholder="Choose a host" options={(hosts.data ?? []).map((h) => ({ value: h.id, label: h.name }))} required />
        <Text tone="muted">It is not listed? <TextLink to="/hosts/new">Add that host</TextLink> first, or <TextLink to={importTo}>import the server to another host</TextLink>.</Text>
        {save.error && <Notice tone="bad">{messageOf(save.error)}</Notice>}
        <FormActions><Button onClick={onClose}>Cancel</Button><Button submit kind="primary" busy={save.isPending}>Save</Button></FormActions>
      </Form>
    </Dialog>
  );
}
