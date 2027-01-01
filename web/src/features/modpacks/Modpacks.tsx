import { useInfiniteQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useNavigate } from "react-router";
import { api, call, codeOf, messageOf, type Schema } from "@/api";
import { Button, EmptyState, FieldRow, FileField, Filters, Form, FormActions, LinkButton, Loading, Notice, Section, SelectField, Stack, Text, TextField, Tile, TileGrid, Time } from "@/components";
import { useAddress, usePlace } from "@/lib/address";
import { compact } from "@/lib/format";
import { hand } from "@/lib/handed";
import { isRelease } from "@/lib/version";
import { CategoryField, onCurseForge, SameOnCurseForge, sourceFor, useCategories, WithoutCategory } from "../plugins/categories";
import { playersMark } from "../plugins/players";
import { KeyDialog, sourceNames } from "../plugins/sources";
import { curseforgePacks, packProblem } from "./choices";

type Source = Schema["ModpackSource"];
type Sort = Schema["PluginSort"];
type Search = { q: string; source: Source | ""; version: string; category: string; sort: Sort };

/** Shows the most downloaded packs at first. A pack becomes a new server. */
export function Modpacks() {
  return <><FromSite /><PackSearch players="required" /></>;
}

/** Servers that people list on Modrinth, by the modpack that each runs, and the ways to bring in one that is finished. */
export function ListedServers() {
  return (
    <>
      <Section title="A server that you have as a file" description="A server pack that the author of a modpack made, or a whole server with its world, plugins and settings.">
        <FormActions><LinkButton icon="modpack" to="/browse/modpacks">Use a server pack</LinkButton><LinkButton icon="import" to="/import?content=server">Import a whole server</LinkButton></FormActions>
      </Section>
      <PackSearch servers />
    </>
  );
}

/** The packs that work without anything in the player's own game. CurseForge does not tell which these are. */
export function ServerModpacks() {
  return <PackSearch players="nothing" />;
}

