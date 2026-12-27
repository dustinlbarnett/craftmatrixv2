import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { CheckboxField, ConfirmDialog, Notice, SelectField, Stack, Status, Text, TextLink, Time } from "@/components";
import { count, when } from "@/lib/format";
import { hasCopy } from "./targets";

type Backup = Schema["Backup"];
/** Where a backup goes besides its host. */
export type CopyTo = { storage_id: string | null; keep_on_host: boolean };
export const nowhere: CopyTo = { storage_id: null, keep_on_host: true };

/** The storages, for those who may see them. */
export function useStorages() {
  return useQuery({ ...queries.backupStorage(), enabled: useMay("operator") }).data ?? [];
}

/** Asks for a storage, once there is one. */
export function CopyFields({ value, onChange, required }: { value: CopyTo; onChange: (value: CopyTo) => void; required?: boolean }) {
  const storages = useStorages();
  if (storages.length === 0) return null;
  return (
    <>
      <SelectField label="Copy to cloud storage" value={value.storage_id ?? ""} required={required} onChange={(id) => onChange({ ...value, storage_id: id || null })}
        options={[...(required ? [] : [{ value: "", label: "No copy" }]), ...storages.map((s) => ({ value: s.id, label: s.name }))]} />
      {value.storage_id && <CheckboxField label="Keep it on the host too" hint="Restoring from the host is faster. Without this, the host's file goes once the copy is there" checked={value.keep_on_host} onChange={(keep_on_host) => onChange({ ...value, keep_on_host })} />}
    </>
  );
}

/** Where a backup is, and how far its copy got. */
export function Place({ backup: b, host }: { backup: Backup; host: string }) {
  const c = b.copy;
  const names = [b.on_host && host, hasCopy(b) && c!.storage_name].filter(Boolean).join(" and ");
  if (!c || c.state === "ready") return names || "-";
  return (
    <Stack gap="none">
      <Text>{names}</Text>
      {c.state === "failed" || c.error
        ? <Status tone={c.state === "failed" ? "bad" : "warn"}>Copy failed</Status>
        : <Status tone="busy">{c.state === "waiting" ? `Waits for ${c.storage_name}` : `Copying to ${c.storage_name}`}</Status>}
      {c.error && <Text tone="muted" size="small">{c.error}{c.retry_at && <>. Tries again <Time value={c.retry_at} /></>}</Text>}
    </Stack>
  );
}

/** Whether a person can start a copy, or a new try. */
export const canCopy = (b: Backup) => b.state === "ready" && b.on_host && (!b.copy || b.copy.state === "failed" || b.copy.state === "waiting" && b.copy.error !== null);

export function CopyDialog({ backup: b, onClose }: { backup: Backup; onClose: () => void }) {
  const storages = useStorages();
  const [to, setTo] = useState<CopyTo>({ storage_id: b.copy?.storage_id ?? storages[0]?.id ?? null, keep_on_host: b.copy ? b.keep_on_host : true });
  const run = useAction(() => call(api.POST("/backups/{id}/copy", { params: { path: { id: b.id } }, body: { storage_id: to.storage_id!, keep_on_host: to.keep_on_host } })), {
    quiet: true, changes: [["backups"], ["backup-storage"]], done: "The copy starts in a moment", onSuccess: onClose,
  });
  return (
    <ConfirmDialog title={b.copy ? "Try this copy again?" : "Copy this backup?"} action="Copy" busy={run.isPending} disabled={!to.storage_id} error={messageOf(run.error)} onConfirm={() => run.mutate()} onClose={onClose}
      description={`The backup of ${b.name} from ${when(b.created_at)} is sent straight from its host.`}>
      <CopyFields required value={to} onChange={setTo} />
    </ConfirmDialog>
  );
}

/** Said wherever backups are listed, as long as one of them is only on a host. */
export function OnlyOnHost({ show }: { show: (b: Backup) => boolean }) {
  const admin = useMay("admin");
  const storages = useStorages();
  const ready = useQuery(queries.backups()).data?.filter((b) => show(b) && b.state === "ready");
  if (!ready) return null;
  const alone = ready.filter((b) => !hasCopy(b)).length;
  if (alone === 0 && ready.length > 0) return null;
  return (
    <Notice title={alone < ready.length ? `${count(alone, "backup is", "backups are")} only on a host` : "Backups stay on the server's host"}>
      {"If that disk breaks, they are gone with it. "}
      {storages.length > 0 ? "Copy the ones that matter to your cloud storage. A schedule can do that by itself."
        : admin ? <><TextLink to="/settings">Add cloud storage</TextLink> to keep copies elsewhere, or download the ones that matter.</>
        : "An admin can add cloud storage, to keep copies elsewhere."}
    </Notice>
  );
}
