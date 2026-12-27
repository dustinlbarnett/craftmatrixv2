import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { Button, CheckboxField, ConfirmDialog, Dialog, EmptyState, EntryList, FieldRow, Form, FormActions, IconButton, Notice, NumberField, Row, Section, SelectField, Text, TextField, TextLink } from "@/components";
import { bytes, count } from "@/lib/format";
import { fromAddress, presets, providerName, providers, toAddress, type Address } from "../backups/providers";
import { QueryView } from "../QueryView";

type Storage = Schema["BackupStorage"];

export function BackupStorage() {
  const storages = useQuery(queries.backupStorage());
  const [editing, setEditing] = useState<Storage | "new" | null>(null);
  const [deleting, setDeleting] = useState<Storage | null>(null);
  const add = <Button icon="add" onClick={() => setEditing("new")}>Add storage</Button>;
  return (
    <Section title="Cloud storage for backups" description="A second place for backups, in case a host breaks. Choose it when you back up, or in a schedule." actions={storages.data?.length ? add : undefined}>
      <QueryView query={storages}>
        {(all) => all.length === 0
          ? <EmptyState title="No cloud storage yet" actions={add}>Works with Amazon S3, Backblaze B2, Cloudflare R2, and others that speak the S3 protocol.</EmptyState>
          : <EntryList label="Cloud storage" entries={all.map((s) => ({
            key: s.id, title: s.name, note: `${s.provider === "other" ? new URL(s.endpoint).host : providerName(s.provider)}, bucket ${s.bucket}, ${s.copies ? `${count(s.copies, "backup")}, ${bytes(s.copies_bytes)}` : "no backups yet"}`,
            end: <Row><IconButton icon="edit" label={`Edit ${s.name}`} onClick={() => setEditing(s)} /><IconButton icon="remove" label={`Remove ${s.name}`} onClick={() => setDeleting(s)} /></Row>,
          }))} />}
      </QueryView>
      {editing && <EditStorage storage={editing === "new" ? null : editing} onClose={() => setEditing(null)} />}
      {deleting && <RemoveStorage storage={deleting} onClose={() => setDeleting(null)} />}
    </Section>
  );
}

