import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, codeOf, messageOf, queries, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import {
  Button, ChoiceField, ConfirmDialog, DataTable, Dialog, EntryList, FieldRow, Form, FormActions, LinkButton, NumberField, Notice, Section, Stack, Status, Text, TextLink, Time,
} from "@/components";
import { changesBetween, tidy, type Change } from "@/lib/settings";
import { useDraft } from "../drafts";
import { QueryView } from "../QueryView";
import { VersionDialog } from "../updates/VersionDialog";
import { runsMods, software, softwareNames } from "../words";
import { GameFields } from "./GameFields";
import { can, StopDialog, whoIsOn } from "./ServerActions";
import { Protection } from "./Protection";
import { useServer } from "./ServerPage";

type Config = Schema["InstanceConfig"];
type Revision = Schema["SettingsRevision"];

const at = (id: string) => ({ params: { path: { id } } });

export function SettingsTab() {
  const server = useServer();
  const query = useQuery(queries.settings(server.id));
  const admin = useMay("admin");
  return (
    <Stack gap="loose">
      <QueryView query={query}>{(view) => <Editor key={versionOf(view)} view={view} />}</QueryView>
      {server.kind === "server" && server.software !== "bedrock" && <Protection />}
      {server.kind === "server" && <Version />}
      {server.kind === "server" && admin && <Access />}
    </Stack>
  );
}

const versionOf = (view: Schema["SettingsView"]) => `${view.latest} ${view.waiting?.state === "failed"}`;
const tidied = (config: Config): Config => ({ ...config, settings: tidy(config.settings) });

function Editor({ view }: { view: Schema["SettingsView"] }) {
  const server = useServer();
  const pending = view.waiting?.state === "pending" ? view.waiting : null;
  const failed = view.waiting?.state === "failed" ? view.waiting : null;
  // Saving replaces a waiting change, so the form starts from it.
  const start = (pending ?? view.active).config;
  const { value: draft, set: setDraft, forget, notice } = useDraft<Config>(`settings ${server.id}`, versionOf(view), start, (c) => changesBetween(start, tidied(c)).length === 0);
  const [ask, setAsk] = useState<"restart" | "save" | "history" | null>(null);
  // What a server takes from its host is for an admin of all servers.
  const limits = useMay("admin");
  const use = (c: Config) => setDraft(limits ? c : { ...c, memory_mb: start.memory_mb, cpu_limit: start.cpu_limit });
  const config = tidied(draft);
  const edits = changesBetween(start, config);
  const changes = [["instance", server.id]];
  const put = (restart: boolean, warning_seconds?: number) => call(api.PUT("/instances/{id}/settings", { ...at(server.id), body: { based_on: view.latest, config, restart, warning_seconds } }));
  const save = useAction((restart: boolean) => put(restart), {
    quiet: true, changes, done: (out) => (out.job ? "Saved. Applying the settings now" : "Saved for the next restart"), onSuccess: () => { forget(); setAsk(null); },
  });
  const discard = useAction(() => call(api.DELETE("/instances/{id}/settings", at(server.id))), { changes, done: "The waiting change was dropped" });
  const stale = codeOf(save.error) === "stale_revision";

  return (
    <Section title="Settings" description="Changes apply at the next restart. The world is always kept." actions={<Button small onClick={() => setAsk("history")}>Earlier settings</Button>}>
      <Form onSubmit={() => save.mutate(false)}>
        {notice}
        {pending && (
          <Notice title="A change is waiting for the next restart" actions={<>{can("restart", server) && <Button small onClick={() => setAsk("restart")}>Restart now</Button>}<Button small kind="quiet" onClick={() => discard.mutate()} busy={discard.isPending}>Drop it</Button></>}>
            <ChangeList changes={changesBetween(view.active.config, pending.config)} />
          </Notice>
        )}
        {failed && (
          <Notice tone="bad" title="The last change did not work, so the settings before it are back" actions={<Button small onClick={() => use(failed.config)}>Edit that change</Button>}>
            {failed.error}<ChangeList changes={changesBetween(view.active.config, failed.config)} />
          </Notice>
        )}
        <FieldRow>
          <NumberField label="Memory" unit="MB" value={draft.memory_mb} onChange={(n) => setDraft({ ...draft, memory_mb: n ?? 0 })} min={256} step={256} required disabled={!limits} hint={limits ? undefined : "Set by an admin of all servers"} />
          <NumberField label="CPU limit" unit="cores" value={draft.cpu_limit} onChange={(cpu_limit) => setDraft({ ...draft, cpu_limit })} min={0.1} step={0.1} hint={limits ? "Empty means no limit" : "Set by an admin of all servers"} optional={limits} disabled={!limits} />
          <NumberField label="Time to stop" unit="seconds" value={draft.stop_timeout_seconds} onChange={(n) => setDraft({ ...draft, stop_timeout_seconds: n ?? 0 })} min={10} max={1800} hint="A stop that takes longer counts as failed" required />
        </FieldRow>
        <GameFields value={draft.settings} onChange={(settings) => setDraft({ ...draft, settings })} kind={server.kind} bedrock={server.software === "bedrock"} deployed />
        {server.kind === "server" && <Text tone="muted" size="small">Account checks, ports and the console connection are set by the platform. The server type stays as it was deployed.</Text>}
        {edits.length > 0 && <Notice title="Not saved yet"><ChangeList changes={edits} /></Notice>}
        {save.error && (
          <Notice tone="bad" title={stale ? "Someone else saved in the meantime" : undefined}>
            {stale ? "Reload the page to see their version, then make your change again." : messageOf(save.error)}
          </Notice>
        )}
        <FormActions>
          <Button onClick={() => setDraft(start)} disabled={edits.length === 0}>Reset</Button>
          {can("start", server)
            ? <Button disabled={edits.length === 0 || save.isPending} onClick={() => save.mutate(true)}>Save and start now</Button>
            : <Button disabled={edits.length === 0 || !can("restart", server)} onClick={() => setAsk("save")}>Save and restart now</Button>}
          <Button submit kind="primary" disabled={edits.length === 0} busy={save.isPending}>Save for next restart</Button>
        </FormActions>
      </Form>
      {ask === "restart" && <StopDialog instance={server} restart onClose={() => setAsk(null)} />}
      {ask === "save" && (
        <StopDialog instance={server} restart onClose={() => setAsk(null)}
          apply={{ changes: edits.map((c) => `${c.name}: ${c.from} to ${c.to}`), run: async (seconds) => { await put(true, seconds); forget(); } }} />
      )}
      {ask === "history" && <History onUse={(c) => { use(c); setAsk(null); }} onClose={() => setAsk(null)} />}
    </Section>
  );
}

