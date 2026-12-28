import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useNavigate, useParams } from "react-router";
import { api, call, codeOf, messageOf, queries, useAction, type Schema } from "@/api";
import { Button, DataTable, EmptyState, FileField, Form, FormActions, LinkButton, Loading, Notice, Page, Section, SelectField, Stack, SwitchField, Text, TextField, TextLink, WizardSteps } from "@/components";
import { bytes, count } from "@/lib/format";
import { QueryView } from "../QueryView";
import { Summary } from "../deploy/DeployPage";
import { EulaField, HostField, JoinFields, PlayerFields, ResourceFields, placeProblem, usePlacement } from "../deploy/PlanFields";
import { useMissing } from "../deploy/Missing";
import { useSteps } from "../deploy/useSteps";
import { badNames, emptyPlan, nameProblem, playerNames, toServer, withAccess, type Plan } from "../deploy/plan";
import { KeyDialog } from "../plugins/sources";
import { GameFields } from "../servers/GameFields";
import { softwareNames } from "../words";
import { firstVersion, isOn, keyOf, modsRequest, needsFile, noChoices, versionLabel, type Choices, type Mod } from "./choices";

type Source = Schema["ModpackSource"];
type Contents = Schema["ModpackContents"];
const steps = ["Version", "Mods", "Access and host", "Settings", "Review"];
const parent = { to: "/modpacks", label: "Modpacks" };

/** Makes a new server from a modpack. */
export function ModpackPage() {
  const { source, id } = useParams() as { source: Source; id: string };
  const [asked, setAsked] = useState(true);
  const versions = useQuery({
    queryKey: ["modpacks", "versions", source, id],
    queryFn: async () => (await call(api.GET("/modpacks/versions", { params: { query: { source, project_id: id } } }))).items,
    gcTime: 0,
  });
  const code = codeOf(versions.error);
  return (
    <>
      {versions.data && firstVersion(versions.data)
        ? <Wizard key={`${source} ${id}`} source={source} id={id} versions={versions.data} />
        : (
          <Page title="New server from a modpack" parent={parent}>
            <QueryView query={versions}>
              {(list) => (
                <Section>
                  <EmptyState title="No version of this pack can run here" actions={<LinkButton to="/modpacks" kind="primary">Other modpacks</LinkButton>}>
                    {list.length === 0 ? "It has no files yet." : "Only packs for Fabric and Forge can, from Minecraft 1.13 for Fabric and 1.14 for Forge."}
                  </EmptyState>
                </Section>
              )}
            </QueryView>
          </Page>
        )}
      {asked && (code === "source_key_missing" || code === "source_key_rejected") && <KeyDialog rejected={code === "source_key_rejected"} onSaved={() => void versions.refetch()} onClose={() => setAsked(false)} />}
    </>
  );
}

