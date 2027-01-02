import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import { useState } from "react";
import days from "virtual:whats-new";
import { queries } from "@/api";
import { useMay } from "@/app/session";
import { Button, Changes, Page, Row, Section, Stack, Stats, TextLink, type Stat } from "@/components";
import { count, day, num } from "@/lib/format";
import { VersionFacts } from "../about/VersionFacts";
import { QueryView } from "../QueryView";
import { kinds, playersOnline } from "../servers/tree";
import { useUpdateCount } from "../updates/news";

/** How many days of changes show at first. */
const recent = 2;

/** What the name in the corner leads to. Everyone sees the numbers of what they have access to. */
export function HomePage() {
  const updates = useQuery(queries.updates());
  const [all, setAll] = useState(false);
  return (
    <Page title="Home" description="Your servers at a glance, and what is new in CraftMatrix.">
      <Numbers />
      <Section title="Version" actions={<TextLink to="/about">About CraftMatrix</TextLink>}>
        <QueryView query={updates}>{(u) => <VersionFacts updates={u} columns />}</QueryView>
      </Section>
      <Section title="What's new" description="What changed in CraftMatrix, up to the version that you run.">
        <Stack gap="loose">
          {(all ? days : days.slice(0, recent)).map((d) => <Changes key={d.date} title={day(d.date)} changes={d.changes} />)}
          {!all && days.length > recent && <Row><Button onClick={() => setAll(true)}>Show older changes</Button></Row>}
        </Stack>
      </Section>
    </Page>
  );
}

function Numbers() {
  const instances = useQuery(queries.instances());
  const hosts = useQuery(queries.hosts());
  const alerts = useQuery(queries.alerts());
  const updates = useQuery(queries.updates());
  const outdated = useUpdateCount();
  const everything = useMay("viewer");

  const servers = instances.data?.filter((i) => i.kind === "server") ?? [];
  const proxies = instances.data?.filter((i) => i.kind === "proxy") ?? [];
  const online = playersOnline(instances.data ?? []);
  const busy = servers.filter((i) => i.players?.online).length;
  const offline = hosts.data?.filter((h) => h.status === "offline").length ?? 0;
  const open = alerts.data?.filter((a) => !a.resolved_at).length ?? 0;

  const stats: Stat[] = [
    { label: "Servers", to: "/servers", ...known(instances, servers.length, states(servers)) },
    ...(proxies.length > 0 ? [{ label: "Proxies", to: "/servers", ...known(instances, proxies.length, states(proxies)) }] : []),
    { label: "Players online", to: "/servers", ...known(instances, online, { note: online === 0 ? "Nobody is playing" : busy > 0 ? `On ${count(busy, "server")}` : "On a proxy" }) },
    ...(everything ? [{ label: "Hosts", to: "/hosts", ...known(hosts, hosts.data?.length ?? 0, offline > 0 ? { note: `${num(offline)} offline`, tone: "warn" } : { note: `${num(hosts.data?.filter((h) => h.status === "online").length ?? 0)} online` }) }] : []),
    { label: "Open alerts", to: "/alerts", ...known(alerts, open, open > 0 ? { note: "Look into it", tone: "warn" } : { note: "No problems found" }) },
    { label: "Updates", to: "/updates", ...known(updates, outdated, { note: !updates.data?.checked_at ? "Not checked yet" : outdated > 0 ? "Available" : updates.data.unavailable.length > 0 ? "Some sites did not answer" : "Everything is up to date" }) },
  ];
  return <Stats label="Numbers" stats={stats} />;
}

type Said = Pick<Stat, "value" | "note" | "tone">;

/** A number that could not be read is not a zero. */
function known(query: UseQueryResult, value: number, said: Said): Said {
  if (query.data !== undefined) return { value: num(value), ...said };
  return { note: query.isPending ? "Loading" : "Could not be loaded" };
}

function states(of: { state: string }[]): Said {
  const problems = of.filter((i) => (kinds.problem.states as string[]).includes(i.state)).length;
  const running = `${num(of.filter((i) => i.state === "running").length)} running`;
  return problems > 0 ? { note: `${running}, ${count(problems, "problem")}`, tone: "warn" } : { note: running };
}
