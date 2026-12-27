import { useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, codeOf, messageOf, useAction, type Schema } from "@/api";
import {
  Button, ChoiceField, DataTable, Dialog, EmptyState, EntryList, FieldRow, Form, FormActions, LinkButton, Loading, Notice, Section, SelectField, Stack, Tag, Text, TextField, TextLink, Time,
} from "@/components";
import { bytes, num } from "@/lib/format";
import { QueryView } from "../QueryView";
import { useServer } from "../servers/ServerPage";
import { software } from "../words";
import { useChangePlugins } from "./PluginsTab";
import { planInstall } from "./resolve";
import { KeyDialog, sourceNames } from "./sources";

type Source = Schema["PluginSourceName"];
export type Project = { source: Source; project_id: string; name: string; /** Picked at the start. */ wanted?: string; update?: boolean };

type Category = Schema["PluginCategory"];
type Sort = Schema["PluginSort"];
type Search = { q: string; source: Source | ""; category: Category | ""; sort: Sort };

const categoryNames: Record<Category, string> = {
  admin: "Admin tools", chat: "Chat", economy: "Economy", gameplay: "Gameplay", library: "Libraries and developer tools", minigames: "Minigames", performance: "Performance", protection: "Protection", world: "Worlds",
};
/** Only plugin sites know protection. */
const categories = Object.keys(categoryNames) as Category[];

const needsKey = (error: unknown) => codeOf(error) === "source_key_missing" || codeOf(error) === "source_key_rejected";

