import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { queries, type Schema } from "@/api";
import { Segments, Stack, TimeChart, Toolbar } from "@/components";
import { megabytes, num } from "@/lib/format";
import { QueryView } from "../QueryView";
import { useServer } from "./ServerPage";

const ranges = { hour: 3_600, day: 86_400, week: 7 * 86_400, month: 30 * 86_400 };
type Range = keyof typeof ranges;

export function PerformanceTab() {
  const server = useServer();
  const host = useQuery(queries.host(server.host_id));
  const ticks = server.kind === "server" && server.software !== "bedrock";
  return <Performance of="instances" id={server.id} kind={server.kind} speed={ticks ? { oldAgent: host.data?.agent_outdated ? host.data.name : undefined } : undefined} />;
}

type PerformanceProps = {
  of: "hosts" | "instances";
  id: string;
  kind?: Schema["InstanceKind"];
  /** For a Java server, with the name of its host if the agent there is old. */
  speed?: { oldAgent?: string };
};

/** CPU, memory and disk history of a host, server or proxy, and how fast the game of a Java server runs. */
export function Performance({ of, id, kind, speed }: PerformanceProps) {
  const [range, setRange] = useState<Range>("day");
  const query = useQuery({ ...queries.metrics(of, id, ranges[range]), placeholderData: keepPreviousData });
  return (
    <Stack>
      <Toolbar label="Time range">
        <Segments label="Time range" value={range} onChange={setRange} options={[{ value: "hour", label: "1 hour" }, { value: "day", label: "24 hours" }, { value: "week", label: "7 days" }, { value: "month", label: "30 days" }]} />
      </Toolbar>
      <QueryView query={query}>
        {({ from, to, series: s }) => {
          const time = (p: Schema["MetricPoint"]) => new Date(p.time).getTime();
          const base = { from, to, stepSeconds: s.step_seconds };
          const ticks = s.points.filter((p) => p.tps_avg !== null);
          return (
            <Stack>
              {speed && <TimeChart {...base} title="Game speed (TPS)" low limit={20} format={num} points={ticks.map((p) => ({ time: time(p), value: p.tps_avg!, peak: p.tps_low ?? undefined }))}
                note={ticks.length === 0 && speed.oldAgent ? `Update the agent on ${speed.oldAgent} to measure this.` : "Minecraft runs at 20 ticks per second. Below that, players notice lag. There is no data while the game pauses because nobody is online."} />}
              <TimeChart {...base} title="CPU" limit={s.limits.cpu_cores} format={(n) => `${num(n)} cores`} points={s.points.map((p) => ({ time: time(p), value: p.cpu_avg, peak: p.cpu_peak }))} />
              <TimeChart {...base} title="Memory" limit={s.limits.memory_mb} unit={1024} format={megabytes} points={s.points.map((p) => ({ time: time(p), value: p.memory_avg_mb, peak: p.memory_peak_mb }))}
                note={kind ? "Java often reserves all of its memory at the start, so a high and flat line is normal." : undefined} />
              <TimeChart {...base} title={kind === "server" ? "World and files" : "Disk"} limit={s.limits.disk_mb} unit={1024} format={megabytes} points={s.points.filter((p) => p.disk_used_mb !== null).map((p) => ({ time: time(p), value: p.disk_used_mb! }))} />
            </Stack>
          );
        }}
      </QueryView>
    </Stack>
  );
}
