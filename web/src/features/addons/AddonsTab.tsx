import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, ConfirmDialog, DataTable, EmptyState, FileField, Form, FormActions, IconButton, LinkButton, Notice, Section, Stack, Status, SwitchField, Text, TextField } from "@/components";
import { count } from "@/lib/format";
import { asFile } from "../packs/files";
import { RestartButton } from "../packs/parts";
import { QueryView } from "../QueryView";
import { useServer } from "../servers/ServerPage";
import { linkHint, Sites } from "./AddonFields";
import { fileProblem, largest, linkProblem, namesOf, needBeta } from "./addons";

type Addon = Schema["Addon"];

function useAddons() {
  const server = useServer();
  const at = { id: server.id };
  const later = server.state === "running" ? ". It counts from the next restart" : "";
  const changes = [["instance", server.id]];
  return {
    upload: useAction((file: File) => call(api.POST("/instances/{id}/addons", { params: { path: at, query: { file_name: file.name } }, ...asFile(file) })), { quiet: true, changes, done: `Add-on added${later}` }),
    fetch: useAction((url: string) => call(api.POST("/instances/{id}/addon-downloads", { params: { path: at }, body: { url } })), { quiet: true, changes, done: `Add-on added${later}` }),
    turn: useAction(({ id, enabled }: { id: string; enabled: boolean }) => call(api.PUT("/instances/{id}/addons/{addon_id}", { params: { path: { ...at, addon_id: id } }, body: { enabled } })), {
      changes, done: (_, { enabled }) => `Add-on turned ${enabled ? "on" : "off"}${later}`,
    }),
    remove: useAction((id: string) => call(api.DELETE("/instances/{id}/addons/{addon_id}", { params: { path: { ...at, addon_id: id } } })), { quiet: true, changes, done: `Add-on removed${later}` }),
    beta: useAction(() => call(api.POST("/instances/{id}/beta-apis", { params: { path: at } })), { quiet: true, changes, done: `Beta APIs turned on${later}` }),
  };
}

/** The add-ons of a Bedrock server. A Java server has plugins and packs in their place. */
export function AddonsTab() {
  const server = useServer();
  const admin = useMay("admin");
  return (
    <QueryView query={useQuery(queries.addons(server.id))}>
      {(data) => (
        <Stack gap="loose">
          {data.restart_needed && <Notice title="Changes are waiting for the next restart" actions={<RestartButton />}>The server still runs with the add-ons that it started with.</Notice>}
          <Installed data={data} />
          {admin && <Upload />}
          {admin && <FromLink />}
          <Beta data={data} />
        </Stack>
      )}
    </QueryView>
  );
}

const parts = (a: Addon) => {
  const of = (type: "behavior" | "resource") => a.packs.filter((p) => p.type === type).length;
  return [of("behavior") && count(of("behavior"), "behavior pack"), of("resource") && count(of("resource"), "resource pack")].filter(Boolean).join(", ");
};

function Installed({ data }: { data: Schema["AddonList"] }) {
  const server = useServer();
  const admin = useMay("admin");
  const { turn, remove } = useAddons();
  const [removing, setRemoving] = useState<Addon | null>(null);
  const noKey = useQuery({ ...queries.pluginSources(), enabled: admin }).data?.some((s) => s.source === "curseforge" && !s.key_set);
  const off = server.active_job_id !== null || turn.isPending || remove.isPending;
  return (
    <Section title="Add-ons on this server" flush description="The server loads changes when it restarts."
      actions={admin && <LinkButton small icon="addon" to={`/addons?server=${server.id}`}>{noKey ? "Browse add-ons (needs a key)" : "Browse add-ons"}</LinkButton>}>
      <DataTable label="Add-ons" rows={data.items} rowKey={(a) => a.id}
        empty={<EmptyState title="No add-ons yet">{admin && "Browse CurseForge, or upload a file below."}</EmptyState>}
        columns={[
          {
            header: "Name",
            cell: (a) => (
              <Stack gap="none">
                <Text strong>{a.name}</Text>
                {a.description && <Text tone="muted" size="small">{a.description}</Text>}
                {a.missing_packs > 0 && <Status tone="warn">{`It needs ${count(a.missing_packs, "pack")} that ${a.missing_packs === 1 ? "is" : "are"} not here`}</Status>}
              </Stack>
            ),
          },
          { header: "Version", cell: (a) => a.version },
          { header: "Contains", cell: (a) => <Text tone="muted">{parts(a)}</Text> },
          {
            header: "On",
            cell: (a) => admin
              ? <SwitchField hideLabel label={`${a.name} is on`} checked={a.enabled} disabled={off} onChange={(enabled) => turn.mutate({ id: a.id, enabled })} />
              : <Status tone={a.enabled ? "good" : "idle"}>{a.enabled ? "On" : "Off"}</Status>,
          },
          { header: "Actions", actions: true, cell: (a) => admin && <IconButton icon="remove" label={`Remove ${a.name}`} disabled={off} onClick={() => setRemoving(a)} /> },
        ]} />
      {removing && (
        <ConfirmDialog title={`Remove ${removing.name}?`} danger action="Remove add-on" busy={remove.isPending} error={messageOf(remove.error)} onClose={() => { remove.reset(); setRemoving(null); }}
          description={server.state === "running" ? "It goes at the next restart." : "Its files are deleted."} onConfirm={() => remove.mutate(removing.id, { onSuccess: () => setRemoving(null) })}>
          <Notice tone="warn">Blocks, items and creatures that it added disappear from the world. To try the server without it first, turn it off and make a backup.</Notice>
        </ConfirmDialog>
      )}
    </Section>
  );
}