/** Shows the most downloaded ones at first. Filters apply at once, and the text when it is sent. */
export function FindPlugins({ kind, installed }: { kind: "plugin" | "mod"; installed: Pick<Schema["InstalledPlugin"], "source" | "project_id">[] }) {
  const server = useServer();
  const [text, setText] = useState("");
  const [search, setSearch] = useState<Search>({ q: "", source: "", category: "", sort: "downloads" });
  const [picked, setPicked] = useState<Project | null>(null);
  const [askKey, setAskKey] = useState(false);
  const results = useInfiniteQuery({
    queryKey: ["plugin-search", server.id, search],
    queryFn: ({ pageParam }) => call(api.GET("/instances/{id}/plugins/search", { params: { path: { id: server.id }, query: { q: search.q || undefined, source: search.source || undefined, category: search.category || undefined, sort: search.sort, cursor: pageParam } } })),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    // CurseForge does not allow keeping its search results.
    gcTime: 0,
    // Asking again would shift a list that someone is reading.
    staleTime: Infinity,
  });
  const found = results.data?.pages.flatMap((p) => p.items) ?? [];
  const unavailable = results.data?.pages[0]?.unavailable ?? [];
  const sources: Source[] = server.software === "paper" ? ["hangar", "modrinth", "curseforge"] : server.software === "velocity" ? ["hangar", "modrinth"] : ["modrinth", "curseforge"];
  const isInstalled = (p: Schema["PluginProject"]) => installed.some((i) => i.source === p.source && i.project_id === p.project_id);
  // A new text starts with the best match, and no text has none.
  const send = (q: string) => setSearch((s) => ({ ...s, q, sort: q === s.q ? s.sort : q ? "relevance" : s.sort === "relevance" ? "downloads" : s.sort }));
  const sorts: { value: Sort; label: string }[] = [
    ...(search.q ? [{ value: "relevance" as const, label: "Best match" }] : []), { value: "downloads", label: "Most downloaded" }, { value: "updated", label: "Last updated" },
  ];
  // Whoever does not want CurseForge should not get a warning on every visit.
  const quiet = !search.q && sources.includes("curseforge") && unavailable.some((u) => u.reason === "key_missing");
  const rejected = codeOf(results.error) === "source_key_rejected" || unavailable.some((u) => u.reason === "key_rejected");

  return (
    <Section title={`Browse ${kind}s`} description={`Shows only what fits ${software(server)}.`}>
      <Stack>
        <Form onSubmit={() => send(text.trim())}>
          <FieldRow>
            <TextField type="search" label={`Search ${kind}s`} value={text} onChange={(v) => { setText(v); if (!v) send(""); }} maxLength={100} />
            <SelectField label="Source" value={search.source} onChange={(source) => setSearch({ ...search, source })} placeholder="All sources" options={sources.map((s) => ({ value: s, label: sourceNames[s] }))} />
            <SelectField label="Category" value={search.category} onChange={(category) => setSearch({ ...search, category })} placeholder="All categories" options={categories.filter((c) => kind === "plugin" || c !== "protection").map((c) => ({ value: c, label: categoryNames[c] }))} />
            <SelectField label="Sort by" value={search.sort} onChange={(sort) => setSearch({ ...search, sort })} options={sorts} />
          </FieldRow>
          <FormActions><Button submit icon="search">Search</Button></FormActions>
        </Form>
        {quiet && <Text tone="muted" size="small">CurseForge is not included yet. Choose it as the source to add its API key.</Text>}
        {unavailable.filter((u) => sources.includes(u.source) && !(quiet && u.reason === "key_missing")).map((u) => (
          <Notice key={u.source} tone={u.reason === "no_category" ? "info" : "warn"} title={`${sourceNames[u.source]} is not included`} actions={u.reason.startsWith("key") && <Button small icon="key" onClick={() => setAskKey(true)}>Add key</Button>}>
            {{ key_missing: "It needs an API key first.", key_rejected: "It no longer accepts the saved key.", no_answer: "It did not answer. Try again later.", no_category: "It has no category like this one." }[u.reason]}
          </Notice>
        ))}
        {results.error && (needsKey(results.error)
          ? <EmptyState title="CurseForge needs an API key" actions={<Button kind="primary" icon="key" onClick={() => setAskKey(true)}>Add key</Button>}>You need it once, for all servers.</EmptyState>
          : <Notice tone="bad">{messageOf(results.error)}</Notice>)}
        {results.isPending && <Loading label="Searching" />}
        {results.data && (
          <DataTable label={search.q ? "Search results" : `Available ${kind}s`} rows={found} rowKey={(p) => `${p.source} ${p.project_id}`} empty={<EmptyState title={`No ${kind} matches`}>{search.q ? "Try a shorter name, or another source or category." : "Try another source or category."}</EmptyState>} columns={[
            { header: "Name", cell: (p) => <Stack gap="none"><TextLink to={p.url}>{p.name}</TextLink><Text tone="muted" size="small">{p.summary}</Text></Stack> },
            { header: "Source", cell: (p) => sourceNames[p.source] },
            { header: "Downloads", numeric: true, cell: (p) => num(p.downloads) },
            { header: "Updated", cell: (p) => <Time value={p.updated_at} /> },
            { header: "Actions", actions: true, cell: (p) => isInstalled(p) ? <Tag>Installed</Tag> : <Button small label={`Choose version of ${p.name}`} onClick={() => setPicked(p)}>Choose version</Button> },
          ]} />
        )}
        {results.hasNextPage && <Button onClick={() => void results.fetchNextPage()} busy={results.isFetchingNextPage}>More results</Button>}
      </Stack>
      {picked && <VersionDialog project={picked} onClose={() => setPicked(null)} />}
      {askKey && <KeyDialog rejected={rejected} onClose={() => setAskKey(false)} />}
    </Section>
  );
}

