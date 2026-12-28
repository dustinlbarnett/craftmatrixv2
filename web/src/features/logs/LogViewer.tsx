import { useInfiniteQuery, type InfiniteData } from "@tanstack/react-query";
import { useEffect, useMemo, useState } from "react";
import { api, call, codeOf, messageOf, type Schema } from "@/api";
import { Button, ConsoleView, EmptyState, FieldRow, Filters, Form, FormActions, LinkButton, Loading, Notice, Section, Stack, SwitchField, Text, TextField } from "@/components";
import { consoleLines } from "./lines";

type Filter = { q: string; from: string; to: string };
const everything: Filter = { q: "", from: "", to: "" };
const keepLive = 5_000;
const iso = (local: string) => (local ? new Date(local).toISOString() : undefined);

/** Reads, searches, follows and downloads one log. */
export function LogViewer({ id, name, live: canFollow }: { id: string; name: string; live: boolean }) {
  const [form, setForm] = useState(everything);
  const [filter, setFilter] = useState(everything);
  const [follow, setFollow] = useState(canFollow);
  // Live lines only belong at the end of an unfiltered log.
  const plain = !filter.q && !filter.to;
  const range = { from: iso(filter.from), to: iso(filter.to) };

  const pages = useInfiniteQuery<Schema["LogPage"], Error, InfiniteData<Schema["LogPage"]>, unknown[], string | undefined>({
    queryKey: ["log", id, filter],
    queryFn: ({ pageParam }) => call(api.GET("/log-sets/{id}/lines", { params: { path: { id }, query: { ...range, q: filter.q || undefined, cursor: pageParam } } })),
    initialPageParam: undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    staleTime: Infinity,
    gcTime: 0,
  });
  const live = useLiveLines(id, canFollow && follow && plain);
  const lines = useMemo(() => consoleLines(pages.data?.pages ?? [], plain ? live : []), [pages.data, live, plain]);
  const offline = codeOf(pages.error) === "host_offline";
  const query = new URLSearchParams(Object.entries(range).filter((e): e is [string, string] => e[1] !== undefined)).toString();

  return (
    <Section title="Log" description="Console output and crash reports. Log files that plugins write for themselves are not included."
      actions={<>
        {canFollow && <SwitchField label="Follow live" checked={follow && plain} disabled={!plain} onChange={setFollow} />}
        <LinkButton small icon="download" download to={`/api/v1/log-sets/${id}/download${query && `?${query}`}`}>Download</LinkButton>
      </>}>
      <Stack>
        <Filters on={filter.q !== "" || filter.from !== "" || filter.to !== ""}>
          <Form onSubmit={() => setFilter({ ...form, q: form.q.trim() })}>
            <FieldRow>
              <TextField type="search" label="Find text" value={form.q} onChange={(q) => setForm({ ...form, q })} maxLength={200} />
              <TextField type="datetime-local" label="From" value={form.from} onChange={(from) => setForm({ ...form, from })} />
              <TextField type="datetime-local" label="Until" value={form.to} onChange={(to) => setForm({ ...form, to })} />
            </FieldRow>
            <FormActions>
              {(filter.q || filter.from || filter.to) && <Button onClick={() => { setForm(everything); setFilter(everything); }}>Clear</Button>}
              <Button submit icon="search">Search</Button>
            </FormActions>
          </Form>
        </Filters>
        {pages.error && <Notice tone={offline ? "warn" : "bad"} title={offline ? "The host is offline" : "The log could not be read"} actions={<Button small onClick={() => void pages.refetch()}>Try again</Button>}>{offline ? "Logs stay on their host, so they can be read again when it is back." : messageOf(pages.error)}</Notice>}
        {pages.isPending && <Loading label="Reading the log" />}
        {pages.data && (lines.length === 0
          ? <EmptyState title={filter.q ? "No line has that text" : "Nothing was logged in this time"} />
          : <ConsoleView tall follow={plain} label={`Log of ${name}`} lines={lines} find={filter.q} before={pages.hasNextPage
            ? <Button small onClick={() => void pages.fetchNextPage()} busy={pages.isFetchingNextPage}>Load older lines</Button>
            : <Text tone="muted" size="small">This is where the log starts.</Text>} />)}
      </Stack>
    </Section>
  );
}

function useLiveLines(id: string, on: boolean) {
  const [lines, setLines] = useState<Schema["LogLine"][]>([]);
  useEffect(() => {
    if (!on) return;
    const source = new EventSource(`/api/v1/log-sets/${id}/stream`);
    // A busy server writes many lines a second, so they are shown in small groups.
    let waiting: Schema["LogLine"][] = [];
    source.addEventListener("log", (e) => waiting.push(JSON.parse((e as MessageEvent<string>).data)));
    const timer = setInterval(() => {
      if (waiting.length === 0) return;
      const add = waiting;
      waiting = [];
      setLines((all) => [...all, ...add].slice(-keepLive));
    }, 300);
    return () => {
      source.close();
      clearInterval(timer);
    };
  }, [id, on]);
  return lines;
}
