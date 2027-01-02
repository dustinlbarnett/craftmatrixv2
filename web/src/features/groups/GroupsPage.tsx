import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useNavigate } from "react-router";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { useMay, useMayAnywhere, useMayOn } from "@/app/session";
import {
  Button, CheckboxField, ChoiceField, ConfirmDialog, DataTable, Dialog, EmptyState, FieldRow, Form, FormActions, IconButton, List, Loading, Notice, NumberField, OrderedEditor, Page, Row, Section, SelectField, Stack, Status, SwitchField, Text, TextField, Time, useMissing,
} from "@/components";
import { dayNames, fromCron, sayRhythm, toCron, type Rhythm } from "@/lib/cron";
import { count, duration } from "@/lib/format";
import { CopyFields, useStorages } from "../backups/Copies";
import { QueryView } from "../QueryView";
import { WarningFields } from "../servers/ServerActions";

type Group = Schema["Group"];
type Schedule = Schema["Schedule"];

export function GroupsPage() {
  if (!useMay("viewer")) return <Page title="Schedules" description="Start, stop, restart, back up or send commands to your servers at set times."><Schedules /></Page>;
  return <Page title="Groups and schedules" description="Restart several servers in order, and start, stop, restart, back up or send commands at set times."><Groups /><Schedules /></Page>;
}

function Groups() {
  const groups = useQuery(queries.groups());
  const instances = useQuery(queries.instances());
  const admin = useMay("admin");
  const operator = useMay("operator");
  const [editing, setEditing] = useState<Group | "new" | null>(null);
  const [restarting, setRestarting] = useState<Group | null>(null);
  const [deleting, setDeleting] = useState<Group | null>(null);
  const name = (id: string) => instances.data?.find((i) => i.id === id)?.name ?? "a server";
  const remove = useAction((g: Group) => call(api.DELETE("/groups/{id}", { params: { path: { id: g.id } } })), { quiet: true, changes: [["groups"], ["schedules"]], done: "Group deleted", onSuccess: () => setDeleting(null) });
  const add = admin && <Button icon="add" onClick={() => setEditing("new")}>New group</Button>;
  return (
    <Section title="Groups" flush actions={groups.data?.length ? add : undefined}>
      <QueryView query={groups}>
        {(list) => (
          <DataTable label="Groups" rows={list} rowKey={(g) => g.id} empty={<EmptyState title="No groups yet" actions={add}>A group restarts its servers one at a time, and stops if one does not come back.</EmptyState>} columns={[
            { header: "Name", cell: (g) => <Text strong>{g.name}</Text> },
            { header: "Restart order", cell: (g) => g.instance_ids.length ? g.instance_ids.map(name).join(", then ") : <Text tone="muted">Empty</Text> },
            {
              header: "Actions", actions: true,
              cell: (g) => (
                <>
                  {operator && <IconButton icon="restart" label={`Restart ${g.name}`} disabled={g.instance_ids.length === 0} onClick={() => setRestarting(g)} />}
                  {admin && <IconButton icon="edit" label={`Edit ${g.name}`} onClick={() => setEditing(g)} />}
                  {admin && <IconButton icon="remove" label={`Delete ${g.name}`} onClick={() => setDeleting(g)} />}
                </>
              ),
            },
          ]} />
        )}
      </QueryView>
      {editing && <EditGroup group={editing === "new" ? null : editing} onClose={() => setEditing(null)} />}
      {restarting && <RestartGroup group={restarting} onClose={() => setRestarting(null)} />}
      {deleting && <ConfirmDialog title={`Delete ${deleting.name}?`} danger action="Delete group" busy={remove.isPending} error={messageOf(remove.error)} onConfirm={() => remove.mutate(deleting)} onClose={() => setDeleting(null)} description="Its schedules are deleted too. The servers are not affected." />}
    </Section>
  );
}

