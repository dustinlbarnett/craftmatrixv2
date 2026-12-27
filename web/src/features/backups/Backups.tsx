import { useQuery } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { useNavigate } from "react-router";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, CheckboxField, ConfirmDialog, DataTable, IconButton, LinkButton, Notice, SelectField, Stack, Status, Text, TextField, Time } from "@/components";
import { bytes, when } from "@/lib/format";
import { worldFit } from "@/lib/version";
import { QueryView } from "../QueryView";
import { WarningFields, whoIsOn } from "../servers/ServerActions";
import { software } from "../words";
import { restoreTargets } from "./targets";

type Backup = Schema["Backup"];
type Instance = Schema["Instance"];

const reasons: Record<Backup["origin"], string> = { manual: "By hand", scheduled: "On schedule", before_restore: "Before a restore" };

/** The backups that `show` picks, with everything that can be done with them. */
export function BackupTable({ show, named, empty }: { show: (b: Backup) => boolean; named?: boolean; empty: ReactNode }) {
  const backups = useQuery(queries.backups());
  const hosts = useQuery(queries.hosts());
  const admin = useMay("admin");
  const [restoring, setRestoring] = useState<Backup | null>(null);
  const [deleting, setDeleting] = useState<Backup | null>(null);
  const online = (b: Backup) => hosts.data?.find((h) => h.id === b.host_id)?.status === "online";
  const about = (b: Backup) => `the backup of ${b.name} from ${when(b.created_at)}`;
  return (
    <>
      <QueryView query={backups}>
        {(all) => (
          <DataTable label="Backups" rows={all.filter(show)} rowKey={(b) => b.id} empty={empty} columns={[
            { header: "Made", cell: (b) => <Stack gap="none"><Time value={b.created_at} exact /><Text tone="muted" size="small">{`${reasons[b.origin]}, ${b.created_by}`}</Text></Stack> },
            ...(named ? [{ header: "Server", cell: (b: Backup) => <Text strong>{b.name}</Text> }] : []),
            { header: "Note", cell: (b) => b.note ?? (b.delete_after ? <Text tone="muted">Deleted <Time value={b.delete_after} /></Text> : "-") },
            { header: "Version", cell: software },
            { header: "Size", numeric: true, cell: (b) => (b.size_bytes === null ? "-" : bytes(b.size_bytes)) },
            {
              header: "Actions", actions: true,
              cell: (b) => {
                if (b.state === "creating") return <Status tone="busy">Being made</Status>;
                if (b.state === "deleting") return <Status tone="idle">Being deleted</Status>;
                return admin && (
                  <>
                    <Button small icon="undo" disabled={!online(b)} onClick={() => setRestoring(b)} label={`Restore ${about(b)}`}>Restore</Button>
                    {" "}
                    {online(b) && <LinkButton small download icon="download" to={`/api/v1/backups/${b.id}/download`}>Download</LinkButton>}
                    <IconButton icon="remove" label={`Delete ${about(b)}`} onClick={() => setDeleting(b)} />
                  </>
                );
              },
            },
          ]} />
        )}
      </QueryView>
      {restoring && <RestoreDialog backup={restoring} onClose={() => setRestoring(null)} />}
      {deleting && <DeleteDialog backup={deleting} onClose={() => setDeleting(null)} />}
    </>
  );
}

export function BackupDialog({ instance: i, onClose }: { instance: Instance; onClose: () => void }) {
  const [note, setNote] = useState("");
  const run = useAction(() => call(api.POST("/instances/{id}/backups", { params: { path: { id: i.id } }, body: note.trim() ? { note: note.trim() } : {} })), {
    quiet: true, changes: [["backups"], ["instances"], ["instance", i.id], ["jobs"]], done: `Backing up ${i.name}`, onSuccess: onClose,
  });
  return (
    <ConfirmDialog title={`Back up ${i.name}?`} action="Back up" busy={run.isPending} error={messageOf(run.error)} onConfirm={() => run.mutate()} onClose={onClose}
      description={i.kind === "server" ? "Copies the world, plugins and all other files. Players can go on playing." : "Copies the plugins and all other files. Players stay connected."}>
      <TextField label="Note" value={note} onChange={setNote} maxLength={200} hint="Helps you find it later, such as: Before the update" optional />
    </ConfirmDialog>
  );
}

function RestoreDialog({ backup: b, onClose }: { backup: Backup; onClose: () => void }) {
  const instances = useQuery(queries.instances());
  const navigate = useNavigate();
  const targets = restoreTargets(b, instances.data ?? []);
  const [picked, setPicked] = useState<string | null>(null);
  const [first, setFirst] = useState(true);
  const [upgrade, setUpgrade] = useState(false);
  const [seconds, setSeconds] = useState<number | null>(30);
  const [message, setMessage] = useState("");
  const target = targets.find((i) => i.id === (picked ?? b.instance_id));
  const fit = worldFit(b.minecraft_version, target?.minecraft_version);
  const run = useAction((into: Instance) => call(api.POST("/backups/{id}/restore", {
    params: { path: { id: b.id } },
    body: { instance_id: into.id, confirm_name: into.name, backup_first: first, accept_world_upgrade: upgrade, warning_seconds: seconds ?? 0, ...(message ? { message } : {}) },
  })), { quiet: true, changes: [["backups"], ["instances"], ["jobs"]], onSuccess: (batch) => void navigate(`/activity/batches/${batch.id}`) });
  const stopped = target?.state === "stopped";
  return (
    <ConfirmDialog title="Restore this backup?" danger action="Replace the files" typeName={target?.name} busy={run.isPending} error={messageOf(run.error)} onClose={onClose}
      disabled={!target || fit === "downgrade" || (fit === "upgrade" && !upgrade)} onConfirm={() => target && run.mutate(target)}
      description={`The backup of ${b.name} from ${when(b.created_at)} replaces all files of the server you choose.`}>
      {instances.data && targets.length === 0
        ? <Notice tone="warn" title="Nowhere to restore it">It fits a server on the same host with the same software. Deploy one first, or download the backup and import it.</Notice>
        : <SelectField label="Restore to" value={target?.id ?? ""} placeholder="Choose a server" onChange={setPicked} required options={targets.map((i) => ({ value: i.id, label: `${i.name}, ${software(i)}` }))} />}
      {target && (
        <>
          <Notice tone="warn" title="What is there now is replaced">
            {`Everything since the backup is gone, and so are plugin and file changes that wait for a restart. Settings, ports and the list behind a proxy stay. ${stopped ? "The server stays stopped." : whoIsOn(target, "restarts")}`}
          </Notice>
          {fit === "downgrade" && <Notice tone="bad" title={`It was made with Minecraft ${b.minecraft_version}`}>{target.name} runs an older version, which cannot open this world.</Notice>}
          {fit === "upgrade" && <CheckboxField label={`Upgrade the world to Minecraft ${target.minecraft_version}`} hint={`It was made with ${b.minecraft_version}. The upgrade cannot be undone.`} checked={upgrade} onChange={setUpgrade} />}
          <CheckboxField label={`Back up ${target.name} first`} hint="Kept for 7 days" checked={first} onChange={setFirst} />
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
      description={`The backup of ${b.name} from ${when(b.created_at)} cannot be brought back. The server is not affected.`} />
  );
}

/** Said wherever backups are listed. */
export function SameDisk() {
  return <Notice title="Backups stay on the server's host">If that disk breaks, they are gone with it. Download the ones that matter, and keep them somewhere else.</Notice>;
}
