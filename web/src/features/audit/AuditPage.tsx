import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, queries, type Schema } from "@/api";
import { Button, DataTable, EmptyState, Page, Section, SelectField, Stack, Status, Text, TextField, TextLink, Time, Toolbar, type Tone } from "@/components";
import { QueryView } from "../QueryView";
import { actionName, actions } from "./actions";

const outcomes: Record<Schema["AuditEvent"]["outcome"], [Tone, string]> = { accepted: ["unknown", "Started"], succeeded: ["good", "Done"], failed: ["bad", "Failed"], denied: ["warn", "Not allowed"] };
const results: Record<NonNullable<Schema["AuditEvent"]["result"]>, [Tone, string]> = { running: ["busy", "Running"], succeeded: outcomes.succeeded, failed: outcomes.failed, canceled: ["idle", "Canceled"] };

function Result({ event: e }: { event: Schema["AuditEvent"] }) {
  const [tone, text] = e.result ? results[e.result] : outcomes[e.outcome];
  return <Status tone={tone}>{text}</Status>;
}

const iso = (local: string) => (local ? new Date(local).toISOString() : undefined);

export function AuditPage() {
  const users = useQuery(queries.users());
  const [actor, setActor] = useState("");
  const [action, setAction] = useState("");
  const [from, setFrom] = useState("");
  const [to, setTo] = useState("");
  const filter = { actor_id: actor || undefined, action: action || undefined, from: iso(from), to: iso(to) };
  const events = useInfiniteQuery({
    queryKey: ["audit", filter],
    queryFn: ({ pageParam }) => call(api.GET("/audit-events", { params: { query: { ...filter, cursor: pageParam } } })),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    staleTime: 0,
    refetchInterval: (q) => (q.state.data?.pages.some((p) => p.items.some((e) => e.result === "running")) ? 5_000 : false),
  });
  return (
    <Page title="Audit log" description="Who did what, newest first.">
      <Toolbar label="Filters">
        <SelectField label="Person" value={actor} onChange={setActor} placeholder="Everyone" options={(users.data ?? []).map((u) => ({ value: u.id, label: u.username }))} />
        <SelectField label="Action" value={action} onChange={setAction} placeholder="All actions" options={Object.entries(actions).map(([value, label]) => ({ value, label })).sort((a, b) => a.label.localeCompare(b.label))} />
        <TextField label="From" type="datetime-local" value={from} onChange={setFrom} />
        <TextField label="Until" type="datetime-local" value={to} onChange={setTo} />
      </Toolbar>
      <Section flush>
        <QueryView query={events}>
          {({ pages }) => (
            <DataTable label="Audit log" rows={pages.flatMap((p) => p.items)} rowKey={(e) => e.id} empty={<EmptyState title="Nothing matches" />} columns={[
              { header: "Action", cell: (e) => <Stack gap="none"><Text strong>{actionName(e.action)}</Text>{typeof e.details?.command === "string" && <Text mono size="small">{e.details.command}</Text>}</Stack> },
              { header: "On", cell: (e) => e.target_name ?? "-" },
              { header: "By", cell: (e) => <Stack gap="none"><Text>{e.actor_type === "system" ? "The platform" : e.actor_name}</Text>{e.source_ip && <Text tone="muted" size="small">{e.source_ip}</Text>}</Stack> },
              { header: "Result", cell: (e) => <Result event={e} /> },
              { header: "When", cell: (e) => <Time value={e.occurred_at} exact /> },
              { header: "Actions", actions: true, cell: (e) => e.job_id && <TextLink to={`/activity/jobs/${e.job_id}`}>Details</TextLink> },
            ]} />
          )}
        </QueryView>
      </Section>
      {events.hasNextPage && <Button onClick={() => void events.fetchNextPage()} busy={events.isFetchingNextPage}>Older events</Button>}
    </Page>
  );
}