function EditGroup({ group, onClose }: { group: Group | null; onClose: () => void }) {
  const instances = useQuery(queries.instances());
  const [name, setName] = useState(group?.name ?? "");
  const [ids, setIds] = useState<string[]>(group?.instance_ids ?? []);
  const save = useAction(() => {
    const body = { name: name.trim(), instance_ids: ids };
    return group ? call(api.PUT("/groups/{id}", { params: { path: { id: group.id } }, body })) : call(api.POST("/groups", { body }));
  }, { quiet: true, changes: [["groups"]], done: "Group saved", onSuccess: onClose });
  const { guard, notice } = useMissing(!name.trim() ? "Give the group a name." : ids.length === 0 ? "Add at least one server." : null);
  if (!instances.data) return null;
  const label = (id: string) => instances.data.find((i) => i.id === id)?.name ?? "Unknown server";
  const free = instances.data.filter((i) => !ids.includes(i.id));
  return (
    <Dialog title={group ? `Edit ${group.name}` : "New group"} onClose={onClose}>
      <Form onSubmit={guard(() => save.mutate())}>
        <TextField label="Name" value={name} onChange={setName} maxLength={64} required />
        {ids.length > 0 && <Stack gap="tight"><Text strong>Restart order</Text><OrderedEditor label="Restart order" items={ids} itemKey={(id) => id} itemName={label} onChange={setIds}>{(id, i) => <Text>{`${i + 1}. ${label(id)}`}</Text>}</OrderedEditor></Stack>}
        {free.length > 0 && <SelectField label="Add a server" value="" placeholder="Choose a server or proxy" options={free.map((i) => ({ value: i.id, label: i.kind === "proxy" ? `${i.name} (proxy)` : i.name }))} onChange={(id) => setIds([...ids, id])} />}
        <Text tone="muted" size="small">Put a proxy last, so that players are only disconnected from it once.</Text>
        {save.error && <Notice tone="bad">{messageOf(save.error)}</Notice>}
        {notice}
        <FormActions><Button onClick={onClose}>Cancel</Button><Button submit kind="primary" busy={save.isPending}>Save</Button></FormActions>
      </Form>
    </Dialog>
  );
}

function RestartGroup({ group, onClose }: { group: Group; onClose: () => void }) {
  const navigate = useNavigate();
  const instances = useQuery(queries.instances());
  const [seconds, setSeconds] = useState<number | null>(30);
  const [message, setMessage] = useState("");
  const members = group.instance_ids.flatMap((id) => instances.data?.find((i) => i.id === id) ?? []);
  const run = useAction(() => call(api.POST("/groups/{id}/restart", { params: { path: { id: group.id } }, body: { warning_seconds: seconds ?? 0, ...(message ? { message } : {}) } })), {
    quiet: true, changes: [["instances"], ["jobs"]], onSuccess: (batch) => void navigate(`/activity/batches/${batch.id}`),
  });
  return (
    <ConfirmDialog title={`Restart ${group.name}?`} action="Restart group" busy={run.isPending} error={messageOf(run.error)} onConfirm={() => run.mutate()} onClose={onClose} description="One after another. If one does not come back, the rest are left alone.">
      <List ordered items={members.map((i) => `${i.name}, ${i.players?.online ? `${count(i.players.online, "player")} online` : "nobody online"}`)} />
      <WarningFields seconds={seconds} onSeconds={setSeconds} message={message} onMessage={setMessage} />
    </ConfirmDialog>
  );
}

const actions: Record<Schema["ScheduleAction"], string> = { restart: "Restart", start: "Start", stop: "Stop", backup: "Back up", command: "Send a command" };
const warns = (a: Schema["ScheduleAction"]) => a === "restart" || a === "stop";

const toWrite = (s: Schedule): Schema["ScheduleWrite"] => ({ name: s.name, action: s.action, command: s.command, keep: s.keep, storage_id: s.storage_id, keep_on_host: s.keep_on_host, target: s.target, cron: s.cron, timezone: s.timezone, warning_seconds: s.warning_seconds, enabled: s.enabled });

/** Groups, for those who see all servers. */
const useGroups = () => useQuery({ ...queries.groups(), enabled: useMay("viewer") });

