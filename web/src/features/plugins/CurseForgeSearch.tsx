import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { codeOf, messageOf, queries, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, EmptyState, FieldRow, Filters, Form, FormActions, LinkButton, Loading, Notice, Section, SelectField, Stack, TextField, Tile, TileGrid, Time } from "@/components";
import { useAddress, usePlace } from "@/lib/address";
import { compact } from "@/lib/format";
import { isRelease } from "@/lib/version";
import { CategoryField, useCategories } from "./categories";
import { playersMark } from "./players";
import { KeyDialog } from "./sources";

type Sort = Schema["PluginSort"];

interface Result {
  items: Schema["WorldProject"][];
  next_cursor: string | null;
}

interface CurseForgeSearchProps {
  of: "world" | "addon";
  /** What is searched, such as "world". */
  what: string;
  /** Begins the keys of its queries. */
  name: string;
  /** Lets people ask for one version of the game. */
  byVersion?: boolean;
  search: (query: { q?: string; version?: string; category?: string; sort: Sort; cursor?: string }) => Promise<Result>;
  /** Where to choose a file of a project. */
  to: (id: string) => string;
}

/** A search on CurseForge for whoever has a key. Everyone else gets by without one, so it is only offered. */
export function CurseForgeSearch(props: CurseForgeSearchProps) {
  const source = useQuery(queries.pluginSources()).data?.find((s) => s.source === "curseforge");
  const admin = useMay("admin");
  const [askKey, setAskKey] = useState(false);
  if (source?.key_set) return <Search {...props} />;
  if (!source || !admin) return null;
  return (
    <Section title="Search from here" description={`Optional. With an API key from CurseForge, you can search its ${props.what}s here and add them without a download.`}>
      <FormActions><Button icon="key" onClick={() => setAskKey(true)}>Add key</Button></FormActions>
      {askKey && <KeyDialog onClose={() => setAskKey(false)} />}
    </Section>
  );
}

/** Search and results. The most downloaded come first. */
function Search({ of, what, name, byVersion, search: ask, to }: CurseForgeSearchProps) {
  const [search, setSearch] = useAddress<{ q: string; version: string; category: string; sort: Sort }>({ q: "", version: "", category: "", sort: "downloads" });
  const [text, setText] = useState(search.q);
  const [version, setVersion] = useState(search.version);
  const [askKey, setAskKey] = useState(false);
  const categories = useCategories(of, ["curseforge"]);
  const results = useInfiniteQuery({
    queryKey: [name, "search", search],
    queryFn: ({ pageParam }) => ask({ q: search.q || undefined, version: search.version || undefined, category: search.category || undefined, sort: search.sort, cursor: pageParam }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    // CurseForge does not allow keeping its search results.
    gcTime: 0,
    // Asking again would shift a list that someone is reading.
    staleTime: Infinity,
  });
  usePlace(results);
  const found = results.data?.pages.flatMap((p) => p.items) ?? [];
  const wrongVersion = version.trim() !== "" && !isRelease(version.trim());
  // A new text starts with the best match, and no text has none.
  const send = (q: string, wanted: string) => setSearch({ q, version: wanted, sort: q === search.q ? search.sort : q ? "relevance" : search.sort === "relevance" ? "downloads" : search.sort });
  const sorts: { value: Sort; label: string }[] = [
    ...(search.q ? [{ value: "relevance" as const, label: "Best match" }] : []), { value: "downloads", label: "Most downloaded" }, { value: "updated", label: "Last updated" },
  ];
  const code = codeOf(results.error);
  const needsKey = code === "source_key_missing" || code === "source_key_rejected";
  return (
    <>
      <Section title="Search CurseForge from here">
        <Stack>
          {!needsKey && <Filters on={search.q !== "" || search.version !== "" || search.category !== ""}>
            <Form onSubmit={() => send(text.trim(), version.trim())}>
              <FieldRow>
                <TextField type="search" label={`Search ${what}s`} value={text} onChange={(v) => { setText(v); if (!v) send("", search.version); }} maxLength={100} />
                {byVersion && <TextField label="Minecraft version" value={version} onChange={(v) => { setVersion(v); if (!v) send(search.q, ""); }} placeholder="Any" maxLength={20} error={wrongVersion ? "Write it like 1.21.1" : null} />}
                <CategoryField categories={categories} value={search.category} onChange={(category) => setSearch({ category })} />
                <SelectField label="Sort by" value={search.sort} onChange={(sort) => setSearch({ sort })} options={sorts} />
              </FieldRow>
              <FormActions><Button submit icon="search" disabled={wrongVersion}>Search</Button></FormActions>
            </Form>
          </Filters>}
          {results.error && (needsKey
            ? <EmptyState title={code === "source_key_rejected" ? "CurseForge refused the saved key" : "There is no API key any more"} actions={<Button kind="primary" icon="key" onClick={() => setAskKey(true)}>Add key</Button>}>You can go on without one, as shown above.</EmptyState>
            : <Notice tone="bad">{messageOf(results.error)}</Notice>)}
          {results.isPending && <Loading label="Searching" />}
          {results.data && found.length === 0 && !results.hasNextPage && <EmptyState title={`No ${what} matches`}>{byVersion ? "Try a shorter name, or another version or category." : "Try a shorter name or another category."}</EmptyState>}
          {found.length > 0 && (
            <TileGrid label={search.q ? "Search results" : `Available ${what}s`}>
              {found.map((w) => (
                <Tile key={w.project_id} title={w.name} to={w.url} picture={w.picture_url} text={w.summary} mark={playersMark(of, w.players)}
                  facts={[`${compact(w.downloads)} downloads`, <>Updated <Time value={w.updated_at} /></>]}
                  action={<LinkButton small label={`Choose ${w.name}`} to={to(w.project_id)}>Choose</LinkButton>} />
              ))}
            </TileGrid>
          )}
          {results.hasNextPage && <Button onClick={() => void results.fetchNextPage()} busy={results.isFetchingNextPage}>More results</Button>}
        </Stack>
      </Section>
      {askKey && <KeyDialog rejected={code === "source_key_rejected"} onClose={() => setAskKey(false)} />}
    </>
  );
}
