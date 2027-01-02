import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, messageOf, postFile, queries, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, CheckboxField, ConfirmDialog, Dialog, EmptyState, Facts, Form, FormActions, Notice, Section, Stack, Text, TextField, TextLink } from "@/components";
import { bytes } from "@/lib/format";
import { FindPlugins, PickVersion, type Project } from "../plugins/FindPlugins";
import { sourceNames } from "../plugins/sources";
import { QueryView } from "../QueryView";
import { can, StopDialog } from "../servers/ServerActions";
import { useServer } from "../servers/ServerPage";
import { hostOf, isPrivateAddress, largestPack } from "./files";
import { RestartButton, UploadPack, type UploadPackSend } from "./parts";

type Pack = Schema["ResourcePack"];
type View = Schema["ResourcePackView"];

/** The pack that the next change builds on. */
const chosen = (view: View) => (view.waiting?.state === "pending" ? view.waiting.pack : view.active);

function useResourcePack(view: View, done?: string) {
  const server = useServer();
  const now = chosen(view);
  const changes = [["instance", server.id]];
  const put = ({ required = now?.required ?? false, prompt = now?.prompt ?? null, ...more }: Partial<Schema["ResourcePackSave"]>) =>
    call(api.PUT("/instances/{id}/resource-pack", { params: { path: { id: server.id } }, body: { required, prompt, ...more } }));
  return { put, ...useAction(put, { quiet: true, changes, done }) };
}

export function ResourcePack() {
  const server = useServer();
  return <QueryView query={useQuery(queries.resourcePack(server.id))}>{(view) => <Content view={view} />}</QueryView>;
}

function Content({ view }: { view: View }) {
  const server = useServer();
  const admin = useMay("admin", server.id);
  const now = chosen(view);
  const save = useResourcePack(view, server.state === "running" ? "Players get the pack from the next restart on" : "Resource pack saved");
  const upload: UploadPackSend = async (name, file, options) => {
    const stored = await postFile("/resource-pack-uploads", file, { query: { file_name: name }, ...options });
    await save.mutateAsync({ pack: { source: "manual", project_id: stored.project_id, version_id: stored.version_id } });
  };
  return (
    <Stack gap="loose">
      {view.waiting && <Waiting view={view} />}
      <Current view={view} />
      {admin && now && <Options key={`${now.address} ${now.required} ${now.prompt}`} pack={now} view={view} />}
      {admin && <FindPlugins kind="resource pack" content="resource_pack" installed={now ? [now] : []} add={(project, onClose) => <UsePack project={project} view={view} onClose={onClose} />} />}
      {admin && (
        <UploadPack of="resource-pack" title="Upload a resource pack" action="Upload and use" limit={largestPack(server.minecraft_version)} send={upload} description="It takes the place of the pack that the server offers now.">
          <Reach address={view.upload_address} />
        </UploadPack>
      )}
    </Stack>
  );
}

/** Tells where players download a pack that the console serves. */
function Reach({ address }: { address: string }) {
  return isPrivateAddress(address)
    ? <Notice tone="warn" title="Only players in your own network can download it">{`Players get an uploaded pack from ${hostOf(address)}. To reach players elsewhere, use a pack from Modrinth or give the console a public address.`}</Notice>
    : <Text tone="muted" size="small">{`Players get an uploaded pack from ${hostOf(address)}, so that address must be open to them.`}</Text>;
}

function Waiting({ view }: { view: View }) {
  const { state, error, pack } = view.waiting!;
  if (state === "failed") return <Notice tone="bad" title="The server did not start with the last change, so the earlier settings are back">{error}</Notice>;
  return (
    <Notice title="A change is waiting for the next restart" actions={<RestartButton />}>
      {!pack ? "The server will stop offering a resource pack." : pack.address === view.active?.address ? "The new options will count." : `The server will offer ${named(pack)}.`}
    </Notice>
  );
}

const named = (p: Pack) => `${p.name}${p.version_name ? ` ${p.version_name}` : ""}`;

