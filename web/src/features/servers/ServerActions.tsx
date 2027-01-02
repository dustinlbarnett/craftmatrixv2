import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useNavigate } from "react-router";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, CheckboxField, ConfirmDialog, EntryList, IconButton, Menu, Notice, NumberField, TextField, type MenuItem } from "@/components";
import { count } from "@/lib/format";
import { canBackUp } from "../backups/targets";
import { CopyDialog, MoveDialog } from "./MoveDialogs";
import { useWaiting } from "./waiting";

type Instance = Schema["Instance"];
type State = Schema["InstanceState"];
type Ask = "stop" | "restart" | "kill" | "copy" | "move" | "remove" | null;

const from: Record<"start" | "stop" | "restart" | "kill", State[]> = {
  start: ["stopped", "crashed"],
  stop: ["running", "unhealthy", "starting", "crashed"],
  restart: ["running", "unhealthy"],
  kill: ["running", "unhealthy", "starting", "stopping", "crashed"],
};
export const can = (action: keyof typeof from, i: Instance) => from[action].includes(i.state) && !i.active_job_id;

const at = (i: Instance) => ({ params: { path: { id: i.id } } });
const changes = (i: Instance) => [["instances"], ["instance", i.id], ["jobs"]];

function useStart(i: Instance) {
  return useAction(() => call(api.POST("/instances/{id}/start", at(i))), { changes: changes(i) });
}

/** The one most useful action in a list. */
export function ServerQuickActions({ instance: i }: { instance: Instance }) {
  const operator = useMay("operator", i.id);
  const [ask, setAsk] = useState<Ask>(null);
  const start = useStart(i);
  if (!operator) return null;
  return (
    <>
      {can("start", i)
        ? <IconButton icon="start" label={`Start ${i.name}`} onClick={() => start.mutate()} disabled={start.isPending} />
        : <IconButton icon="restart" label={`Restart ${i.name}`} onClick={() => setAsk("restart")} disabled={!can("restart", i)} />}
      <IconButton icon="stop" label={`Stop ${i.name}`} onClick={() => setAsk("stop")} disabled={!can("stop", i)} />
      <Asked ask={ask} instance={i} onClose={() => setAsk(null)} />
    </>
  );
}

export function ServerActions({ instance: i }: { instance: Instance }) {
  const operator = useMay("operator", i.id);
  // A new world and removing it change what is on the host, so they need the role for all servers.
  const admin = useMay("admin");
  const [ask, setAsk] = useState<Ask>(null);
  const start = useStart(i);
  const navigate = useNavigate();
  if (!operator) return null;
  const more: MenuItem[] = [
    ...(admin && i.kind === "server" ? [{ label: "Replace world", icon: "world", disabled: i.active_job_id !== null, onSelect: () => void navigate(`/import?server=${i.id}`) } as const,
      { label: "Copy server", icon: "copy", disabled: !canBackUp(i), onSelect: () => setAsk("copy") } as const,
      { label: "Move to another host", icon: "move", disabled: !canBackUp(i), onSelect: () => setAsk("move") } as const, "separator" as const] : []),
    { label: "Force kill", icon: "kill", danger: true, disabled: !can("kill", i), onSelect: () => setAsk("kill") },
  ];
  if (admin) more.push("separator", { label: `Remove ${i.kind}`, icon: "remove", danger: true, disabled: i.active_job_id !== null, onSelect: () => setAsk("remove") });
  return (
    <>
      {can("start", i) && <Button kind="primary" icon="start" onClick={() => start.mutate()} busy={start.isPending}>Start</Button>}
      {!can("start", i) && <Button icon="restart" onClick={() => setAsk("restart")} disabled={!can("restart", i)}>Restart</Button>}
      {(!can("start", i) || can("stop", i)) && <Button icon="stop" onClick={() => setAsk("stop")} disabled={!can("stop", i)}>Stop</Button>}
      <Menu label={`More actions for ${i.name}`} items={more} />
      <Asked ask={ask} instance={i} onClose={() => setAsk(null)} />
    </>
  );
}

function Asked({ ask, instance, onClose }: { ask: Ask; instance: Instance; onClose: () => void }) {
  if (ask === "stop" || ask === "restart") return <StopDialog instance={instance} restart={ask === "restart"} onClose={onClose} />;
  if (ask === "kill") return <KillDialog instance={instance} onClose={onClose} />;
  if (ask === "copy") return <CopyDialog instance={instance} onClose={onClose} />;
  if (ask === "move") return <MoveDialog instance={instance} onClose={onClose} />;
  if (ask === "remove") return <RemoveDialog instance={instance} onClose={onClose} />;
  return null;
}

/** What players notice, in one sentence. */
export function whoIsOn(i: Pick<Instance, "kind" | "players">, verb: string): string {
  const online = i.players?.online ?? 0;
  if (online === 0) return "Nobody is online.";
  return i.kind === "proxy"
    ? `${count(online, "player")} will be disconnected from every server behind this proxy when it ${verb}.`
    : `${count(online, "player")} ${online === 1 ? "is" : "are"} online and will be disconnected.`;
}