function ChangeList({ changes }: { changes: Change[] }) {
  return <EntryList label="Changes" entries={changes.map((c) => ({ key: c.name, title: c.name, note: `${c.from} to ${c.to}` }))} />;
}

const revisionStates: Record<Revision["state"], ["busy" | "good" | "bad" | "idle", string]> = {
  pending: ["busy", "Waiting"], active: ["good", "In use"], failed: ["bad", "Failed"], replaced: ["idle", "Replaced"],
};

function History({ onUse, onClose }: { onUse: (config: Config) => void; onClose: () => void }) {
  const server = useServer();
  const query = useQuery({ queryKey: ["instance", server.id, "revisions"], queryFn: () => call(api.GET("/instances/{id}/settings/revisions", at(server.id))) });
  return (
    <Dialog title="Earlier settings" description="Load an earlier version into the form, then save it." onClose={onClose} wide>
      <QueryView query={query}>
        {({ items }) => (
          <DataTable label="Earlier settings" rows={items} rowKey={(r) => r.number} columns={[
            { header: "Version", cell: (r) => r.number },
            { header: "State", cell: (r) => <Status tone={revisionStates[r.state][0]}>{revisionStates[r.state][1]}</Status> },
            { header: "Saved", cell: (r) => <>{r.changed_by}, <Time value={r.created_at} /></> },
            {
              header: "Changed",
              cell: (r) => {
                const before = items.find((x) => x.number === r.number - 1);
                return before ? changesBetween(before.config, r.config).map((c) => c.name).join(", ") || "Nothing" : "First version";
              },
            },
            { header: "Actions", actions: true, cell: (r) => <Button small onClick={() => onUse(r.config)} label={`Load version ${r.number}`}>Load</Button> },
          ]} />
        )}
      </QueryView>
    </Dialog>
  );
}