function Current({ view }: { view: View }) {
  const server = useServer();
  const admin = useMay("admin", server.id);
  const [removing, setRemoving] = useState(false);
  const [updating, setUpdating] = useState<Project | null>(null);
  const remove = useAction(() => call(api.DELETE("/instances/{id}/resource-pack", { params: { path: { id: server.id } } })), {
    quiet: true, changes: [["instance", server.id]], done: server.state === "running" ? "The pack goes at the next restart" : "Resource pack removed", onSuccess: () => setRemoving(false),
  });
  const pack = view.active;
  const now = chosen(view);
  const update = admin && now?.update && now.source && now.source !== "manual"
    ? { source: now.source, project_id: now.project_id!, name: now.name, wanted: now.update.version_id, update: true } : null;
  return (
    <Section title="Resource pack of this server" description="Players download it when they join. A server offers one pack at a time."
      actions={admin && now && <>
        {update && <Button small onClick={() => setUpdating(update)}>{`Update to ${now.update!.version_name}`}</Button>}
        <Button small kind="quiet" icon="remove" onClick={() => setRemoving(true)}>Remove</Button>
      </>}>
      {!pack ? <EmptyState title="No resource pack in use">{admin && !now && "Browse below to choose one."}</EmptyState> : (
        <Facts items={[
          { label: "Name", value: pack.url ? <TextLink to={pack.url}>{pack.name}</TextLink> : pack.name },
          ...(pack.version_name ? [{ label: "Version", value: pack.version_name }] : []),
          { label: "Source", value: pack.source ? sourceNames[pack.source] : "Address set by hand" },
          ...(pack.size_bytes !== null ? [{ label: "Size", value: bytes(pack.size_bytes) }] : []),
          { label: "Players may refuse it", value: pack.required ? "No" : "Yes" },
          ...(pack.prompt ? [{ label: "Message", value: pack.prompt }] : []),
          { label: "Players download it from", value: hostOf(pack.address) },
        ]} />
      )}
      {updating && <UsePack project={updating} view={view} onClose={() => setUpdating(null)} />}
      {removing && <ConfirmDialog title={`Stop offering ${now!.name}?`} danger action="Remove pack" busy={remove.isPending} error={messageOf(remove.error)} onConfirm={() => remove.mutate()} onClose={() => setRemoving(false)}
        description="Players see the normal look of the game again after the next restart." />}
    </Section>
  );
}

/** The same for a server whose pack is not on the screen. */
export function AddResourcePack(props: { project: Project; onClose: () => void; onAdded: () => void }) {
  const query = useQuery(queries.resourcePack(useServer().id));
  if (query.data) return <UsePack {...props} view={query.data} />;
  return <Dialog title={`Add ${props.project.name}`} onClose={props.onClose}><QueryView query={query}>{() => null}</QueryView></Dialog>;
}

function UsePack({ project, view, onClose, onAdded }: { project: Project; view: View; onClose: () => void; onAdded?: () => void }) {
  const server = useServer();
  const now = chosen(view);
  const done = () => { onAdded?.(); onClose(); };
  const save = useResourcePack(view);
  const [asking, setAsking] = useState(false);
  return (
    <PickVersion project={project} content="resource_pack" onClose={onClose}>
      {(version) => {
        const pack = { source: project.source as "modrinth", project_id: project.project_id, version_id: version.version_id };
        return (
          <Form onSubmit={() => save.mutate({ pack }, { onSuccess: done })}>
            {onAdded && now && !project.update && <Notice>{`It takes the place of ${named(now)}, because a server offers one pack at a time.`}</Notice>}
            {project.source === "curseforge" && <Reach address={view.upload_address} />}
            {save.error && <Notice tone="bad">{messageOf(save.error)}</Notice>}
            <FormActions>
              {can("restart", server) && <Button onClick={() => setAsking(true)} disabled={save.isPending}>Use and restart now</Button>}
              <Button submit kind="primary" busy={save.isPending}>{server.state === "running" ? "Use at next restart" : "Use"}</Button>
            </FormActions>
            {asking && <StopDialog instance={server} restart onClose={(restarted) => { setAsking(false); if (restarted) done(); }} apply={{
              changes: [`Offer ${project.name} ${version.name}`],
              run: async (warning_seconds) => {
                await save.put({ pack });
                return call(api.POST("/instances/{id}/restart", { params: { path: { id: server.id } }, body: { warning_seconds } }));
              },
            }} />}
          </Form>
        );
      }}
    </PickVersion>
  );
}

function Options({ pack, view }: { pack: Pack; view: View }) {
  const [required, setRequired] = useState(pack.required);
  const [prompt, setPrompt] = useState(pack.prompt ?? "");
  const save = useResourcePack(view, "Options saved");
  const same = required === pack.required && prompt.trim() === (pack.prompt ?? "");
  return (
    <Section title="When players join" description="These options need Minecraft 1.17 or newer.">
      <Form onSubmit={() => save.mutate({ required, prompt: prompt.trim() || null })}>
        <CheckboxField label="Players must accept the pack" hint="Whoever refuses it is disconnected." checked={required} onChange={setRequired} />
        <TextField label="Message" optional hint="Players read it when the game asks them about the pack." value={prompt} onChange={setPrompt} maxLength={300} />
        {save.error && <Notice tone="bad">{messageOf(save.error)}</Notice>}
        <FormActions><Button submit disabled={same} busy={save.isPending}>Save options</Button></FormActions>
      </Form>
    </Section>
  );
}