export function WarningFields({ seconds, onSeconds, message, onMessage }: { seconds: number | null; onSeconds: (n: number | null) => void; message: string; /** Left out where a message cannot be sent. */ onMessage?: (m: string) => void }) {
  return (
    <>
      <NumberField label="Warn players for" unit="seconds" value={seconds} onChange={onSeconds} min={0} max={3600} hint="Skipped when nobody is online" required />
      {onMessage && <TextField label="Message" value={message} onChange={onMessage} maxLength={200} hint="Shown in the game with the countdown" optional />}
    </>
  );
}

/** Stops or restarts, after a question. A restart says which saved changes it puts in use. */
export function StopDialog({ instance: i, restart, onClose, apply }: {
  instance: Instance; restart: boolean; onClose: (done: boolean) => void;
  /** Saves changes and restarts to put them in use, in place of a plain restart. */
  apply?: { changes: string[]; run: (warningSeconds: number) => Promise<unknown> };
}) {
  const [seconds, setSeconds] = useState<number | null>(30);
  const [message, setMessage] = useState("");
  const action = restart ? "Restart" : "Stop";
  const crashed = !restart && i.state === "crashed";
  const run = useAction((): Promise<unknown> => {
    if (apply) return apply.run(seconds ?? 0);
    const options = { ...at(i), body: i.kind === "proxy" ? {} : { warning_seconds: crashed ? 0 : seconds ?? 0, ...(message ? { message } : {}) } };
    return restart ? call(api.POST("/instances/{id}/restart", options)) : call(api.POST("/instances/{id}/stop", options));
  }, { quiet: true, changes: changes(i), onSuccess: () => onClose(true) });
  return (
    <ConfirmDialog title={`${action} ${i.name}?`} action={action} busy={run.isPending} error={messageOf(run.error)} onConfirm={() => run.mutate()} onClose={() => onClose(false)}
      description={crashed ? "It has crashed, and its host keeps trying to start it. Stopping ends that." : `${whoIsOn(i, restart ? "restarts" : "stops")}${i.kind === "server" ? " The world is saved first." : ""}`}>
      {i.kind === "server" && !crashed && <WarningFields seconds={seconds} onSeconds={setSeconds} message={message} onMessage={apply ? undefined : setMessage} />}
      {restart && <Applied instance={i} more={apply?.changes ?? []} />}
    </ConfirmDialog>
  );
}

/** What a restart puts in use. */
function Applied({ instance, more }: { instance: Instance; more: string[] }) {
  const waiting = useWaiting(instance);
  if (waiting.length + more.length === 0) return null;
  return (
    <Notice title="These changes go in use">
      <EntryList label="Changes that go in use" entries={[...more.map((m) => ({ key: m, title: m, note: undefined })), ...waiting.map((w) => ({ key: w.key, title: w.title, note: w.note }))]} />
      If the server does not come back, they are undone.
    </Notice>
  );
}

function KillDialog({ instance: i, onClose }: { instance: Instance; onClose: () => void }) {
  const [sure, setSure] = useState(false);
  const run = useAction(() => call(api.POST("/instances/{id}/kill", { ...at(i), body: { confirm_data_loss: true } })), { quiet: true, changes: changes(i), onSuccess: onClose });
  return (
    <ConfirmDialog title={`Force kill ${i.name}?`} danger action="Force kill" busy={run.isPending} error={messageOf(run.error)} onConfirm={() => run.mutate()} onClose={onClose}
      description="Use this only when a normal stop does not work.">
      <Notice tone="bad" title="The world is not saved">Everything since the last save is lost, and the world can be damaged.</Notice>
      <CheckboxField label="I accept that data can be lost" checked={sure} onChange={setSure} required />
    </ConfirmDialog>
  );
}

function RemoveDialog({ instance: i, onClose }: { instance: Instance; onClose: () => void }) {
  const navigate = useNavigate();
  const [sure, setSure] = useState(false);
  const proxy = useQuery({ ...queries.instance(i.proxy_id ?? ""), enabled: i.proxy_id !== null });
  const run = useAction(() => call(api.DELETE("/instances/{id}", { params: { path: { id: i.id }, query: { confirm_name: i.name, confirm_restarts: i.proxy_id ? true : undefined } } })), {
    quiet: true, changes: changes(i), done: `Removing ${i.name}`, onSuccess: () => void navigate("/servers"),
  });
  return (
    <ConfirmDialog title={`Remove ${i.name}?`} danger action={`Remove ${i.kind}`} typeName={i.name} busy={run.isPending} missing={i.proxy_id !== null && !proxy.data ? "Wait until its proxy is checked." : null} error={messageOf(run.error)}
      onConfirm={() => run.mutate()} onClose={onClose}
      description="It stops and leaves its proxy, groups and schedules. Its world, files and backups are kept, so you can deploy it again.">
      {proxy.data && <CheckboxField label={`Also restart ${proxy.data.name}`} hint={whoIsOn(proxy.data, "restarts")} checked={sure} onChange={setSure} required />}
    </ConfirmDialog>
  );
}