function Schedules() {
  const schedules = useQuery(queries.schedules());
  const groups = useGroups();
  const instances = useQuery(queries.instances());
  const storages = useStorages();
  const mayOn = useMayOn();
  const everything = useMay("viewer");
  const anywhere = useMayAnywhere("operator");
  // Nobody can save a command without being an admin there, but operators can delete it.
  const mine = (s: Schedule) => mayOn(s.action === "command" ? "admin" : "operator", s.target.type === "instance" ? s.target.id : null);
  const removable = (s: Schedule) => mayOn("operator", s.target.type === "instance" ? s.target.id : null);
  const [editing, setEditing] = useState<Schedule | "new" | null>(null);
  const storage = (s: Schedule) => storages.find((x) => x.id === s.storage_id)?.name ?? "cloud storage";
  const [runs, setRuns] = useState<Schedule | null>(null);
  const [deleting, setDeleting] = useState<Schedule | null>(null);
  const changes = [["schedules"]];
  const at = (s: Schedule) => ({ params: { path: { id: s.id } } });
  const toggle = useAction((s: Schedule) => call(api.PUT("/schedules/{id}", { ...at(s), body: { ...toWrite(s), enabled: !s.enabled } })), { changes });
  const remove = useAction((s: Schedule) => call(api.DELETE("/schedules/{id}", at(s))), { quiet: true, changes, done: "Schedule deleted", onSuccess: () => setDeleting(null) });
  const target = (s: Schedule) => (s.target.type === "group" ? groups.data : instances.data)?.find((x) => x.id === s.target.id)?.name ?? "";
  const add = anywhere && <Button icon="add" onClick={() => setEditing("new")}>New schedule</Button>;
  return (
    <Section title={everything ? "Schedules" : "For your servers"} flush actions={schedules.data?.length ? add : undefined}>
      <QueryView query={schedules}>
        {(list) => (
          <DataTable label="Schedules" rows={list} rowKey={(s) => s.id} empty={<EmptyState title="No schedules yet" actions={add}>Restart a server or group at a quiet time, back it up every night, or let it run only in the evening. Waiting changes apply at a restart too.</EmptyState>} columns={[
            { header: "Name", cell: (s) => <Stack gap="none"><Text strong>{s.name}</Text><Text tone="muted" size="small">{s.target.type === "group" ? `Group ${target(s)}` : target(s)}</Text></Stack> },
            { header: "When", cell: (s) => <Stack gap="none"><Text>{sayRhythm(s.cron)}</Text><Text tone="muted" size="small">{s.timezone}</Text></Stack> },
            {
              header: "What", cell: (s) => s.action === "backup"
                ? <Stack gap="none"><Text>Back up</Text><Text tone="muted" size="small">{`Keeps ${s.keep}`}{s.storage_id && (s.keep_on_host ? `, also in ${storage(s)}` : ` in ${storage(s)}`)}</Text></Stack>
                : <Stack gap="none"><Text>{actions[s.action]}</Text>{warns(s.action) && <Text tone="muted" size="small">{s.warning_seconds ? `Warns ${duration(s.warning_seconds)} before` : "No warning"}</Text>}{s.command && <Text tone="muted" size="small" mono>{s.command}</Text>}</Stack>,
            },
            { header: "Next run", cell: (s) => s.enabled ? <Time value={s.next_run_at} /> : <Text tone="muted">Paused</Text> },
            { header: "On", cell: (s) => mine(s) ? <SwitchField hideLabel label={`${s.name} is on`} checked={s.enabled} disabled={toggle.isPending} onChange={() => toggle.mutate(s)} /> : <Status tone={s.enabled ? "good" : "idle"}>{s.enabled ? "On" : "Off"}</Status> },
            {
              header: "Actions", actions: true,
              cell: (s) => (
                <>
                  <IconButton icon="activity" label={`Past runs of ${s.name}`} onClick={() => setRuns(s)} />
                  {mine(s) && <IconButton icon="edit" label={`Edit ${s.name}`} onClick={() => setEditing(s)} />}
                  {removable(s) && <IconButton icon="remove" label={`Delete ${s.name}`} onClick={() => setDeleting(s)} />}
                </>
              ),
            },
          ]} />
        )}
      </QueryView>
      {editing && <EditSchedule schedule={editing === "new" ? null : editing} onClose={() => setEditing(null)} />}
      {runs && <Runs schedule={runs} onClose={() => setRuns(null)} />}
      {deleting && <ConfirmDialog title={`Delete ${deleting.name}?`} danger action="Delete schedule" busy={remove.isPending} error={messageOf(remove.error)} onConfirm={() => remove.mutate(deleting)} onClose={() => setDeleting(null)} description={deleting.action === "backup" ? "The backups that it made stay until you delete them." : undefined} />}
    </Section>
  );
}

