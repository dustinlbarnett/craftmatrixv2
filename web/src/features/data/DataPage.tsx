import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, CheckboxField, ConfirmDialog, DataTable, EmptyState, LinkButton, Page, Section, Status, Text, TextLink, Time } from "@/components";
import { megabytes } from "@/lib/format";
import { BackupTable } from "../backups/Backups";
import { OnlyOnHost } from "../backups/Copies";
import { QueryView } from "../QueryView";

type Volume = Schema["Volume"];

export function DataPage() {
  const volumes = useQuery(queries.volumes());
  const hosts = useQuery(queries.hosts());
  const admin = useMay("admin");
  const [deleting, setDeleting] = useState<Volume | null>(null);
  const restore = useAction((v: Volume) => call(api.POST("/volumes/{id}/restore", { params: { path: { id: v.id } } })), { changes: [["volumes"]], done: (v) => `${v.label} is kept again` });
  const host = (id: string) => hosts.data?.find((h) => h.id === id)?.name ?? "";
  const size = (v: Volume) => (v.size_mb === null ? "Not measured" : megabytes(v.size_mb));
  return (
    <Page title="Backups and data" description="Backups of all servers, and the worlds and files on your hosts. Removing a server keeps its data here until an admin deletes it.">
      <OnlyOnHost show={() => true} />
      <Section title="Backups" flush actions={<LinkButton small to="/groups" icon="schedules">Schedules</LinkButton>}>
        <BackupTable named show={() => true} empty={<EmptyState title="No backups yet">Open a server to back it up, or add a schedule.</EmptyState>} />
      </Section>
      <QueryView query={volumes}>
        {(all) => (
          <>
            <Section title="From removed or moved servers" flush>
              <DataTable label="Data from removed servers" rows={all.filter((v) => v.state === "retained" || v.state === "pending_deletion")} rowKey={(v) => v.id} empty={<EmptyState title="Nothing here">The data of a server that you remove shows up here, and for 7 days what a server left on its old host when it moved.</EmptyState>} columns={[
                { header: "Name", cell: (v) => <Text strong>{v.label}</Text> },
                { header: "State", cell: (v) => v.state === "retained" ? <Status tone="good">Kept</Status> : <Status tone="warn">Deleted <Time value={v.delete_after} /></Status> },
                { header: "Minecraft", cell: (v) => v.minecraft_version ?? "-" },
                { header: "Size", numeric: true, cell: size },
                { header: "Host", cell: (v) => host(v.host_id) },
                {
                  header: "Actions", actions: true,
                  cell: (v) => admin && (v.state === "retained"
                    ? <><LinkButton small to={`/deploy?volume=${v.id}`}>Deploy again</LinkButton> <Button small kind="quiet" onClick={() => setDeleting(v)} label={`Delete ${v.label}`}>Delete</Button></>
                    : <><Button small icon="undo" onClick={() => restore.mutate(v)} label={`Keep ${v.label}`}>Undo</Button> <Button small kind="quiet" onClick={() => setDeleting(v)} label={`Delete ${v.label} now`}>Delete now</Button></>),
                },
              ]} />
            </Section>
            <Section title="In use" flush>
              <DataTable label="Data in use" rows={all.filter((v) => v.state === "attached")} rowKey={(v) => v.id} empty={<EmptyState title="No servers yet" />} columns={[
                { header: "Server", cell: (v) => <TextLink to={`/servers/${v.instance_id}`}>{v.label}</TextLink> },
                { header: "Minecraft", cell: (v) => v.minecraft_version ?? "-" },
                { header: "Size", numeric: true, cell: size },
                { header: "Host", cell: (v) => host(v.host_id) },
              ]} />
            </Section>
          </>
        )}
      </QueryView>
      {deleting && <DeleteData volume={deleting} onClose={() => setDeleting(null)} />}
    </Page>
  );
}

function DeleteData({ volume: v, onClose }: { volume: Volume; onClose: () => void }) {
  const now = v.state === "pending_deletion";
  const [sure, setSure] = useState(false);
  const run = useAction(() => call(api.DELETE("/volumes/{id}", { params: { path: { id: v.id }, query: { confirm_name: v.label, immediately: now || undefined } } })), {
    quiet: true, changes: [["volumes"]], done: now ? `Deleting ${v.label}` : `${v.label} will be deleted in 7 days`, onSuccess: onClose,
  });
  return (
    <ConfirmDialog title={now ? `Delete ${v.label} right now?` : `Delete ${v.label}?`} danger action={now ? "Delete for good" : "Delete in 7 days"} typeName={v.label} busy={run.isPending} error={messageOf(run.error)} onConfirm={() => run.mutate()} onClose={onClose}
      description={now ? "This frees the disk space at once. The world cannot be restored, except from a backup." : "You can undo this for 7 days. After that, the world and all files are gone. Its backups stay."}>
      {now && <CheckboxField label="I understand that this cannot be undone" checked={sure} onChange={setSure} required />}
    </ConfirmDialog>
  );
}