function Wizard({ source, id, versions }: { source: Source; id: string; versions: Schema["ModpackVersion"][] }) {
  const navigate = useNavigate();
  const instances = useQuery(queries.instances());
  const hosts = useQuery(queries.hosts());
  const { step, next, back } = useSteps();
  const [versionId, setVersionId] = useState(firstVersion(versions)!.version_id);
  const [filled, setPlan] = useState<Plan>(emptyPlan);
  const plan = withAccess(filled, instances.data);
  const [choices, setChoices] = useState<Choices>(noChoices);
  const [hostId, setHostId] = useState("");
  const [whitelist, setWhitelist] = useState("");
  const [operators, setOperators] = useState("");
  const contents = useQuery({
    queryKey: ["modpacks", "contents", source, id, versionId],
    queryFn: () => call(api.GET("/modpacks/contents", { params: { query: { source, project_id: id, version_id: versionId } } })),
    // The API downloads the whole pack for this, so only once it is wanted.
    enabled: step > 0,
    staleTime: Infinity,
    gcTime: 0,
  });
  const pack = contents.data;
  const shown = { ...plan, memory: plan.memory ?? pack?.memory_mb ?? null };
  const placement = usePlacement(shown, pack?.disk_mb);
  const taken = instances.data?.map((i) => i.name) ?? [];
  const deploy = useAction(() => call(api.POST("/modpack-servers", {
    body: {
      ...toServer(shown, { kind: "server", memory_mb: pack!.memory_mb }), source, project_id: id, version_id: versionId, host_id: hostId,
      ...modsRequest(pack!.mods, choices), initial_whitelist: playerNames(whitelist), initial_operators: playerNames(operators),
    },
  })), {
    quiet: true, changes: [["instances"], ["hosts"], ["volumes"]],
    onSuccess: (out) => void navigate(out.batch ? `/activity/batches/${out.batch.id}` : `/servers/${out.instance.id}`),
  });
  const files = pack?.mods.filter((m) => needsFile(m, choices)) ?? [];
  const missing = [
    !plan.name ? "Give the server a name." : nameProblem(plan.name, taken),
    contents.isPending ? "Wait until the pack is read." : !pack ? "Go back and choose another version." : files.length > 0 ? `Add the ${files.length === 1 ? "file" : "files"} of ${files.map((m) => m.name).join(", ")}, or leave ${files.length === 1 ? "it" : "them"} out.` : null,
    placeProblem(placement.data, hostId),
    badNames([...playerNames(whitelist), ...playerNames(operators)]).length > 0 ? "Correct the player names." : null,
    null,
  ][step] ?? null;
  const { guard, notice } = useMissing(missing, step);
  const send = guard(() => (step < steps.length - 1 ? next() : deploy.mutate()));
  const fields = { plan: shown, onChange: setPlan };

  return (
    <Page title="New server from a modpack" parent={parent} description={pack && <><TextLink to={pack.url}>{pack.name}</TextLink>{` ${pack.version_name}, for ${softwareNames[pack.software]} ${pack.minecraft_version}`}</>}>
      <WizardSteps steps={steps} current={step} />
      <Section>
        <Form onSubmit={send}>
          {step === 0 && (
            <>
              <SelectField label="Version" value={versionId} onChange={(v) => { setVersionId(v); setChoices(noChoices); setPlan({ ...plan, memory: null }); }} required
                options={versions.map((v) => ({ value: v.version_id, label: versionLabel(v), disabled: v.problem !== null }))} />
              <TextField label="Name" value={plan.name} onChange={(name) => setPlan({ ...plan, name })} error={nameProblem(plan.name, taken)} hint="Small letters, digits and dashes, such as survival" maxLength={40} required />
            </>
          )}
          {step === 1 && (contents.isPending ? <Loading label="Reading the pack. A large one takes a moment" />
            : pack ? <Mods pack={pack} choices={choices} onChange={setChoices} /> : <Notice tone="bad" title="This version cannot be installed">{messageOf(contents.error)}</Notice>)}
          {step === 2 && pack && (
            <>
              <JoinFields {...fields} kind="server" />
              <ResourceFields {...fields} />
              <Text tone="muted" size="small">Modpacks need more memory than other servers. The number above suits this many mods.</Text>
              <HostField plan={shown} hostId={hostId} onHost={setHostId} diskMb={pack.disk_mb} />
            </>
          )}
          {step === 3 && (
            <>
              <GameFields value={plan.settings} onChange={(settings) => setPlan({ ...plan, settings })} kind="server" deployed={false} />
              <PlayerFields whitelist={whitelist} onWhitelist={setWhitelist} operators={operators} onOperators={setOperators} />
            </>
          )}
          {step === 4 && pack && (
            <Stack>
              <Summary plan={shown} template={{ name: `${pack.name} ${pack.version_name}`, memory_mb: pack.memory_mb }} label="Modpack" host={hosts.data?.find((h) => h.id === hostId)?.name ?? ""} proxy={instances.data?.find((i) => i.id === plan.proxyId)?.name} />
              <Notice title="Players need the same pack">{`They have to install ${pack.name} ${pack.version_name} in their own game before they can join.`}</Notice>
              {pack.new_image && <Text tone="muted" size="small">{`This pack needs another version of Java. Its image ${pack.image} is added to the approved images.`}</Text>}
              <Text tone="muted" size="small">Mods have full control of their server. Only install packs that you trust.</Text>
              <EulaField {...fields} />
              {deploy.error && <Notice tone="bad">{messageOf(deploy.error)}</Notice>}
            </Stack>
          )}
          {notice}
          <FormActions>
            {step > 0 ? <Button onClick={back}>Back</Button> : <LinkButton to="/modpacks">Cancel</LinkButton>}
            <Button submit kind="primary" busy={deploy.isPending}>{step === steps.length - 1 ? "Deploy" : "Continue"}</Button>
          </FormActions>
        </Form>
      </Section>
    </Page>
  );
}