/** Picks an exact version, and brings in what it needs. */
export function VersionDialog({ project, onClose }: { project: Project; onClose: () => void }) {
  const server = useServer();
  const client = useQueryClient();
  const [choice, setChoice] = useState<string | null>(project.wanted ?? null);
  const versionsOf = (source: Source, projectId: string) => ({
    queryKey: ["plugin-versions", server.id, source, projectId],
    queryFn: async () => (await call(api.GET("/instances/{id}/plugins/versions", { params: { path: { id: server.id }, query: { source, project_id: projectId } } }))).items,
  });
  const query = useQuery({ ...versionsOf(project.source, project.project_id), gcTime: 0 });
  const version = query.data?.find((v) => v.version_id === choice) ?? query.data?.[0];
  const plan = useQuery({
    queryKey: ["plugin-versions", server.id, "plan", project, version?.version_id],
    queryFn: () => planInstall(project.update ? "update" : "install", { source: project.source, project_id: project.project_id }, version!, (s, p) => client.fetchQuery({ ...versionsOf(s, p), gcTime: 0 })),
    enabled: version !== undefined && !version.manual_url,
    gcTime: 0,
  });
  const change = useChangePlugins(onClose);
  const install = useAction((restart: boolean) => change.mutateAsync({ changes: plan.data!.changes, restart }), { quiet: true });
  const blocked = !plan.data || plan.data.missing.length > 0 || server.active_job_id !== null;

  if (needsKey(query.error)) return <KeyDialog rejected={codeOf(query.error) === "source_key_rejected"} onClose={onClose} onSaved={() => void query.refetch()} />;
  return (
    <Dialog title={`${project.update ? "Update" : "Add"} ${project.name}`} description={`From ${sourceNames[project.source]}, for ${software(server)}.`} onClose={onClose}>
      <QueryView query={query}>
        {(versions) => versions.length === 0 ? <EmptyState title="No version fits this server" /> : (
          <Form onSubmit={() => install.mutate(false)}>
            {versions.length > 5
              ? <SelectField label="Version" value={version!.version_id} onChange={setChoice} options={versions.map((v) => ({ value: v.version_id, label: `${v.name}${v.channel === "release" ? "" : ` (${v.channel})`}` }))} />
              : <ChoiceField label="Version" value={version!.version_id} onChange={setChoice} options={versions.map((v) => ({
                value: v.version_id, label: `${v.name}${v.channel === "release" ? "" : ` (${v.channel})`}`, description: <><Time value={v.published_at} />{v.size_bytes !== null && `, ${bytes(v.size_bytes)}`}</>,
              }))} />}
            {version!.manual_url && (
              <Notice tone="warn" title="The platform cannot download this file" actions={<LinkButton small to={version!.manual_url}>Open its page</LinkButton>}>
                Its author does not allow it or hosts it elsewhere. Download it there, then upload it on this page.
              </Notice>
            )}
            {plan.error && <Notice tone="bad">{messageOf(plan.error)}</Notice>}
            {plan.data && plan.data.extras.length > 0 && <Notice title="It needs these too, so they are added"><EntryList label="Also added" entries={plan.data.extras.map((e) => ({ key: e.name, title: `${e.name} ${e.versionName}` }))} /></Notice>}
            {plan.data && plan.data.missing.length > 0 && <Notice tone="bad" title="Add these by hand first"><EntryList label="Missing" entries={plan.data.missing.map((m) => ({ key: m.name, title: m.url ? <TextLink to={m.url}>{m.name}</TextLink> : m.name }))} /></Notice>}
            {!version!.manual_url && <Text tone="muted" size="small">A plugin has full control of its server. If the server does not start with it, the earlier files are restored.</Text>}
            {(install.error ?? change.error) && <Notice tone="bad">{messageOf(install.error ?? change.error)}</Notice>}
            {!version!.manual_url && (
              <FormActions>
                {server.state === "running" && <Button onClick={() => install.mutate(true)} disabled={blocked || install.isPending}>Add and restart now</Button>}
                <Button submit kind="primary" disabled={blocked} busy={install.isPending}>{server.state === "running" ? "Add at next restart" : "Add"}</Button>
              </FormActions>
            )}
          </Form>
        )}
      </QueryView>
    </Dialog>
  );
}
