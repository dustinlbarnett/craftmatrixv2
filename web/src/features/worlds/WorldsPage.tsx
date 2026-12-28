import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useSearchParams } from "react-router";
import { api, call, codeOf, messageOf, queries, type Schema } from "@/api";
import { Button, EmptyState, FieldRow, Filters, Form, FormActions, LinkButton, Loading, Notice, Page, Section, SelectField, Stack, TextField, Tile, TileGrid, Time } from "@/components";
import { compact } from "@/lib/format";
import { isRelease } from "@/lib/version";
import { KeyDialog } from "../plugins/sources";

type Sort = Schema["PluginSort"];

/** Worlds on CurseForge, for a new server or for the one in `?server=`. */
export function WorldsPage() {
  const [address] = useSearchParams();
  const serverId = address.get("server");
  const server = useQuery({ ...queries.instance(serverId ?? ""), enabled: serverId !== null }).data;
  const [text, setText] = useState("");
  const [version, setVersion] = useState("");
  const [search, setSearch] = useState<{ q: string; version: string; sort: Sort }>({ q: "", version: "", sort: "downloads" });
  const [askKey, setAskKey] = useState(false);
  const results = useInfiniteQuery({
    queryKey: ["worlds", "search", search],
    queryFn: ({ pageParam }) => call(api.GET("/worlds", { params: { query: { q: search.q || undefined, minecraft_version: search.version || undefined, sort: search.sort, cursor: pageParam } } })),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    // CurseForge does not allow keeping its search results.
    gcTime: 0,
    // Asking again would shift a list that someone is reading.
    staleTime: Infinity,
  });
  const found = results.data?.pages.flatMap((p) => p.items) ?? [];
  const wrongVersion = version.trim() !== "" && !isRelease(version.trim());
  // A new text starts with the best match, and no text has none.
  const send = (q: string, wanted: string) => setSearch((s) => ({ q, version: wanted, sort: q === s.q ? s.sort : q ? "relevance" : s.sort === "relevance" ? "downloads" : s.sort }));
  const sorts: { value: Sort; label: string }[] = [
    ...(search.q ? [{ value: "relevance" as const, label: "Best match" }] : []), { value: "downloads", label: "Most downloaded" }, { value: "updated", label: "Last updated" },
  ];
  const code = codeOf(results.error);
  const needsKey = code === "source_key_missing" || code === "source_key_rejected";
  return (
    <Page title="Worlds" parent={server ? { to: `/import?server=${server.id}`, label: `Replace the world of ${server.name}` } : { to: "/servers", label: "Servers" }}
      description={server ? `Adventure maps and finished worlds from CurseForge, for ${server.name}.` : "Adventure maps and finished worlds from CurseForge. One becomes a new server, or replaces the world of a server you have."}>
      <Section>
        <Stack>
          {!needsKey && <Filters on={search.q !== "" || search.version !== ""}>
            <Form onSubmit={() => send(text.trim(), version.trim())}>
              <FieldRow>
                <TextField type="search" label="Search worlds" value={text} onChange={(v) => { setText(v); if (!v) send("", search.version); }} maxLength={100} />
                <TextField label="Minecraft version" value={version} onChange={(v) => { setVersion(v); if (!v) send(search.q, ""); }} placeholder="Any" maxLength={20} error={wrongVersion ? "Write it like 1.21.1" : null} />
                <SelectField label="Sort by" value={search.sort} onChange={(sort) => setSearch({ ...search, sort })} options={sorts} />
              </FieldRow>
              <FormActions><Button submit icon="search" disabled={wrongVersion}>Search</Button></FormActions>
            </Form>
          </Filters>}
          {results.error && (needsKey
            ? <EmptyState title={code === "source_key_rejected" ? "CurseForge no longer accepts the saved key" : "CurseForge needs an API key"} actions={<Button kind="primary" icon="key" onClick={() => setAskKey(true)}>Add key</Button>}>You need it once, for all servers.</EmptyState>
            : <Notice tone="bad">{messageOf(results.error)}</Notice>)}
          {results.isPending && <Loading label="Searching" />}
          {results.data && found.length === 0 && !results.hasNextPage && <EmptyState title="No world matches">Try a shorter name or another version.</EmptyState>}
          {found.length > 0 && (
            <TileGrid label={search.q ? "Search results" : "Available worlds"}>
              {found.map((w) => (
                <Tile key={w.project_id} title={w.name} to={w.url} picture={w.picture_url} text={w.summary}
                  facts={[`${compact(w.downloads)} downloads`, <>Updated <Time value={w.updated_at} /></>]}
                  action={<LinkButton small label={`Choose ${w.name}`} to={`/worlds/${w.project_id}${serverId ? `?server=${serverId}` : ""}`}>Choose</LinkButton>} />
              ))}
            </TileGrid>
          )}
          {results.hasNextPage && <Button onClick={() => void results.fetchNextPage()} busy={results.isFetchingNextPage}>More results</Button>}
        </Stack>
      </Section>
      {askKey && <KeyDialog rejected={code === "source_key_rejected"} onClose={() => setAskKey(false)} />}
    </Page>
  );
}