const here = Intl.DateTimeFormat().resolvedOptions().timeZone;
const zones = [...new Set(["UTC", here, ...Intl.supportedValuesOf("timeZone")])].sort();

function EditSchedule({ schedule, onClose }: { schedule: Schedule | null; onClose: () => void }) {
  const groups = useGroups();
  const mayOn = useMayOn();
  const all = mayOn("operator");
  const instances = useQuery(queries.instances());
  const [name, setName] = useState(schedule?.name ?? "");
  const [action, setAction] = useState<Schema["ScheduleAction"]>(schedule?.action ?? "restart");
  const [command, setCommand] = useState(schedule?.command ?? "");
  const admin = useMay("admin");
  const commands = useMayAnywhere("admin");
  const [keep, setKeep] = useState<number | null>(schedule?.keep ?? 7);
  const [to, setTo] = useState({ storage_id: schedule?.storage_id ?? null, keep_on_host: schedule?.keep_on_host ?? true });
  const [target, setTarget] = useState(schedule ? `${schedule.target.type} ${schedule.target.id}` : "");
  const [rhythm, setRhythm] = useState<Rhythm>(schedule ? fromCron(schedule.cron) : { kind: "daily", time: "04:00" });
  const [zone, setZone] = useState(schedule?.timezone ?? here);
  const [minutes, setMinutes] = useState(String(schedule?.warning_seconds ?? 300));
  const save = useAction(() => {
    const [type, id] = target.split(" ") as ["group" | "instance", string];
    const body = { name: name.trim(), action, command: action === "command" ? command.trim() : null, keep: action === "backup" ? keep : null, ...(action === "backup" ? to : {}), target: { type, id }, cron: toCron(rhythm), timezone: zone, warning_seconds: Number(minutes), enabled: schedule?.enabled ?? true };
    return schedule ? call(api.PUT("/schedules/{id}", { params: { path: { id: schedule.id } }, body })) : call(api.POST("/schedules", { body }));
  }, { quiet: true, changes: [["schedules"]], done: "Schedule saved", onSuccess: onClose });
  const { guard, notice } = useMissing(!name.trim() ? "Give the schedule a name." : rhythm.kind === "weekly" && rhythm.days.length === 0 ? "Choose at least one day." : null);
  const time = rhythm.kind === "custom" ? "04:00" : rhythm.time;
  const warnings = [...new Set([0, 30, 60, 300, 600, 900, 1800, Number(minutes)])].sort((a, b) => a - b);
  function pick(kind: Rhythm["kind"]) {
    setRhythm(kind === "daily" ? { kind, time } : kind === "weekly" ? { kind, time, days: [1] } : { kind, cron: toCron(rhythm) });
  }
  return (
    <Dialog title={schedule ? `Edit ${schedule.name}` : "New schedule"} onClose={onClose}>
      <Form onSubmit={guard(() => save.mutate())}>
        <TextField label="Name" value={name} onChange={setName} maxLength={64} required />
        <ChoiceField inline label="What to do" value={action} onChange={setAction} options={(Object.keys(actions) as Schema["ScheduleAction"][]).filter((a) => a !== "command" || commands).map((a) => ({ value: a, label: actions[a] }))} />
        {action === "command" && <TextField label="Command" value={command} onChange={setCommand} maxLength={1000} hint="Such as say Good night. In a group, it goes to the servers that are running" mono required />}
        <SelectField label={all ? "Server or group" : "Server"} value={target} onChange={setTarget} placeholder={all ? "Choose a server or group" : "Choose a server"} required options={[
          ...(all && (action !== "command" || admin) ? groups.data ?? [] : []).map((g) => ({ value: `group ${g.id}`, label: `Group: ${g.name}` })),
          ...(instances.data ?? []).filter((i) => mayOn(action === "command" ? "admin" : "operator", i.id) && (action !== "command" || i.kind === "server")).map((i) => ({ value: `instance ${i.id}`, label: i.name })),
        ]} />
        <FieldRow>
          <SelectField label="How often" value={rhythm.kind} onChange={pick} options={[{ value: "daily", label: "Every day" }, { value: "weekly", label: "On certain days" }, { value: "custom", label: "Cron expression" }]} />
          {rhythm.kind === "custom"
            ? <TextField label="Cron expression" value={rhythm.cron} onChange={(cron) => setRhythm({ kind: "custom", cron })} hint="Minute, hour, day, month, weekday" mono required />
            : <TextField label="Time" type="time" value={rhythm.time} onChange={(t) => setRhythm({ ...rhythm, time: t })} required />}
        </FieldRow>
        {rhythm.kind === "weekly" && <Row>{dayNames.map((d, i) => <CheckboxField key={d} label={d} checked={rhythm.days.includes(i)} onChange={(on) => setRhythm({ ...rhythm, days: on ? [...rhythm.days, i] : rhythm.days.filter((x) => x !== i) })} />)}</Row>}
        <FieldRow>
          <SelectField label="Time zone" value={zone} onChange={setZone} options={zones.map((z) => ({ value: z, label: z.replaceAll("_", " ") }))} />
          {action === "backup" ? <NumberField label="Backups to keep" value={keep} onChange={setKeep} min={1} max={100} hint="Of each server. The oldest goes once a new one is made" required /> : warns(action) && <SelectField label="Warn players for" value={minutes} onChange={setMinutes} options={warnings.map((s) => ({ value: String(s), label: s === 0 ? "No warning" : duration(s) }))} hint="The countdown starts at the set time" />}
        </FieldRow>
        {action === "backup" && <CopyFields value={to} onChange={setTo} />}
        {save.error && <Notice tone="bad">{messageOf(save.error)}</Notice>}
        {notice}
        <FormActions><Button onClick={onClose}>Cancel</Button><Button submit kind="primary" busy={save.isPending}>Save</Button></FormActions>
      </Form>
    </Dialog>
  );
}

