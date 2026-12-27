import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, ConfirmDialog, DataTable, EmptyState, EntryList, FileField, Form, FormActions, IconButton, LinkButton, Notice, Section, Stack, Status, SwitchField, Tag, Text, TextLink } from "@/components";
import { count } from "@/lib/format";
import { QueryView } from "../QueryView";
import { whoIsOn } from "../servers/ServerActions";
import { useServer } from "../servers/ServerPage";
import { FindPlugins, VersionDialog, type Project } from "./FindPlugins";
import { sourceNames } from "./sources";

type Plugin = Schema["InstalledPlugin"];
type Change = Schema["PluginChanges"]["changes"][number];
const same = (a: Pick<Plugin, "source" | "project_id">) => (b: Pick<Plugin, "source" | "project_id">) => a.source === b.source && a.project_id === b.project_id;

/** Sends one change. It is staged, and the next restart puts it in use. */
export function useChangePlugins(onSuccess?: () => void) {
  const server = useServer();
  return useAction((input: { changes: Change[]; restart?: boolean }) => call(api.POST("/instances/{id}/plugin-changes", { params: { path: { id: server.id } }, body: input })), {
    changes: [["instance", server.id]], onSuccess,
  });
}

export function PluginsTab() {
  const server = useServer();
  const admin = useMay("admin");
  const query = useQuery(queries.plugins(server.id));
  return (
    <QueryView query={query}>
      {(data) => (
        <Stack gap="loose">
          {data.modpack && <Pack pack={data.modpack} />}
          {data.staged && <Staged data={data} />}
          <Installed data={data} />
          {admin && <FindPlugins kind={data.kind} add={(project, onClose) => <VersionDialog project={project} onClose={onClose} />} installed={data.staged?.state === "staged" ? [...data.items, ...data.staged.items] : data.items} />}
          {admin && <ManualUpload kind={data.kind} />}
          {data.other_files && data.other_files.length > 0 && (
            <Section title="Other files" description="These came with an import. The platform shows them but never changes them."><EntryList label="Other files" entries={data.other_files.map((f) => ({ key: f, title: <Text mono>{f}</Text> }))} /></Section>
          )}
        </Stack>
      )}
    </QueryView>
  );
}

function Pack({ pack }: { pack: NonNullable<Schema["InstancePlugins"]["modpack"]> }) {
  const name = pack.name ?? "a modpack";
  return (
    <Notice title={`Made from ${name}${pack.version_name ? ` ${pack.version_name}` : ""}`} actions={pack.url && <LinkButton small to={pack.url}>Open its page</LinkButton>}>
      Players need the same version of the pack in their game to join. Its mods were chosen to work together, so no updates are offered for them.
    </Notice>
  );
}

function stagedChanges(data: Schema["InstancePlugins"]): string[] {
  const next = data.staged?.items ?? [];
  const label = (p: Plugin) => `${p.name}${p.version_name ? ` ${p.version_name}` : ""}`;
  return [
    ...next.flatMap((p) => {
      const now = data.items.find(same(p));
      if (!now) return [`Install ${label(p)}`];
      if (now.version_id !== p.version_id) return [`Update ${p.name} from ${now.version_name ?? "an uploaded file"} to ${p.version_name ?? "another file"}`];
      return now.enabled !== p.enabled ? [`Turn ${p.enabled ? "on" : "off"} ${p.name}`] : [];
    }),
    ...data.items.filter((p) => !next.some(same(p))).map((p) => `Remove ${p.name}`),
  ];
}

function Staged({ data }: { data: Schema["InstancePlugins"] }) {
  const server = useServer();
  const admin = useMay("admin");
  const [ask, setAsk] = useState(false);
  const changes = [["instance", server.id], ["instances"]];
  const drop = useAction(() => call(api.DELETE("/instances/{id}/plugin-changes", { params: { path: { id: server.id } } })), { changes });
  const restart = useAction(() => call(api.POST("/instances/{id}/restart", { params: { path: { id: server.id } }, body: {} })), { quiet: true, changes, onSuccess: () => setAsk(false) });
  const failed = data.staged?.state === "failed";
  const busy = server.active_job_id !== null;
  return (
    <Notice tone={failed ? "bad" : "info"} title={failed ? "The last change did not work, so the earlier files are back" : "Changes are waiting for the next restart"}
      actions={admin && <>
        {!failed && server.state === "running" && <Button small onClick={() => setAsk(true)} disabled={busy}>Restart now</Button>}
        <Button small kind="quiet" onClick={() => drop.mutate()} busy={drop.isPending} disabled={busy}>{failed ? "Forget it" : "Drop them"}</Button>
      </>}>
      {data.staged?.error}
      <EntryList label="Waiting changes" entries={stagedChanges(data).map((c) => ({ key: c, title: c }))} />
      {ask && <ConfirmDialog title={`Restart ${server.name} to apply these changes?`} action="Restart" busy={restart.isPending} error={messageOf(restart.error)} onConfirm={() => restart.mutate()} onClose={() => setAsk(false)}
        description={`${whoIsOn(server, "restarts")} If it does not come back, the earlier files are restored.`} />}
    </Notice>
  );
}

