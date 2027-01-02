import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, messageOf, putFile, queries, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, ConfirmDialog, DataTable, EmptyState, EntryList, Form, FormActions, IconButton, Notice, Section, Stack, Status, SwitchField, Tag, Text, TextLink, useMissing } from "@/components";
import { bytes, count } from "@/lib/format";
import { FindPlugins, PickVersion, type Project } from "../plugins/FindPlugins";
import { sourceNames } from "../plugins/sources";
import { QueryView } from "../QueryView";
import { useServer } from "../servers/ServerPage";
import { RestartButton, UploadPack, type UploadPackSend } from "./parts";

type Pack = Schema["DataPack"];

function useDataPacks() {
  const server = useServer();
  const at = { path: { id: server.id } };
  const later = server.state === "running" ? ". It counts from the next restart" : "";
  const changes = [["instance", server.id]];
  return {
    install: useAction((body: Schema["PackVersion"]) => call(api.POST("/instances/{id}/data-packs", { params: at, body })), { quiet: true, changes, done: `Data pack added${later}` }),
    upload: useAction(({ name, file, options }: { name: string; file: File; options: Parameters<UploadPackSend>[2] }) => putFile("/instances/{id}/data-packs", file, { ...at, query: { file_name: name }, ...options }), { quiet: true, changes, done: `Data pack added${later}` }),
    turn: useAction((body: Schema["DataPackUpdate"]) => call(api.PATCH("/instances/{id}/data-packs", { params: at, body })), { changes, done: (_, { enabled }) => `Data pack turned ${enabled ? "on" : "off"}${later}` }),
    remove: useAction((name: string) => call(api.DELETE("/instances/{id}/data-packs", { params: { ...at, query: { file_name: name } } })), { quiet: true, changes, done: `Data pack removed${later}` }),
  };
}

export function DataPacks() {
  const server = useServer();
  const admin = useMay("admin", server.id);
  const query = useQuery(queries.dataPacks(server.id));
  const { upload } = useDataPacks();
  return (
    <Stack gap="loose">
      <QueryView query={query}>{(data) => <Installed data={data} />}</QueryView>
      {admin && <FindPlugins kind="data pack" content="data_pack" installed={query.data?.items ?? []} add={(project, onClose) => <AddDataPack project={project} onClose={onClose} />} />}
      {admin && (
        <UploadPack of="data-pack" title="Upload a data pack" action="Upload and add" limit={250} send={(name, file, options) => upload.mutateAsync({ name, file, options })}
          description="A file with the same name is replaced. Only use packs you trust, because they can run any command in the game." />
      )}
    </Stack>
  );
}

export function AddDataPack({ project, onClose }: { project: Project; onClose: () => void }) {
  const server = useServer();
  const { install } = useDataPacks();
  const { guard, notice } = useMissing(server.active_job_id !== null ? `Wait until the current change of ${server.name} is done.` : null);
  return (
    <PickVersion project={project} content="data_pack" onClose={onClose}>
      {(version) => {
        const needs = version.dependencies.filter((d) => d.required && !d.installed);
        return (
          <Form onSubmit={guard(() => install.mutate({ source: project.source as Schema["PackVersion"]["source"], project_id: project.project_id, version_id: version.version_id }, { onSuccess: onClose }))}>
            {needs.length > 0 && <Notice tone="warn" title="It needs these too, so add them as well"><EntryList label="Also needed" entries={needs.map((d) => ({ key: d.name, title: d.name }))} /></Notice>}
            <Text tone="muted" size="small">A data pack can change the world for good. Back up the world first if it matters to you.</Text>
            {install.error && <Notice tone="bad">{messageOf(install.error)}</Notice>}
            {notice}
            <FormActions><Button submit kind="primary" busy={install.isPending}>{project.update ? "Update" : "Add"}</Button></FormActions>
          </Form>
        );
      }}
    </PickVersion>
  );
}

function Installed({ data }: { data: Schema["DataPackList"] }) {
  const server = useServer();
  const admin = useMay("admin", server.id);
  const { turn, remove } = useDataPacks();
  const [removing, setRemoving] = useState<Pack | null>(null);
  const [updating, setUpdating] = useState<Project | null>(null);
  const off = server.active_job_id !== null || turn.isPending || remove.isPending;
  const updates = data.items.filter((p) => p.update).length;
  return (
    <Section title="Data packs on this server" flush actions={<RestartButton />}
      description={`${updates > 0 ? `${count(updates, "update")} available. ` : ""}The server loads changes when it restarts.`}>
      <DataTable label="Data packs" rows={data.items} rowKey={(p) => p.file_name}
        empty={<EmptyState title="No data packs yet">{admin && "Browse below to add one."}</EmptyState>}
        columns={[
          {
            header: "Name",
            cell: (p) => (
              <Stack gap="none">
                {p.url ? <TextLink to={p.url}>{p.name}</TextLink> : <Text strong>{p.name}</Text>}
                <Text tone="muted" size="small">{p.source ? sourceNames[p.source] : p.type === "folder" ? "A folder" : "Not added here"}{p.size_bytes !== null && `, ${bytes(p.size_bytes)}`}</Text>
              </Stack>
            ),
          },
          { header: "Version", cell: (p) => p.version_name ?? <Text tone="muted">Not known</Text> },
          {
            header: "Update",
            cell: (p) => {
              if (!p.update) return <Text tone="muted">{p.version_name ? "Up to date" : "Upload a new file"}</Text>;
              if (!admin || !p.source || p.source === "manual") return <Tag>{`${p.update.version_name} available`}</Tag>;
              const project = { source: p.source, project_id: p.project_id!, name: p.name, wanted: p.update.version_id, update: true };
              return <Button small disabled={off} label={`Update ${p.name} to ${p.update.version_name}`} onClick={() => setUpdating(project)}>{`Update to ${p.update.version_name}`}</Button>;
            },
          },
          {
            header: "On",
            cell: (p) => admin && p.type === "file"
              ? <SwitchField hideLabel label={`${p.name} is on`} checked={p.enabled} disabled={off} onChange={(enabled) => turn.mutate({ file_name: p.file_name, enabled })} />
              : <Status tone={p.enabled ? "good" : "idle"}>{p.enabled ? "On" : "Off"}</Status>,
          },
          { header: "Actions", actions: true, cell: (p) => admin && <IconButton icon="remove" label={`Remove ${p.name}`} disabled={off} onClick={() => setRemoving(p)} /> },
        ]} />
      {updating && <AddDataPack project={updating} onClose={() => setUpdating(null)} />}
      {removing && (
        <ConfirmDialog title={`Remove ${removing.name}?`} danger action="Remove data pack" busy={remove.isPending} error={messageOf(remove.error)} onClose={() => { remove.reset(); setRemoving(null); }}
          description="Its file is deleted now." onConfirm={() => remove.mutate(removing.file_name, { onSuccess: () => setRemoving(null) })}>
          <Notice tone="warn">What it added to the world can disappear at the next start. A world with landscapes from this pack may not start without it, so back it up first.</Notice>
        </ConfirmDialog>
      )}
    </Section>
  );
}