function Mods({ pack, choices, onChange }: { pack: Contents; choices: Choices; onChange: (update: (c: Choices) => Choices) => void }) {
  const byHand = pack.mods.filter((m) => m.manual_url);
  const without = pack.mods.filter((m) => m.reason === "client_only");
  const missing = pack.mods.filter((m) => needsFile(m, choices)).length;
  const set = (m: Mod, on: boolean) => onChange((c) => ({ ...c, on: { ...c.on, [keyOf(m)]: on } }));
  return (
    <Stack gap="loose">
      <Text>
        {`The server gets ${count(pack.mods.filter((m) => isOn(m, choices)).length, "mod")}.`}
        {without.length > 0 && ` ${count(without.length, "mod")} only ${without.length === 1 ? "works" : "work"} in the game itself, so ${without.length === 1 ? "it is" : "they are"} left out.`}
      </Text>
      {byHand.length > 0 && (
        <Notice tone={missing > 0 ? "warn" : "good"} title={missing > 0 ? `${count(missing, "mod")} to download by hand` : "All files are here"}>
          The platform may not download these. Get exactly the named file from its page and add it here, or leave the mod out.
        </Notice>
      )}
      {byHand.map((m) => <ByHand key={keyOf(m)} mod={m} on={isOn(m, choices)} done={!!choices.files[keyOf(m)]} onLeave={(leave) => set(m, !leave)} onFile={(sha) => onChange((c) => ({ ...c, files: { ...c.files, [keyOf(m)]: sha } }))} />)}
      <DataTable label="Mods" rows={pack.mods} rowKey={keyOf} empty={<EmptyState title="This pack has no mods" />}
        columns={[
          {
            header: "Name",
            cell: (m) => (
              <Stack gap="none">
                {m.url ? <TextLink to={m.url}>{m.name}</TextLink> : <Text strong>{m.name}</Text>}
                {m.reason === "client_only" && <Text tone="muted" size="small">Only works in the game itself</Text>}
              </Stack>
            ),
          },
          { header: "Size", numeric: true, cell: (m) => (m.size_bytes > 0 ? bytes(m.size_bytes) : "") },
          { header: "Install", cell: (m) => <SwitchField hideLabel label={`Install ${m.name}`} checked={isOn(m, choices)} onChange={(on) => set(m, on)} /> },
        ]} />
    </Stack>
  );
}

function ByHand({ mod, on, done, onLeave, onFile }: { mod: Mod; on: boolean; done: boolean; onLeave: (leave: boolean) => void; onFile: (sha256: string) => void }) {
  const [file, setFile] = useState<File | null>(null);
  const upload = useAction(async (chosen: File) => {
    const stored = await call(api.POST("/plugin-uploads", {
      params: { query: { file_name: mod.file_name } }, body: chosen as unknown as string, bodySerializer: (b) => b as unknown as BodyInit, headers: { "Content-Type": "application/octet-stream" },
    }));
    onFile(stored.version_id);
  }, { quiet: true });
  if (!on) return <Text>{`${mod.name} is left out. `}<Button small kind="quiet" label={`Install ${mod.name} after all`} onClick={() => onLeave(false)}>Install it after all</Button></Text>;
  return (
    <Stack gap="tight">
      <FileField label={mod.name} accept=".jar" file={file} disabled={upload.isPending} onChange={(f) => { setFile(f); if (f) upload.mutate(f); }}
        hint={upload.isPending ? "Uploading" : done ? "Uploaded" : <><TextLink to={mod.manual_url!}>Open its page</TextLink>{` to get ${mod.file_name}`}</>} />
      {upload.error && <Notice tone="bad">{messageOf(upload.error)}</Notice>}
      {!done && <FormActions><Button small label={`Leave ${mod.name} out`} onClick={() => onLeave(true)}>Leave it out</Button></FormActions>}
    </Stack>
  );
}