function EditStorage({ storage, onClose }: { storage: Storage | null; onClose: () => void }) {
  const [address, setAddress] = useState<Address>(storage ? fromAddress(storage) : { provider: "aws", place: "", endpoint: "", region: "" });
  const [name, setName] = useState(storage?.name ?? "");
  const [bucket, setBucket] = useState(storage?.bucket ?? "");
  const [prefix, setPrefix] = useState(storage?.prefix ?? "");
  const [key, setKey] = useState(storage?.access_key_id ?? "");
  const [secret, setSecret] = useState("");
  const [limit, setLimit] = useState<number | null>(storage?.upload_limit_mbit ?? null);
  const preset = address.provider === "other" ? null : presets[address.provider];
  const change = (more: Partial<Address>) => setAddress({ ...address, ...more });
  const save = useAction(() => {
    const body: Schema["BackupStorageWrite"] = {
      ...toAddress(address), name: name.trim(), bucket: bucket.trim(), prefix: prefix.trim().replace(/^\/+|\/+$/g, ""), access_key_id: key.trim(),
      upload_limit_mbit: limit, ...(secret.trim() ? { secret_access_key: secret.trim() } : {}),
    };
    return storage ? call(api.PUT("/backup-storage/{id}", { params: { path: { id: storage.id } }, body })) : call(api.POST("/backup-storage", { body }));
  }, { quiet: true, changes: [["backup-storage"], ["backups"]], done: "The bucket works, and is saved", onSuccess: onClose });
  return (
    <Dialog title={storage ? `Edit ${storage.name}` : "Add cloud storage"} onClose={onClose}
      description={<>Make a private bucket at the provider first, and a key that can only use that bucket. <TextLink to="/guide.html#cloud-storage-for-backups">How to do that</TextLink></>}>
      <Form onSubmit={() => save.mutate()}>
        <SelectField label="Provider" value={address.provider} onChange={(provider) => change({ provider, place: "" })} options={providers.map((p) => ({ value: p, label: providerName(p) }))} />
        {preset?.region && <TextField label="Region" value={address.place} onChange={(place) => change({ place })} hint={preset.region.hint ?? `Such as ${preset.region.example}`} mono required />}
        {preset && !preset.region && <TextField label="Account ID" value={address.place} onChange={(place) => change({ place })} hint="Shown on the R2 overview page" mono required />}
        {!preset && (
          <FieldRow>
            <TextField label="Endpoint" value={address.endpoint} onChange={(endpoint) => change({ endpoint })} placeholder="https://s3.example.com" hint="All your hosts must reach it" mono required />
            <TextField label="Region" value={address.region} onChange={(region) => change({ region })} placeholder="us-east-1" mono required />
          </FieldRow>
        )}
        {address.endpoint.trim().startsWith("http:") && !preset && <Notice tone="warn" title="This address is not encrypted">Others on the network can read your backups on their way. Use https unless it is a network of your own.</Notice>}
        <FieldRow>
          <TextField label="Bucket" value={bucket} onChange={setBucket} mono required />
          <TextField label="Folder" value={prefix} onChange={setPrefix} mono optional />
        </FieldRow>
        <FieldRow>
          <TextField label={preset?.key ?? "Access key ID"} value={key} onChange={setKey} mono required />
          <TextField label={preset?.secret ?? "Secret access key"} type="password" value={secret} onChange={setSecret} autoComplete="new-password" required={!storage} hint={storage ? "Leave empty to keep the saved one" : undefined} />
        </FieldRow>
        <FieldRow>
          <TextField label="Name" value={name} onChange={setName} maxLength={64} hint="How it is called here" required />
          <NumberField label="Upload limit" unit="Mbit/s" value={limit} onChange={setLimit} min={1} max={100000} hint="For each host, so that players do not notice" optional />
        </FieldRow>
        <Text tone="muted" size="small">A small test file is stored, read and deleted before anything is saved. The secret is stored encrypted, and never sent to a host. Backups hold passwords from settings files, so keep the bucket private.</Text>
        {save.error && <Notice tone="bad">{messageOf(save.error)}</Notice>}
        <FormActions><Button onClick={onClose}>Cancel</Button><Button submit kind="primary" busy={save.isPending}>Check and save</Button></FormActions>
      </Form>
    </Dialog>
  );
}

function RemoveStorage({ storage: s, onClose }: { storage: Storage; onClose: () => void }) {
  const [abandon, setAbandon] = useState(false);
  const only = useQuery(queries.backups()).data?.filter((b) => b.copy?.storage_id === s.id && !b.on_host).length ?? 0;
  const remove = useAction(() => call(api.DELETE("/backup-storage/{id}", { params: { path: { id: s.id }, query: { abandon_copies: abandon } } })), {
    quiet: true, changes: [["backup-storage"], ["backups"]], done: `${s.name} was removed`, onSuccess: onClose,
  });
  return (
    <ConfirmDialog title={`Remove ${s.name}?`} danger action="Remove storage" busy={remove.isPending} disabled={s.copies > 0 && !abandon} error={messageOf(remove.error)} onConfirm={() => remove.mutate()} onClose={onClose}
      description="The platform forgets the bucket and its key. Nothing in the bucket is deleted.">
      {s.copies > 0 && (
        <>
          <Notice tone="warn" title={`${count(s.copies, "backup has", "backups have")} a copy there`}>
            {only > 0 ? `${count(only, "backup is", "backups are")} nowhere else, and will leave the list here. ` : ""}You can still download the files from the bucket yourself.
          </Notice>
          <CheckboxField label="Leave these copies in the bucket" checked={abandon} onChange={setAbandon} />
        </>
      )}
    </ConfirmDialog>
  );
}