function Version() {
  const server = useServer();
  const [ask, setAsk] = useState(false);
  const pack = useQuery({ ...queries.plugins(server.id), enabled: runsMods(server) }).data?.modpack;
  if (pack) {
    return (
      <Section title="Minecraft version" description="The modpack decides it. A newer version of the pack may bring a newer one.">
        <Stack>
          <Text strong>{`${software(server)} with ${pack.loader_version ? `version ${pack.loader_version}` : "the newest version"} of the loader`}</Text>
          <FormActions><LinkButton to={`/servers/${server.id}/modpack`}>Update modpack</LinkButton></FormActions>
        </Stack>
      </Section>
    );
  }
  return (
    <Section title="Minecraft version" description="A newer version upgrades the world, after a backup.">
      <Stack>
        <Text strong>{software(server)}</Text>
        <Text tone="muted" size="small">{server.software === "bedrock"
          ? "The games of players update by themselves, and they can only join a server with the same version. So change it soon after a new one is out."
          : `Each restart installs the newest build of ${softwareNames[server.software]} for this version.`}</Text>
        <FormActions><Button onClick={() => setAsk(true)} disabled={server.active_job_id !== null}>Change version</Button></FormActions>
      </Stack>
      {ask && <VersionDialog instance={server} onClose={() => setAsk(false)} />}
    </Section>
  );
}

function Access() {
  const server = useServer();
  const bedrock = server.software === "bedrock";
  const [exposure, setExposure] = useState(server.exposure);
  const [port, setPort] = useState<number | null>(server.host_port ?? (bedrock ? 19132 : 25565));
  const [ask, setAsk] = useState(false);
  const same = exposure === server.exposure && (exposure === "proxy_only" || port === server.host_port);
  const run = useAction(() => call(api.PUT("/instances/{id}/exposure", { ...at(server.id), body: { exposure, host_port: exposure === "direct" ? port : null, confirm_restarts: true } })), {
    quiet: true, changes: [["instance", server.id], ["instances"]], done: "Changing how players join", onSuccess: () => setAsk(false),
  });
  return (
    <Section title="How players join">
      <Form onSubmit={() => setAsk(true)}>
        {server.proxy_id && <Notice>This server is behind a proxy. <TextLink to={`/servers/${server.proxy_id}/proxy`}>Take it out there</TextLink> before you give it its own port.</Notice>}
        <AccessFields exposure={exposure} onExposure={setExposure} port={port} onPort={setPort} directDisabled={server.proxy_id !== null} bedrock={bedrock} />
        <FormActions><Button submit disabled={same || server.active_job_id !== null}>Change</Button></FormActions>
      </Form>
      {ask && (
        <ConfirmDialog title={`Restart ${server.name} to change how players join?`} action="Restart" busy={run.isPending} error={messageOf(run.error)} onConfirm={() => run.mutate()} onClose={() => setAsk(false)}
          description={`${whoIsOn(server, "restarts")} The world is kept.`} />
      )}
    </Section>
  );
}

export function AccessFields({ exposure, onExposure, port, onPort, directDisabled, proxy, bedrock }: {
  exposure: Schema["Exposure"]; onExposure: (e: Schema["Exposure"]) => void; port: number | null; onPort: (n: number | null) => void; directDisabled?: boolean; proxy?: boolean; /** It cannot be behind a proxy. */ bedrock?: boolean;
}) {
  if (bedrock) {
    return <NumberField label="Port" value={port} onChange={onPort} min={1024} max={65535} hint="Minecraft on phones, consoles and Windows uses 19132 unless players type another port. Open it for TCP and UDP in your router" required />;
  }
  return (
    <>
      <ChoiceField label="Access" value={exposure} onChange={onExposure} options={[
        { value: "proxy_only", label: "Through a proxy only", description: "No public port. Players come in through a Velocity proxy.", disabled: proxy },
        { value: "direct", label: "Directly", description: proxy ? "Players connect to the proxy on a public port." : "The server gets its own public port, and account checks are on.", disabled: directDisabled },
      ]} />
      {exposure === "direct" && <NumberField label="Port" value={port} onChange={onPort} min={1024} max={65535} hint="Minecraft uses 25565 unless players type another port" required />}
    </>
  );
}
