import { useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { api, call, codeOf, messageOf, type Schema } from "@/api";
import {
  Button, ChoiceField, Dialog, EmptyState, EntryList, FieldRow, Filters, Form, FormActions, LinkButton, Loading, Notice, Section, SelectField, Stack, Tag, Text, TextField, TextLink, Tile, TileGrid, Time, useMissing,
} from "@/components";
import { useAddress, usePlace } from "@/lib/address";
import { bytes, compact } from "@/lib/format";
import { QueryView } from "../QueryView";
import { can, StopDialog } from "../servers/ServerActions";
import { useOnItsPage, useServer } from "../servers/ServerPage";
import { software } from "../words";
import { useChangePlugins } from "./PluginsTab";
import { playersMark } from "./players";
import { planInstall } from "./resolve";
import { CategoryField, onCurseForge, onMcpedl, SameOnCurseForge, sourceFor, useCategories, WithoutCategory, type ContentKind } from "./categories";
import { KeyDialog, sourceNames } from "./sources";

type Source = Schema["PluginSourceName"];
export type Project = { source: Source; project_id: string; name: string; /** Picked at the start. */ wanted?: string; update?: boolean };

type Sort = Schema["PluginSort"];
type Search = { q: string; source: Source | ""; category: string; sort: Sort };

const needsKey = (error: unknown) => codeOf(error) === "source_key_missing" || codeOf(error) === "source_key_rejected";

/** What to look for. Without `content` it is what the software of the server runs. */
export type Wanted = { kind: "plugin" | "mod" | "data pack" | "resource pack"; content?: Schema["PackKind"] };
type Query = { q?: string; source?: Source; category?: string; sort: Sort; cursor?: string };

/** The projects of a server that is the same, so that they are not offered again. */
type Installed = { source: Schema["PluginOrigin"] | null; project_id: string | null }[];
type FindProps = Wanted & {
  installed: Installed;
  /** The dialog that adds a project. */
  add: (project: Project, onClose: () => void) => ReactNode;
};

/** Looks for what fits the open server. */
export function FindPlugins({ kind, content, installed, add }: FindProps) {
  const server = useServer();
  return (
    <ProjectSearch kind={kind} of={content ?? (kind === "mod" ? "mod" : "plugin")} installed={installed} add={add} description={`Shows only what fits ${software(server)}.`}
      sources={content ? packSources : sourcesFor(server.software)} byHand="upload it further down on this page"
      name={[server.id, content]} ask={(query) => call(api.GET("/instances/{id}/plugins/search", { params: { path: { id: server.id }, query: { content, ...query } } }))} />
  );
}

const packSources: Source[] = ["modrinth", "curseforge"];
/** The sites that have something for a kind of server, or for all of them. */
export const sourcesFor = (of: Schema["Software"] | ""): Source[] =>
  of === "fabric" || of === "forge" || of === "neoforge" ? ["modrinth", "curseforge"] : of === "velocity" ? ["hangar", "modrinth"] : ["hangar", "modrinth", "curseforge"];

type ProjectSearchProps = {
  /** One of them, in words. */
  kind: string;
  of: Exclude<ContentKind, "server">;
  description: ReactNode;
  sources: Source[];
  installed?: Installed;
  /** Without it, people get each project from its own page. */
  add?: FindProps["add"];
  /** Tells searches apart whose results differ. */
  name: unknown[];
  ask: (query: Query) => Promise<Schema["PluginSearchResult"]>;
  /** More filters. */
  filters?: ReactNode;
  /** Whether those filter now, and cannot be used as they are. */
  filtered?: boolean;
  invalid?: boolean;
  /** Called with the text. */
  onSend?: () => void;
  /** What to do with a file from CurseForge without a key, if a server can get it. */
  byHand?: string;
};

/** Shows the most downloaded ones at first. Filters apply at once, and the text when it is sent. */
export function ProjectSearch({ kind, of, description, sources, installed = [], add, name, ask, filters, filtered, invalid, onSend, byHand }: ProjectSearchProps) {
  const [search, setSearch] = useAddress<Search>({ q: "", source: "", category: "", sort: "downloads" });
  const [text, setText] = useState(search.q);
  const [picked, setPicked] = useState<Project | null>(null);
  const [askKey, setAskKey] = useState(false);
  // Another kind of server can have fewer sites.
  const chosen = search.source && sources.includes(search.source) ? search.source : sources.length === 1 ? sources[0]! : "";
  const categories = useCategories(of, chosen ? [chosen] : sources);
  const category = categories.find((c) => c.id === search.category);
  const source = sourceFor(chosen, category, sources);
  const results = useInfiniteQuery({
    queryKey: ["plugin-search", ...name, { ...search, source, category: category?.id }],
    queryFn: ({ pageParam }) => ask({ q: search.q || undefined, source: source || undefined, category: category?.id, sort: search.sort, cursor: pageParam }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    // CurseForge does not allow keeping its search results.
    gcTime: 0,
    // Asking again would shift a list that someone is reading.
    staleTime: Infinity,
  });
  usePlace(results);
  const found = results.data?.pages.flatMap((p) => p.items) ?? [];
  const unavailable = results.data?.pages[0]?.unavailable ?? [];
  const isInstalled = (p: Schema["PluginProject"]) => installed.some((i) => i.source === p.source && i.project_id === p.project_id);
  // A new text starts with the best match, and no text has none.
  const send = (q: string) => setSearch({ q, sort: q === search.q ? search.sort : q ? "relevance" : search.sort === "relevance" ? "downloads" : search.sort });
  const sorts: { value: Sort; label: string }[] = [
    ...(search.q ? [{ value: "relevance" as const, label: "Best match" }] : []), { value: "downloads", label: "Most downloaded" }, { value: "updated", label: "Last updated" },
  ];
  // Whoever does not want CurseForge should not get a warning on every visit.
  const quiet = sources.includes("curseforge") && unavailable.some((u) => u.reason === "key_missing");
  const without = unavailable.filter((u) => u.reason === "no_category" && sources.includes(u.source)).map((u) => u.source);
  const mcpedl = onMcpedl(of, category);
  const rejected = codeOf(results.error) === "source_key_rejected" || unavailable.some((u) => u.reason === "key_rejected");

  return (
    <Section anchor="add" title={`Browse ${kind}s`} description={description}>
      <Stack>
        <Filters on={search.q !== "" || search.source !== "" || category !== undefined || filtered}>
          <Form onSubmit={() => { send(text.trim()); onSend?.(); }}>
            <FieldRow>
              <TextField type="search" label={`Search ${kind}s`} value={text} onChange={(v) => { setText(v); if (!v) send(""); }} maxLength={100} />
              {filters}
              {sources.length > 1 && <SelectField label="Source" value={chosen} onChange={(source) => setSearch({ source })} placeholder="All sources" options={sources.map((s) => ({ value: s, label: sourceNames[s] }))} />}
              <CategoryField categories={categories} value={category?.id ?? ""} onChange={(category) => setSearch({ category })} />
              <SelectField label="Sort by" value={search.sort} onChange={(sort) => setSearch({ sort })} options={sorts} />
            </FieldRow>
            <FormActions><Button submit icon="search" disabled={invalid}>Search</Button></FormActions>
          </Form>
        </Filters>
        {quiet && <Text tone="muted" size="small">CurseForge is not included, because it needs an API key. To go on without one or to add one, choose it as the source.</Text>}
        {quiet && <SameOnCurseForge category={category} />}
        <WithoutCategory sources={without} />
        {unavailable.filter((u) => sources.includes(u.source) && u.reason !== "no_category" && u.reason !== "no_players" && !(quiet && u.reason === "key_missing")).map((u) => (
          <Notice key={u.source} tone="warn" title={`${sourceNames[u.source]} is not included`} actions={u.reason.startsWith("key") && <Button small icon="key" onClick={() => setAskKey(true)}>Add key</Button>}>
            {{ key_missing: "It needs an API key first.", key_rejected: "It refused the saved key.", no_answer: "It did not answer. Try again later." }[u.reason as "no_answer"]}
          </Notice>
        ))}
        {results.error && (needsKey(results.error)
          ? <EmptyState title={mcpedl ? "Get it on CurseForge or MCPEDL" : "Get it on CurseForge"} actions={<>{mcpedl && <LinkButton to={mcpedl}>Browse MCPEDL</LinkButton>}<LinkButton kind="primary" to={onCurseForge(of, category)}>Browse CurseForge</LinkButton><Button icon="key" onClick={() => setAskKey(true)}>Add key</Button></>}>{`${byHand ? `Download the ${kind} there, and then ${byHand}.` : `${mcpedl ? "Both sites open" : "Its site opens"} in a new tab, and ${mcpedl ? "need" : "needs"} no key.`} With an API key, which is optional, you can search CurseForge here.`}</EmptyState>
          : <Notice tone="bad">{messageOf(results.error)}</Notice>)}
        {results.data && mcpedl && <Text size="small"><TextLink to={mcpedl}>{`Look on MCPEDL too${category?.mcpedl_url ? `, in ${category.name}` : ""}`}</TextLink></Text>}
        {results.isPending && <Loading label="Searching" />}
        {results.data && found.length === 0 && !results.hasNextPage && <EmptyState title={`No ${kind} matches`}>{search.q ? "Try a shorter name, or another source." : "Try another source or category."}</EmptyState>}
        {found.length > 0 && (
          <TileGrid label={search.q ? "Search results" : `Available ${kind}s`}>
            {found.map((p) => (
              <Tile key={`${p.source} ${p.project_id}`} title={p.name} to={p.url} picture={p.picture_url} subtitle={sourceNames[p.source]} text={p.summary} mark={playersMark(of, p.players)}
                facts={[`${compact(p.downloads)} downloads`, <>Updated <Time value={p.updated_at} /></>]}
                action={!add ? <LinkButton small label={`Open page of ${p.name}`} to={p.url}>Open page</LinkButton> : isInstalled(p) ? <Tag>Installed</Tag> : <Button small label={`Choose version of ${p.name}`} onClick={() => setPicked(p)}>Choose version</Button>} />
            ))}
          </TileGrid>
        )}
        {results.hasNextPage && <Button onClick={() => void results.fetchNextPage()} busy={results.isFetchingNextPage}>More results</Button>}
      </Stack>
      {picked && add?.(picked, () => setPicked(null))}
      {askKey && <KeyDialog rejected={rejected} onClose={() => setAskKey(false)} />}
    </Section>
  );
}

type Version = Schema["PluginVersion"];

const versionsOf = (server: string, content: Wanted["content"], source: Source, projectId: string) => ({
  queryKey: ["plugin-versions", server, content, source, projectId],
  queryFn: async () => (await call(api.GET("/instances/{id}/plugins/versions", { params: { path: { id: server }, query: { content, source, project_id: projectId } } }))).items,
  gcTime: 0,
});

/** Where a server takes a file. */
export const uploadPage = (server: string, content?: Wanted["content"]) => `/servers/${server}/${content ? `packs${content === "resource_pack" ? "?view=resource-pack" : ""}` : "plugins"}`;

/** Lets the person pick an exact version. `children` adds it, unless only its author's page has the file. */
export function PickVersion({ project, content, onClose, children }: { project: Project; content?: Wanted["content"]; onClose: () => void; children: (version: Version) => ReactNode }) {
  const server = useServer();
  const onItsPage = useOnItsPage();
  const [choice, setChoice] = useState<string | null>(project.wanted ?? null);
  const query = useQuery(versionsOf(server.id, content, project.source, project.project_id));
  const version = query.data?.find((v) => v.version_id === choice) ?? query.data?.[0];
  const label = (v: Version) => `${v.name}${v.channel === "release" ? "" : ` (${v.channel})`}`;

  if (needsKey(query.error)) return <KeyDialog rejected={codeOf(query.error) === "source_key_rejected"} onClose={onClose} onSaved={() => void query.refetch()} />;
  return (
    <Dialog title={`${project.update ? "Update" : "Add"} ${project.name}`} description={`From ${sourceNames[project.source]}, for ${onItsPage ? "" : `${server.name}, `}${software(server)}.`} onClose={onClose}>
      <QueryView query={query}>
        {(versions) => versions.length === 0 ? <EmptyState title="No version fits this server" /> : (
          <Stack>
            {versions.length > 5
              ? <SelectField label="Version" value={version!.version_id} onChange={setChoice} options={versions.map((v) => ({ value: v.version_id, label: label(v) }))} />
              : <ChoiceField label="Version" value={version!.version_id} onChange={setChoice} options={versions.map((v) => ({
                value: v.version_id, label: label(v), description: <><Time value={v.published_at} />{v.size_bytes !== null && `, ${bytes(v.size_bytes)}`}</>,
              }))} />}
            {version!.manual_url
              ? (
                <Notice tone="warn" title="The platform cannot download this file" actions={<><LinkButton small to={version!.manual_url}>Open its page</LinkButton>{!onItsPage && <LinkButton small icon="import" to={uploadPage(server.id, content)}>Upload the file</LinkButton>}</>}>
                  {`Its author does not allow it or hosts it elsewhere. Download it there, then upload it on ${onItsPage ? "this page" : `the page of ${server.name}`}.`}
                </Notice>
              )
              : children(version!)}
          </Stack>
        )}
      </QueryView>
    </Dialog>
  );
}

/** Adds a plugin, and brings in what it needs. */
export function VersionDialog({ project, onClose, onAdded }: { project: Project; onClose: () => void; onAdded?: () => void }) {
  return <PickVersion project={project} onClose={onClose}>{(version) => <AddPlugin project={project} version={version} onDone={() => { onAdded?.(); onClose(); }} />}</PickVersion>;
}

function AddPlugin({ project, version, onDone }: { project: Project; version: Version; onDone: () => void }) {
  const server = useServer();
  const client = useQueryClient();
  const plan = useQuery({
    queryKey: ["plugin-versions", server.id, "plan", project, version.version_id],
    queryFn: () => planInstall(project.update ? "update" : "install", { source: project.source, project_id: project.project_id }, version, (s, p) => client.fetchQuery(versionsOf(server.id, undefined, s, p))),
    gcTime: 0,
  });
  const change = useChangePlugins(onDone);
  const [asking, setAsking] = useState(false);
  const { guard, notice } = useMissing(server.active_job_id !== null ? `Wait until the current change of ${server.name} is done.` : plan.data ? (plan.data.missing.length > 0 ? "Add what is missing by hand first." : null) : plan.isError ? "Close this and try again." : "Wait until it is known what else is needed.");
  return (
    <Form onSubmit={guard(() => change.mutate({ changes: plan.data!.changes }))}>
      {plan.error && <Notice tone="bad">{messageOf(plan.error)}</Notice>}
      {plan.data && plan.data.extras.length > 0 && <Notice title="It needs these too, so they are added"><EntryList label="Also added" entries={plan.data.extras.map((e) => ({ key: e.name, title: `${e.name} ${e.versionName}` }))} /></Notice>}
      {plan.data && plan.data.missing.length > 0 && <Notice tone="bad" title="Add these by hand first"><EntryList label="Missing" entries={plan.data.missing.map((m) => ({ key: m.name, title: m.url ? <TextLink to={m.url}>{m.name}</TextLink> : m.name }))} /></Notice>}
      <Text tone="muted" size="small">A plugin has full control of its server. If the server does not start with it, the earlier files are restored.</Text>
      {change.error && <Notice tone="bad">{messageOf(change.error)}</Notice>}
      {notice}
      <FormActions>
        {can("restart", server) && <Button onClick={guard(() => setAsking(true))} disabled={change.isPending}>Add and restart now</Button>}
        <Button submit kind="primary" busy={change.isPending}>{server.state === "running" ? "Add at next restart" : "Add"}</Button>
      </FormActions>
      {asking && (
        <StopDialog instance={server} restart onClose={(done) => { setAsking(false); if (done) onDone(); }} apply={{
          changes: [`${project.update ? "Update" : "Install"} ${project.name} ${version.name}`, ...plan.data!.extras.map((e) => `Install ${e.name} ${e.versionName}`)],
          run: (warning_seconds) => call(api.POST("/instances/{id}/plugin-changes", { params: { path: { id: server.id } }, body: { changes: plan.data!.changes, restart: true, warning_seconds } })),
        }} />
      )}
    </Form>
  );
}
