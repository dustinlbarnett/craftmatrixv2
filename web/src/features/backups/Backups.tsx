import { useQuery } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { useNavigate } from "react-router";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { useMayOn } from "@/app/session";
import { Button, CheckboxField, ConfirmDialog, DataTable, IconButton, LinkButton, Notice, SelectField, Stack, Status, Text, TextField, TextLink, Time } from "@/components";
import { bytes, when } from "@/lib/format";
import { worldFit } from "@/lib/version";
import { QueryView } from "../QueryView";
import { WarningFields, whoIsOn } from "../servers/ServerActions";
import { software } from "../words";
import { canCopy, CopyDialog, CopyFields, nowhere, Place, useStorages } from "./Copies";
import { hasCopy, inside, mustFetch, restoreTargets } from "./targets";

type Backup = Schema["Backup"];
type Instance = Schema["Instance"];

const reasons: Record<Backup["origin"], string> = { manual: "By hand", scheduled: "On schedule", before_restore: "Before a restore", before_version_change: "Before a version change", before_world_change: "Before a new world" };

/** The backups that `show` picks, with everything that can be done with them. */
export function BackupTable({ show, named, empty }: { show: (b: Backup) => boolean; named?: boolean; empty: ReactNode }) {
  const backups = useQuery(queries.backups());
  const hosts = useQuery(queries.hosts());
  const instances = useQuery(queries.instances());
  const mayOn = useMayOn();
  const [restoring, setRestoring] = useState<Backup | null>(null);
  const [deleting, setDeleting] = useState<Backup | null>(null);
  const [copying, setCopying] = useState<Backup | null>(null);
  const storages = useStorages();
  const host = (b: Backup) => hosts.data?.find((h) => h.id === b.host_id);
  const reachable = (b: Backup) => hasCopy(b) || host(b)?.status === "online";
  const exists = (b: Backup) => instances.data?.some((i) => i.id === b.instance_id && i.state !== "removed");
  const about = (b: Backup) => `the backup of ${b.name} from ${when(b.created_at)}`;
  return (
    <>
      <QueryView query={backups}>
        {(all) => (
          <DataTable label="Backups" rows={all.filter(show)} rowKey={(b) => b.id} empty={empty} columns={[
            { header: "Made", cell: (b) => <Stack gap="none"><Time value={b.created_at} exact /><Text tone="muted" size="small">{`${reasons[b.origin]}, ${b.created_by}`}</Text>{b.note && <Text>{b.note}</Text>}{b.delete_after && <Text tone="muted" size="small">Deleted <Time value={b.delete_after} /></Text>}</Stack> },
            ...(named ? [{ header: "Server", cell: (b: Backup) => <Text strong>{b.name}</Text> }] : []),
            { header: "Files", cell: (b) => <Stack gap="none"><Text>{software(b)}</Text>{b.size_bytes !== null && <Text tone="muted" size="small">{bytes(b.size_bytes)}</Text>}</Stack> },
            { header: "Kept on", cell: (b) => <Place backup={b} host={host(b)?.name ?? "a removed host"} /> },
            {
              header: "Actions", actions: true,
              cell: (b) => {
                if (b.state === "creating") return <Status tone="busy">Being made</Status>;
                if (b.state === "deleting") return <Status tone="idle">Being deleted</Status>;
                return mayOn("admin", b.instance_id) && (
                  <>
                    <Button small icon="undo" disabled={!reachable(b)} onClick={() => setRestoring(b)} label={`Restore ${about(b)}`}>Restore</Button>
                    {" "}
                    {exists(b) && <LinkButton small icon="folder" to={`/servers/${b.instance_id}/backups${inside(b.id)}`} label={`Look inside ${about(b)}`}>Look inside</LinkButton>}
                    {" "}
                    {reachable(b) && <LinkButton small download icon="download" to={`/api/v1/backups/${b.id}/download`}>Download</LinkButton>}
                    {storages.length > 0 && canCopy(b) && <IconButton icon="cloud" label={`Copy ${about(b)} to cloud storage`} onClick={() => setCopying(b)} />}
                    <IconButton icon="remove" label={`Delete ${about(b)}`} onClick={() => setDeleting(b)} />
                  </>
                );
              },
            },
          ]} />
        )}
      </QueryView>
      {restoring && <RestoreDialog backup={restoring} onClose={() => setRestoring(null)} />}
      {copying && <CopyDialog backup={copying} onClose={() => setCopying(null)} />}
      {deleting && <DeleteDialog backup={deleting} onClose={() => setDeleting(null)} />}
    </>
  );
}

export function BackupDialog({ instance: i, onClose }: { instance: Instance; onClose: () => void }) {
  const [note, setNote] = useState("");
  const [to, setTo] = useState(nowhere);
  const run = useAction(() => call(api.POST("/instances/{id}/backups", { params: { path: { id: i.id } }, body: { ...to, ...(note.trim() ? { note: note.trim() } : {}) } })), {
    quiet: true, changes: [["backups"], ["instances"], ["instance", i.id], ["jobs"]], done: `Backing up ${i.name}`, onSuccess: onClose,
  });
  return (
    <ConfirmDialog title={`Back up ${i.name}?`} action="Back up" busy={run.isPending} error={messageOf(run.error)} onConfirm={() => run.mutate()} onClose={onClose}
      description={i.kind === "server" ? `Copies the world, ${i.software === "bedrock" ? "add-ons" : "plugins"} and all other files. Players can go on playing.` : "Copies the plugins and all other files. Players stay connected."}>
      <TextField label="Note" value={note} onChange={setNote} maxLength={200} hint="Helps you find it later, such as: Before the update" optional />
      <CopyFields value={to} onChange={setTo} />
    </ConfirmDialog>
  );
}