function Upload() {
  const server = useServer();
  const { upload } = useAddons();
  const [file, setFile] = useState<File | null>(null);
  const problem = file && fileProblem(file);
  return (
    <Section title="Upload an add-on" description={<>For a file from another site, such as <Sites />, or one of your own. A newer version of an add-on replaces the old one. Only use files you trust.</>}>
      <Form onSubmit={() => upload.mutate(file!, { onSuccess: () => setFile(null) })}>
        <FileField label="File" accept=".mcaddon,.mcpack,.zip" file={file} onChange={setFile} hint={`A .mcaddon, .mcpack or .zip file up to ${largest} MB. Players get what they need when they join`} />
        {(problem || upload.error) && <Notice tone="bad">{problem ?? messageOf(upload.error)}</Notice>}
        <FormActions><Button submit icon="import" disabled={!file || Boolean(problem) || server.active_job_id !== null} busy={upload.isPending}>Upload and add</Button></FormActions>
      </Form>
    </Section>
  );
}

function FromLink() {
  const server = useServer();
  const { fetch } = useAddons();
  const [link, setLink] = useState("");
  const problem = linkProblem(link);
  return (
    <Section title="Add from a link" description="CraftMatrix downloads the file for you. The page of an add-on on CurseForge works too, if your API key can search there.">
      <Form onSubmit={() => fetch.mutate(link.trim(), { onSuccess: () => setLink("") })}>
        <TextField label="Link" value={link} onChange={setLink} error={problem} hint={linkHint} placeholder="https://" maxLength={2000} disabled={fetch.isPending} required />
        {fetch.error && <Notice tone="bad">{messageOf(fetch.error)}</Notice>}
        <FormActions><Button submit icon="import" disabled={!link.trim() || problem !== null || server.active_job_id !== null} busy={fetch.isPending}>Add from link</Button></FormActions>
      </Form>
    </Section>
  );
}

const betaStates: Record<Schema["AddonList"]["beta_apis"], ["idle" | "busy" | "good", string]> = { off: ["idle", "Off"], waiting: ["busy", "On from the next start"], on: ["good", "On"] };

/** An experiment of the world that some scripts need. */
function Beta({ data }: { data: Schema["AddonList"] }) {
  const server = useServer();
  const admin = useMay("admin");
  const { beta } = useAddons();
  const [ask, setAsk] = useState(false);
  const need = needBeta(data);
  const [tone, text] = betaStates[data.beta_apis];
  return (
    <Section title="Beta APIs" description="An experiment of Minecraft that the scripts of some add-ons need.">
      <Stack>
        <Status tone={tone}>{text}</Status>
        {need.length > 0 && data.beta_apis === "off" && <Notice tone="warn" title={`${namesOf(need)} ${need.length === 1 ? "needs" : "need"} Beta APIs`}>Without them, the scripts do not run.</Notice>}
        {admin && data.beta_apis === "off" && <FormActions><Button onClick={() => setAsk(true)} disabled={server.active_job_id !== null}>Turn on Beta APIs</Button></FormActions>}
      </Stack>
      {ask && (
        <ConfirmDialog title="Turn on Beta APIs?" action="Turn on" busy={beta.isPending} error={messageOf(beta.error)} onClose={() => setAsk(false)} onConfirm={() => beta.mutate(undefined, { onSuccess: () => setAsk(false) })}
          description="It counts from the next start of the server.">
          <Notice tone="warn" title="This cannot be turned off">Minecraft marks the world for good, and players get no achievements in it. Add-ons that need Beta APIs can stop working with a new version of the game.</Notice>
        </ConfirmDialog>
      )}
    </Section>
  );
}