function Installed({ data }: { data: Schema["InstancePlugins"] }) {
  const server = useServer();
  const admin = useMay("admin");
  const change = useChangePlugins();
  const [removing, setRemoving] = useState<Plugin | null>(null);
  const [updating, setUpdating] = useState<Project | null>(null);
  // Changes build on the waiting ones, so that is what the person works with.
  const list = data.staged?.state === "staged" ? data.staged.items : data.items;
  const off = server.active_job_id !== null || change.isPending;
  const updates = list.filter((p) => p.update).length;
  const word = data.kind;
  return (
    <Section title={word === "mod" ? "Installed mods" : "Installed plugins"} description={updates > 0 ? `${count(updates, "update")} available. Updates are never installed by themselves.` : undefined} flush>
      <DataTable label={`Installed ${word}s`} rows={list} rowKey={(p) => `${p.source} ${p.project_id}`}
        empty={<EmptyState title={`No ${word}s yet`}>{admin && "Browse below to add one."}</EmptyState>}
        columns={[
          {
            header: "Name",
            cell: (p) => (
              <Stack gap="none">
                {p.url ? <TextLink to={p.url}>{p.name}</TextLink> : <Text strong>{p.name}</Text>}
                <Text tone="muted" size="small">{p.locked ? "The proxy needs it, so it stays" : p.required_by.length > 0 ? `Needed by ${p.required_by.join(", ")}` : p.from_modpack ? "Part of the modpack" : sourceNames[p.source]}</Text>
              </Stack>
            ),
          },
          { header: "Version", cell: (p) => p.version_name ?? <Text tone="muted">Not known</Text> },
          {
            header: "Update",
            cell: (p) => !p.update ? <Text tone="muted">{p.from_modpack ? "Fixed by the modpack" : p.source === "manual" ? "Upload a new file" : "Up to date"}</Text>
              : admin && p.source !== "manual"
                ? <Button small disabled={off} label={`Update ${p.name} to ${p.update.version_name}`} onClick={() => setUpdating({ source: p.source as Project["source"], project_id: p.project_id, name: p.name, wanted: p.update!.version_id, update: true })}>{`Update to ${p.update.version_name}`}</Button>
                : <Tag>{`${p.update.version_name} available`}</Tag>,
          },
          {
            header: "On",
            cell: (p) => admin
              ? <SwitchField hideLabel label={`${p.name} is on`} checked={p.enabled} disabled={off || p.locked} onChange={(on) => change.mutate({ changes: [{ action: on ? "enable" : "disable", source: p.source, project_id: p.project_id }] })} />
              : <Status tone={p.enabled ? "good" : "idle"}>{p.enabled ? "On" : "Off"}</Status>,
          },
          { header: "Actions", actions: true, cell: (p) => admin && <IconButton icon="remove" label={`Remove ${p.name}`} disabled={off || p.locked} onClick={() => setRemoving(p)} /> },
        ]} />
      {updating && <VersionDialog project={updating} onClose={() => setUpdating(null)} />}
      {removing && (
        <ConfirmDialog title={`Remove ${removing.name}?`} danger action={`Remove ${word}`} busy={change.isPending} onClose={() => setRemoving(null)}
          description="It goes at the next restart. Its settings files stay."
          onConfirm={() => change.mutate({ changes: [{ action: "remove", source: removing.source, project_id: removing.project_id }] }, { onSuccess: () => setRemoving(null) })}>
          {word === "mod" && <Notice tone="warn">Blocks and items that this mod added can disappear from the world, and putting the mod back does not restore them.</Notice>}
          {removing.required_by.length > 0 && <Notice tone="warn">{`${removing.required_by.join(", ")} will not work without it.`}</Notice>}
        </ConfirmDialog>
      )}
    </Section>
  );
}

const largest = 100 * 1024 * 1024;

function ManualUpload({ kind }: { kind: "plugin" | "mod" }) {
  const server = useServer();
  const [file, setFile] = useState<File | null>(null);
  const change = useChangePlugins(() => setFile(null));
  const problem = !file ? null : file.size > largest ? "The file is over 100 MB." : /^[A-Za-z0-9][A-Za-z0-9._+-]{0,120}\.jar$/.test(file.name) ? null : "The name must end in .jar and use only letters, digits, dots, dashes, underscores and plus signs.";
  const upload = useAction(async () => {
    const stored = await call(api.POST("/plugin-uploads", {
      params: { query: { file_name: file!.name } }, body: file as unknown as string, bodySerializer: (b) => b as unknown as BodyInit, headers: { "Content-Type": "application/octet-stream" },
    }));
    const installed = hasUpload(await call(api.GET("/instances/{id}/plugins", { params: { path: { id: server.id } } })), stored.project_id);
    await change.mutateAsync({ changes: [{ action: installed ? "update" : "install", source: "manual", project_id: stored.project_id, version_id: stored.version_id }] });
  }, { quiet: true });
  return (
    <Section title={`Upload a ${kind}`} description="For files that no source lets the platform download. Only use files you trust, because they get full control of the server.">
      <Form onSubmit={() => upload.mutate()}>
        <FileField label="File" accept=".jar" file={file} onChange={setFile} hint="A .jar file up to 100 MB" />
        {(problem || upload.error) && <Notice tone="bad">{problem ?? messageOf(upload.error)}</Notice>}
        <FormActions><Button submit icon="import" disabled={!file || problem !== null || server.active_job_id !== null} busy={upload.isPending}>Upload and add</Button></FormActions>
      </Form>
    </Section>
  );
}

function hasUpload(data: Schema["InstancePlugins"], projectId: string): boolean {
  const list = data.staged?.state === "staged" ? data.staged.items : data.items;
  return list.some((p) => p.source === "manual" && p.project_id === projectId);
}