function RestoreDialog({ backup: b, onClose }: { backup: Backup; onClose: () => void }) {
  const instances = useQuery(queries.instances());
  const navigate = useNavigate();
  const mayOn = useMayOn();
  const targets = restoreTargets(b, (instances.data ?? []).filter((i) => mayOn("admin", i.id)));
  const [picked, setPicked] = useState<string | null>(null);
  const [first, setFirst] = useState(true);
  const [upgrade, setUpgrade] = useState(false);
  const [back, setBack] = useState(false);
  const [seconds, setSeconds] = useState<number | null>(30);
  const [message, setMessage] = useState("");
  const target = targets.find((i) => i.id === (picked ?? b.instance_id));
  const fit = worldFit(b.minecraft_version, target?.minecraft_version);
  const other = fit === "upgrade" || fit === "downgrade";
  const change = other && back; // of the server's version, to that of the backup
  const run = useAction((into: Instance) => call(api.POST("/backups/{id}/restore", {
    params: { path: { id: b.id } },
    body: { instance_id: into.id, confirm_name: into.name, backup_first: first, accept_world_upgrade: upgrade, use_backup_version: change, warning_seconds: seconds ?? 0, ...(message ? { message } : {}) },
  })), { quiet: true, changes: [["backups"], ["instances"], ["jobs"]], onSuccess: (batch) => void navigate(`/activity/batches/${batch.id}`) });
  const stopped = target?.state === "stopped";
  return (
    <ConfirmDialog title="Restore this backup?" danger action="Replace the files" typeName={target?.name} busy={run.isPending} error={messageOf(run.error)} onClose={onClose}
      missing={!target ? "There is no server to restore it to." : fit === "downgrade" && !change ? `Also change ${target.name} to Minecraft ${b.minecraft_version}, or choose a newer server.` : null} onConfirm={() => target && run.mutate(target)}
      description={`The backup of ${b.name} from ${when(b.created_at)} replaces all files of the server you choose.`}>
      {instances.data && targets.length === 0
        ? <Notice tone="warn" title="Nowhere to restore it">It fits any server with the same software. Deploy one first, or download the backup and import it.</Notice>
        : <SelectField label="Restore to" value={target?.id ?? ""} placeholder="Choose a server" onChange={setPicked} required options={targets.map((i) => ({ value: i.id, label: `${i.name}, ${software(i)}` }))} />}
      {target && (
        <>
          {target.id === b.instance_id && <Text tone="muted" size="small">Only need one file, or what one player had? <TextLink to={`/servers/${b.instance_id}/backups${inside(b.id)}`}>Look inside the backup</TextLink>, and everything else stays.</Text>}
          <Notice tone="warn" title="What is there now is replaced">
            {`Everything since the backup is gone, and so are plugin and file changes that wait for a restart. Settings, ports and the list behind a proxy stay. ${stopped ? (change ? "The server runs afterwards." : "The server stays stopped.") : whoIsOn(target, "restarts")}`}
          </Notice>
          {mustFetch(b, target) && b.size_bytes !== null && <Text tone="muted" size="small">{`Its host first downloads ${bytes(b.size_bytes)} from ${hasCopy(b) ? b.copy!.storage_name : "the host that has it"}. ${target.name} stays as it is until that is done.`}</Text>}
          {fit === "downgrade" && <Notice tone="warn" title={`It was made with Minecraft ${b.minecraft_version}`}>{`${target.name} runs ${target.minecraft_version}, which is older and cannot open this world.`}</Notice>}
          {other && <CheckboxField label={`Also change ${target.name} to Minecraft ${b.minecraft_version}`} hint={`It runs ${target.minecraft_version} now. If ${b.minecraft_version} does not start, everything goes back.`} checked={back} onChange={setBack} />}
          {fit === "upgrade" && !change && <CheckboxField label={`Upgrade the world to Minecraft ${target.minecraft_version}`} hint={`It was made with ${b.minecraft_version}. The upgrade cannot be undone.`} checked={upgrade} onChange={setUpgrade} required />}
          <CheckboxField label={`Back up ${target.name} first`} hint={change ? "Always done with a change of the version. Kept for 7 days" : "Kept for 7 days"} checked={first || change} disabled={change} onChange={setFirst} />
          {target.kind === "server" && !stopped && <WarningFields seconds={seconds} onSeconds={setSeconds} message={message} onMessage={setMessage} />}
        </>
      )}
    </ConfirmDialog>
  );
}

function DeleteDialog({ backup: b, onClose }: { backup: Backup; onClose: () => void }) {
  const run = useAction(() => call(api.DELETE("/backups/{id}", { params: { path: { id: b.id } } })), { quiet: true, changes: [["backups"]], done: "Backup deleted", onSuccess: onClose });
  return (
    <ConfirmDialog title="Delete this backup?" danger action="Delete for good" busy={run.isPending} error={messageOf(run.error)} onConfirm={() => run.mutate()} onClose={onClose}
      description={`The backup of ${b.name} from ${when(b.created_at)} cannot be brought back${hasCopy(b) ? `, and its copy in ${b.copy!.storage_name} goes too` : ""}. The server is not affected.`} />
  );
}