const reasons: Record<string, string> = { instance_busy: "Something else was running", host_offline: "The host was offline", wrong_state: "Nothing to do", missed: "The control plane was down at that time" };

function Runs({ schedule, onClose }: { schedule: Schedule; onClose: () => void }) {
  const navigate = useNavigate();
  const query = useQuery({ queryKey: ["schedules", schedule.id, "runs"], queryFn: () => call(api.GET("/schedules/{id}/runs", { params: { path: { id: schedule.id } } })) });
  if (query.isPending) return <Dialog title={`Past runs of ${schedule.name}`} onClose={onClose}><Loading /></Dialog>;
  return (
    <Dialog title={`Past runs of ${schedule.name}`} description={`Last changed by ${schedule.updated_by ?? "a deleted account"}.`} onClose={onClose}>
      <QueryView query={query}>
        {({ items }) => (
          <DataTable label="Past runs" rows={items} rowKey={(r) => r.due_at} empty={<EmptyState title="It has not run yet" />} columns={[
            { header: "Due", cell: (r) => <Time value={r.due_at} exact /> },
            { header: "Result", cell: (r) => <Stack gap="none">{r.outcome === "started" ? <Status tone="good">{schedule.action === "command" && !r.job_id && !r.batch_id ? "Sent" : "Started"}</Status> : <Status tone={r.outcome === "failed" ? "bad" : "warn"}>{r.outcome === "failed" ? "Failed" : "Skipped"}</Status>}{(r.message ?? r.reason) && <Text tone="muted" size="small">{r.message ?? reasons[r.reason!] ?? r.reason}</Text>}</Stack> },
            { header: "Actions", actions: true, cell: (r) => (r.batch_id ?? r.job_id) && <Button small onClick={() => void navigate(r.batch_id ? `/activity/batches/${r.batch_id}` : `/activity/jobs/${r.job_id}`)}>Details</Button> },
          ]} />
        )}
      </QueryView>
    </Dialog>
  );
}