function PackSearch({ servers = false, players }: { servers?: boolean; players?: "nothing" | "required" }) {
  const kind = servers ? "server" : "modpack";
  const [search, setSearch] = useAddress<Search>({ q: "", source: "", version: "", category: "", sort: "downloads" });
  const [text, setText] = useState(search.q);
  const [version, setVersion] = useState(search.version);
  const [askKey, setAskKey] = useState(false);
  const sources: Source[] = servers || players === "nothing" ? ["modrinth"] : ["modrinth", "curseforge"];
  const categories = useCategories(kind, search.source ? [search.source] : sources);
  const category = categories.find((c) => c.id === search.category);
  const source = sourceFor(search.source || (sources.length === 1 ? sources[0]! : ""), category, sources) as Source | "";
  const results = useInfiniteQuery({
    queryKey: ["modpacks", "search", kind, players, { ...search, source, category: category?.id }],
    queryFn: ({ pageParam }) => call(api.GET("/modpacks", { params: { query: { kind, players, q: search.q || undefined, source: source || undefined, category: category?.id, minecraft_version: search.version || undefined, sort: search.sort, cursor: pageParam } } })),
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
  const wrongVersion = version.trim() !== "" && !isRelease(version.trim());
  // A new text starts with the best match, and no text has none.
  const send = (q: string, wanted: string) => setSearch({ q, version: wanted, sort: q === search.q ? search.sort : q ? "relevance" : search.sort === "relevance" ? "downloads" : search.sort });
  const sorts: { value: Sort; label: string }[] = [
    ...(search.q ? [{ value: "relevance" as const, label: "Best match" }] : []), { value: "downloads", label: "Most downloaded" }, { value: "updated", label: "Last updated" },
  ];
  const needsKey = codeOf(results.error) === "source_key_missing" || codeOf(results.error) === "source_key_rejected";
  // Whoever does not want CurseForge should not get a warning on every visit.
  const quiet = unavailable.some((u) => u.reason === "key_missing");
  const rejected = codeOf(results.error) === "source_key_rejected" || unavailable.some((u) => u.reason === "key_rejected");

  return (
    <>
      <Section title={servers ? "Servers on Modrinth" : players === "nothing" ? "Modpacks on Modrinth" : "Search from here"} description={servers ? "Public servers and the modpack that each one runs. You get a new server of your own with the same mods and the settings from the pack. Its world, plugins and own changes are not public, so they are not included." : undefined}>
        <Stack>
          <Filters on={search.q !== "" || search.source !== "" || search.version !== "" || category !== undefined}>
            <Form onSubmit={() => send(text.trim(), version.trim())}>
              <FieldRow>
                <TextField type="search" label={`Search ${kind}s`} value={text} onChange={(v) => { setText(v); if (!v) send("", search.version); }} maxLength={100} />
                <TextField label="Minecraft version" value={version} onChange={(v) => { setVersion(v); if (!v) send(search.q, ""); }} placeholder="Any" maxLength={20} error={wrongVersion ? "Write it like 1.21.1" : null} />
                {sources.length > 1 && <SelectField label="Source" value={search.source} onChange={(source) => setSearch({ source })} placeholder="All sources" options={sources.map((s) => ({ value: s, label: sourceNames[s] }))} />}
                <CategoryField categories={categories} value={category?.id ?? ""} onChange={(category) => setSearch({ category })} />
                <SelectField label="Sort by" value={search.sort} onChange={(sort) => setSearch({ sort })} options={sorts} />
              </FieldRow>
              <FormActions><Button submit icon="search" disabled={wrongVersion}>Search</Button></FormActions>
            </Form>
          </Filters>
          <Text tone="muted" size="small">
            {`${servers ? "Servers with packs" : "Packs"} for Fabric and Forge can run here. Those that only exist for NeoForge or Quilt are not listed.${quiet ? " CurseForge is not included, because searching it needs an API key." : ""}`}
          </Text>
          {quiet && !servers && <SameOnCurseForge category={category} />}
          <WithoutCategory sources={unavailable.filter((u) => u.reason === "no_category").map((u) => u.source)} />
          {unavailable.filter((u) => u.reason !== "no_category" && u.reason !== "no_players" && !(quiet && u.reason === "key_missing")).map((u) => (
            <Notice key={u.source} tone="warn" title={`${sourceNames[u.source]} is not included`} actions={u.reason.startsWith("key") && <Button small icon="key" onClick={() => setAskKey(true)}>Add key</Button>}>
              {{ key_missing: "It needs an API key first.", key_rejected: "It refused the saved key.", no_answer: "It did not answer. Try again later." }[u.reason as "no_answer"]}
            </Notice>
          ))}
          {results.error && (needsKey
            ? <EmptyState title="CurseForge needs an API key" actions={<><LinkButton kind="primary" to={onCurseForge("modpack", category)}>Browse CurseForge</LinkButton><Button icon="key" onClick={() => setAskKey(true)}>Add key</Button></>}>Only for searching it here. Without one, download a server pack as shown above, or choose Modrinth as the source.</EmptyState>
            : <Notice tone="bad">{messageOf(results.error)}</Notice>)}
          {results.isPending && <Loading label="Searching" />}
          {results.data && found.length === 0 && !results.hasNextPage && <EmptyState title={`No ${kind} matches`}>{servers ? "Try a shorter name or another version." : "Try a shorter name, or another version or source."}</EmptyState>}
          {found.length > 0 && (
            <TileGrid label={search.q ? "Search results" : `Available ${kind}s`}>
              {found.map((p) => (
                <Tile key={p.url} title={p.name} to={p.url} picture={p.picture_url} subtitle={sourceNames[p.source]} text={p.summary} mark={playersMark(kind, p.players)}
                  facts={[`${compact(p.downloads)} downloads`, <>Updated <Time value={p.updated_at} /></>]}
                  action={<LinkButton small label={`Choose ${p.name}`} to={`/browse/modpacks/${p.source}/${p.project_id}${servers ? "?from=servers" : ""}`} state={{ pack: { name: p.name, picture: p.picture_url, url: p.url } }}>Choose</LinkButton>} />
              ))}
            </TileGrid>
          )}
          {results.hasNextPage && <Button onClick={() => void results.fetchNextPage()} busy={results.isFetchingNextPage}>More results</Button>}
        </Stack>
      </Section>
      {askKey && <KeyDialog rejected={rejected} onClose={() => setAskKey(false)} />}
    </>
  );
}

/** The way without a key. The usual file of a pack only lists its mods, so it has to be the server pack. */
function FromSite() {
  const navigate = useNavigate();
  const [problem, setProblem] = useState<string | null>(null);
  return (
    <Section title="From CurseForge, without a key" description="CurseForge opens in a new tab. Open a pack there, choose a version under Files, and download its server pack. Not every pack has one."
      actions={<LinkButton to={curseforgePacks}>Browse CurseForge</LinkButton>}>
      <Stack>
        <FileField label="Server pack that you downloaded" accept=".zip" file={null} hint="A .zip file up to 2 GB, with the mods inside. Its scripts are not run"
          onChange={(file) => {
            if (!file) return;
            const wrong = packProblem(file);
            setProblem(wrong);
            if (wrong) return;
            hand([file]);
            void navigate("/browse/modpacks/upload");
          }} />
        {problem && <Notice tone="bad">{problem}</Notice>}
      </Stack>
    </Section>
  );
}
