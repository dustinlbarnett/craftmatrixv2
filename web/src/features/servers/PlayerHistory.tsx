import { keepPreviousData, useInfiniteQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, type Schema } from "@/api";
import { Button, DataTable, Dialog, EmptyState, Row, Section, Segments, SelectField, Stack, Status, Text, TextField, Time, Toolbar } from "@/components";
import { num, playtime, when } from "@/lib/format";
import { QueryView } from "../QueryView";
import { useServer } from "./ServerPage";

const ranges = { day: 86_400, week: 7 * 86_400, month: 30 * 86_400, all: null };
type Range = keyof typeof ranges;
type Sort = "last_seen" | "time_played";

/** Counted at the time of the read, so that the range moves along. */
const start = (range: Range) => (ranges[range] === null ? undefined : new Date(Date.now() - ranges[range] * 1000).toISOString());

/** The control plane reads the log of the server this often. */
const every = 60_000;

/** Who played on the server, when they were last on and for how long. */
export function PlayerHistory() {
  const [view, setView] = useState<"players" | "visits">("players");
  const [range, setRange] = useState<Range>("month");
  return (
    <Section title="Player history" description="Everyone who played here. It is updated every minute.">
      <Stack>
        <Row>
          <Segments label="Show" value={view} onChange={setView} options={[{ value: "players", label: "Players" }, { value: "visits", label: "Visits" }]} />
          <Segments label="Time range" value={range} onChange={setRange} options={[{ value: "day", label: "24 hours" }, { value: "week", label: "7 days" }, { value: "month", label: "30 days" }, { value: "all", label: "All" }]} />
        </Row>
        {view === "players" ? <Players range={range} /> : <Visits range={range} />}
      </Stack>
    </Section>
  );
}

function Players({ range }: { range: Range }) {
  const { id } = useServer();
  const [find, setFind] = useState("");
  const [sort, setSort] = useState<Sort>("last_seen");
  const [open, setOpen] = useState<string | null>(null);
  const q = find.trim() || undefined;
  const query = useInfiniteQuery({
    queryKey: ["instance", id, "player-history", range, sort, q],
    queryFn: ({ pageParam }) => call(api.GET("/instances/{id}/player-history", { params: { path: { id }, query: { q, sort, from: start(range), cursor: pageParam, limit: 10 } } })),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    placeholderData: keepPreviousData,
    refetchInterval: every,
  });
  return (
    <>
      <Toolbar label="Filter players">
        <TextField label="Find a player" type="search" value={find} onChange={setFind} maxLength={64} />
        <SelectField label="Sort by" value={sort} onChange={(v) => setSort(v as Sort)} options={[{ value: "last_seen", label: "Last seen" }, { value: "time_played", label: "Time played" }]} />
      </Toolbar>
      <QueryView query={query}>
        {({ pages }) => (
          <Stack>
            <DataTable label="Player history" dense rows={pages.flatMap((p) => p.items)} rowKey={(p) => p.name} empty={<Nobody since={pages[0]?.since ?? null} filtered={!!q} />} columns={[
              { header: "Player", cell: (p) => <Text strong>{p.name}</Text> },
              { header: "Last seen", cell: (p) => (p.online ? <Status tone="good">Online</Status> : <Time value={p.last_seen_at} />) },
              { header: "Time played", numeric: true, cell: (p) => playtime(p.seconds_played) },
              { header: "Visits", numeric: true, cell: (p) => num(p.visits) },
              { header: "First seen", wideOnly: true, cell: (p) => <Time value={p.first_seen_at} /> },
              { header: "Actions", actions: true, cell: (p) => <Button small label={`Visits of ${p.name}`} onClick={() => setOpen(p.name)}>Visits</Button> },
            ]} />
            {query.hasNextPage && <Row><Button onClick={() => void query.fetchNextPage()} busy={query.isFetchingNextPage}>More players</Button></Row>}
            {range === "all" && pages[0]?.since && <Text tone="muted" size="small">Nothing is known from before {when(pages[0].since)}.</Text>}
          </Stack>
        )}
      </QueryView>
      {open && <Dialog title={`Visits of ${open}`} wide onClose={() => setOpen(null)}><Visits range={range} name={open} /></Dialog>}
    </>
  );
}

function Nobody({ since, filtered }: { since: string | null; filtered: boolean }) {
  if (since === null) return <EmptyState title="The log was not read yet">This takes about a minute while the host is online.</EmptyState>;
  return <EmptyState title={filtered ? "Nobody with that name" : "Nobody played in this time"} />;
}

/** Each time that somebody joined and left, the latest first. */
function Visits({ range, name }: { range: Range; name?: string }) {
  const { id } = useServer();
  const query = useInfiniteQuery({
    queryKey: ["instance", id, "player-visits", range, name],
    queryFn: ({ pageParam }) => call(api.GET("/instances/{id}/player-visits", { params: { path: { id }, query: { name, from: start(range), cursor: pageParam, limit: 20 } } })),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    placeholderData: keepPreviousData,
    refetchInterval: every,
  });
  type Visit = Schema["PlayerVisitList"]["items"][number];
  return (
    <QueryView query={query}>
      {({ pages }) => (
        <Stack>
          <DataTable<Visit> label={name ? `Visits of ${name}` : "Visits"} dense rows={pages.flatMap((p) => p.items)} rowKey={(v) => `${v.joined_at} ${v.name}`} empty={<EmptyState title="Nobody played in this time" />} columns={[
            ...(name ? [] : [{ header: "Player", cell: (v: Visit) => <Text strong>{v.name}</Text> }]),
            { header: "Joined", cell: (v) => <Time value={v.joined_at} exact /> },
            { header: "Left", cell: (v) => (v.left_at ? <Time value={v.left_at} exact /> : <Status tone="good">Online</Status>) },
            { header: "Time played", numeric: true, cell: (v) => playtime(v.seconds) },
          ]} />
          {query.hasNextPage && <Row><Button onClick={() => void query.fetchNextPage()} busy={query.isFetchingNextPage}>Older visits</Button></Row>}
        </Stack>
      )}
    </QueryView>
  );
}
