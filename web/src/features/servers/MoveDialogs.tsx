import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useNavigate } from "react-router";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { CheckboxField, ConfirmDialog, LinkButton, Notice, NumberField, TextField } from "@/components";
import { HostField, JoinFields, placeProblem, usePlacement } from "../deploy/PlanFields";
import { emptyPlan, nameProblem, toServer, type Plan } from "../deploy/plan";
import { whoIsOn, WarningFields } from "./ServerActions";

type Instance = Schema["Instance"];

/** The files travel packed and are then unpacked, so for a while they are there twice. */
const roomFor = (i: Instance) => (i.usage?.disk_used_mb ? 2 * i.usage.disk_used_mb : undefined);

/** Moves a server with everything that belongs to it to another host. */
export function MoveDialog({ instance: i, onClose }: { instance: Instance; onClose: () => void }) {
  const navigate = useNavigate();
  const hosts = useQuery(queries.hosts());
  const proxy = useQuery({ ...queries.instance(i.proxy_id ?? ""), enabled: i.proxy_id !== null });
  const [hostId, setHostId] = useState("");
  const [port, setPort] = useState(i.host_port);
  const [sure, setSure] = useState(false);
  const [seconds, setSeconds] = useState<number | null>(30);
  const [message, setMessage] = useState("");
  const direct = i.exposure === "direct";
  const plan: Plan = { ...emptyPlan, name: i.name, memory: i.memory_mb, exposure: i.exposure, port };
  const placement = usePlacement(plan, roomFor(i));
  const from = hosts.data?.find((h) => h.id === i.host_id)?.name ?? "the old host";
  const alone = hosts.data?.length === 1;
  const running = i.state !== "stopped";
  const run = useAction(() => call(api.POST("/instances/{id}/move", {
    params: { path: { id: i.id } },
    body: { host_id: hostId, host_port: direct ? port : null, confirm_restarts: sure, warning_seconds: seconds ?? 0, ...(message ? { message } : {}) },
  })), { quiet: true, changes: [["instances"], ["instance", i.id], ["jobs"], ["hosts"]], onSuccess: (batch) => void navigate(`/activity/batches/${batch.id}`) });
  return (
    <ConfirmDialog title={`Move ${i.name} to another host?`} action="Move server" busy={run.isPending} error={messageOf(run.error)} onConfirm={() => run.mutate()} onClose={onClose}
      missing={alone ? "Add a second host first." : hostId ? placeProblem(placement.data, hostId) : "Choose a host."}
      description="It takes along its world, files, settings, groups and schedules.">
      {alone
        ? <Notice title="There is no other host yet" actions={<LinkButton small to="/hosts/new">Add host</LinkButton>}>A server can move once a second computer is connected.</Notice>
        : <HostField plan={plan} hostId={hostId} onHost={setHostId} except={i.host_id} diskMb={roomFor(i)} />}
      {direct && <NumberField label="Port" value={port} onChange={setPort} min={1024} max={65535} hint="On the new host. Players connect to the address of that host from then on" required />}
      <Notice tone="warn" title={running ? "It is offline during the move" : "It stays stopped"}>
        {`${running ? `${whoIsOn(i, "stops")} It starts again once all files have arrived, which can take a while for a large world. ` : ""}If the move fails, it stays on ${from}. Otherwise its old files are kept there for 7 days. Its earlier logs are no longer shown.`}
      </Notice>
      {proxy.data && <CheckboxField label={`Also restart ${proxy.data.name}`} hint={`It has to learn the new address. ${whoIsOn(proxy.data, "restarts")}`} checked={sure} onChange={setSure} required />}
      {running && <WarningFields seconds={seconds} onSeconds={setSeconds} message={message} onMessage={setMessage} />}
    </ConfirmDialog>
  );
}

/** A port that no server on the host has, from the one that the other server uses. */
function freePort(from: number, hostId: string, instances: Instance[]): number {
  const used = new Set(instances.filter((i) => i.host_id === hostId).map((i) => i.host_port));
  let port = from;
  while (used.has(port) && port < 65535) port++;
  return port;
}

/** Makes a second server with the same files. */
export function CopyDialog({ instance: i, onClose }: { instance: Instance; onClose: () => void }) {
  const navigate = useNavigate();
  const instances = useQuery(queries.instances());
  const [hostId, setHostId] = useState(i.host_id);
  const [edited, setEdited] = useState<Plan | null>(null);
  const [port, setPort] = useState<number | null | undefined>(); // until the person types one, it follows the host
  const plan: Plan = {
    ...(edited ?? { ...emptyPlan, name: `${i.name.slice(0, 35)}-copy`, memory: i.memory_mb, exposure: i.exposure, accessChosen: true, proxyId: i.proxy_id ?? "" }),
    port: port === undefined ? freePort(i.host_port ?? 25565, hostId, instances.data ?? []) : port,
  };
  const change = (next: Plan) => {
    if (next.port !== plan.port) setPort(next.port);
    setEdited(next);
  };
  const placement = usePlacement(plan, roomFor(i));
  const wrongName = nameProblem(plan.name, instances.data?.map((x) => x.name) ?? []);
  const run = useAction(() => {
    const { name, exposure, host_port, memory_mb, ...rest } = toServer(plan, i);
    return call(api.POST("/instances/{id}/copy", { params: { path: { id: i.id } }, body: { name, exposure, host_port, memory_mb, host_id: hostId, ...("proxy" in rest ? { proxy: rest.proxy } : {}) } }));
  }, { quiet: true, changes: [["instances"], ["instance", i.id], ["hosts"], ["volumes"], ["jobs"]], onSuccess: (out) => void navigate(out.batch ? `/activity/batches/${out.batch.id}` : `/servers/${out.instance.id}`) });
  return (
    <ConfirmDialog title={`Copy ${i.name}?`} action="Copy server" busy={run.isPending} error={messageOf(run.error)} onConfirm={() => run.mutate()} onClose={onClose}
      missing={wrongName ?? placeProblem(placement.data, hostId)}
      description={`Makes a new server with the same world, ${i.software === "bedrock" ? "add-ons" : "plugins"}, files and settings. ${i.state === "stopped" ? "" : `Players on ${i.name} can go on playing. `}Backups, groups and schedules are not copied.`}>
      <TextField label="Name" value={plan.name} onChange={(name) => change({ ...plan, name })} error={wrongName} hint="Small letters, digits and dashes, such as survival" maxLength={40} required />
      <HostField plan={plan} hostId={hostId} onHost={setHostId} diskMb={roomFor(i)} />
      <JoinFields plan={plan} onChange={change} kind="server" bedrock={i.software === "bedrock"} />
      <NumberField label="Memory" unit="MB" value={plan.memory} onChange={(memory) => change({ ...plan, memory })} min={256} step={256} required />
    </ConfirmDialog>
  );
}
