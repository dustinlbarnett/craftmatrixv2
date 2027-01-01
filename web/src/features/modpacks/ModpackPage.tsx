import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useLocation, useNavigate, useParams, useSearchParams } from "react-router";
import { api, call, codeOf, messageOf, postFile, queries, useAction, type Schema } from "@/api";
import { Button, Picked, DataTable, EmptyState, FieldRow, FileField, Form, FormActions, LinkButton, Loading, Notice, Page, Section, SelectField, Stack, SwitchField, Text, TextField, TextLink, WizardSteps, useMissing } from "@/components";
import { bytes, count } from "@/lib/format";
import { isRelease } from "@/lib/version";
import { QueryView } from "../QueryView";
import { Summary } from "../deploy/DeployPage";
import { EulaField, HostField, JoinFields, PlayerFields, ResourceFields, placeProblem, usePlacement } from "../deploy/PlanFields";
import { useSteps } from "../deploy/useSteps";
import { badNames, emptyPlan, nameProblem, playerNames, toServer, withAccess, type Plan } from "../deploy/plan";
import { useKept } from "../drafts";
import { KeyDialog } from "../plugins/sources";
import { useSending } from "../sending";
import { GameFields } from "../servers/GameFields";
import { softwareNames } from "../words";
import { firstVersion, isOn, keyOf, modsRequest, needsFile, noChoices, versionLabel, type Choices, type Mod } from "./choices";

type Source = Schema["ModpackSource"];
type FileInfo = Schema["ModpackFileInfo"];
type Contents = Schema["ModpackContents"];
const steps = ["Version", "Mods", "Access and host", "Settings", "Review"];

/** The section of the page Browse that led here. */
function useParent() {
  const [address] = useSearchParams();
  return address.get("from") === "servers" ? { to: "/browse/servers", label: "Servers to start from" } : { to: "/browse/modpacks", label: "Modpacks" };
}

/** Makes a new server from a modpack. */
export function ModpackPage() {
  const parent = useParent();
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
        ? <Wizard key={`${source} ${id}`} from={{ source, id, versions: versions.data }} />
        : (
          <Page title="New server from a modpack" parent={parent}>
            <QueryView query={versions}>
              {(list) => (
                <Section>
                  <EmptyState title="No version of this pack can run here" actions={<LinkButton to={parent.to} kind="primary">Choose another</LinkButton>}>
                    {list.length === 0 ? "It has no files yet." : "Only packs for Fabric, Forge and NeoForge can, from Minecraft 1.13 for Fabric and 1.14 for Forge."}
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

/** A pack from a site, or the server pack that a person has uploaded. */
type From = { source: Source; id: string; versions: Schema["ModpackVersion"][] } | { source: "upload"; id: string; fileId: string; info: FileInfo };

export function Wizard({ from }: { from: From }) {
  const parent = useParent();
  const { source, id } = from;
  const file = from.source === "upload" ? from : null;
  const versions = from.source === "upload" ? [] : from.versions;
  const navigate = useNavigate();
  const instances = useQuery(queries.instances());
  const hosts = useQuery(queries.hosts());
  const form = useKept(`modpack ${source} ${file?.fileId ?? id}`, () => ({
    versionId: file?.fileId ?? firstVersion(versions)!.version_id,
    needs: { software: file?.info.software ?? "", minecraft: file?.info.minecraft_version ?? "", loader: file?.info.loader_version ?? "" } as Needs,
    plan: emptyPlan, choices: noChoices, hostId: "", whitelist: "", operators: "", reached: 0,
  }));
  const { set } = form;
  const { needs, choices, hostId, whitelist, operators } = form.value;
  // The version may be gone when the person comes back.
  const versionId = file || versions.some((v) => v.version_id === form.value.versionId) ? form.value.versionId : firstVersion(versions)!.version_id;
  const { step, next, back } = useSteps(form.value.reached, (reached) => set({ reached }));
  const plan = withAccess(form.value.plan, instances.data);
  const target = file ? { software: needs.software || undefined, minecraft_version: needs.minecraft.trim(), loader_version: needs.loader.trim() || undefined } : {};
  const contents = useQuery({
    queryKey: ["modpacks", "contents", source, id, versionId, target],
    queryFn: () => call(api.GET("/modpacks/contents", { params: { query: { source, project_id: id, version_id: versionId, ...target } } })),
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
      ...toServer(shown, { kind: "server", memory_mb: pack!.memory_mb }), source, project_id: id, version_id: versionId, ...target, host_id: hostId,
      ...modsRequest(pack!.mods, choices), initial_whitelist: playerNames(whitelist), initial_operators: playerNames(operators),
    },
  })), {
    quiet: true, changes: [["instances"], ["hosts"], ["volumes"]],
    onSuccess: (out) => {
      form.finish();
      void navigate(out.batch ? `/activity/batches/${out.batch.id}` : `/servers/${out.instance.id}`);
    },
  });
  const files = pack?.mods.filter((m) => needsFile(m, choices)) ?? [];
  const missing = [
    file && !needs.software ? "Choose the loader." : file && !isRelease(needs.minecraft.trim()) ? "Enter the Minecraft version, such as 1.20.1." : !plan.name ? "Give the server a name." : nameProblem(plan.name, taken),
    contents.isPending ? "Wait until the pack is read." : !pack ? (file ? "Go back and check what the pack needs." : "Go back and choose another version.") : files.length > 0 ? `Add the ${files.length === 1 ? "file" : "files"} of ${files.map((m) => m.name).join(", ")}, or leave ${files.length === 1 ? "it" : "them"} out.` : null,
    placeProblem(placement.data, hostId),
    badNames([...playerNames(whitelist), ...playerNames(operators)]).length > 0 ? "Correct the player names." : null,
    null,
  ][step] ?? null;
  const { guard, notice } = useMissing(missing, step);
  const send = guard(() => (step < steps.length - 1 ? next() : deploy.mutate()));
  const setPlan = (next: Plan) => set({ plan: next });
  const fields = { plan: shown, onChange: setPlan };
  // From the list that led here. The name also comes with the contents, but those are read later.
  const shownPack = (useLocation().state as { pack?: { name: string; picture: string | null; url: string } } | null)?.pack;
  const fullName = pack ? [pack.name, pack.version_name].filter(Boolean).join(" ") : "";

  return (
    <Page title="New server from a modpack" parent={parent} description={shownPack && !file ? undefined : pack ? <>{pack.url ? <TextLink to={pack.url}>{pack.name}</TextLink> : pack.name}{`${pack.version_name && ` ${pack.version_name}`}, for ${softwareNames[pack.software]} ${pack.minecraft_version}`}</> : file ? id : undefined}>
      {shownPack && !file && <Picked title={shownPack.name} to={shownPack.url} picture={shownPack.picture} text={pack ? `${pack.version_name && `${pack.version_name}, `}for ${softwareNames[pack.software]} ${pack.minecraft_version}` : undefined} />}
      <WizardSteps steps={steps} current={step} />
      {form.notice}
      <Section>
        <Form onSubmit={send}>
          {step === 0 && (
            <>
              {file ? <ServerPackNeeds info={file.info} value={needs} onChange={(next) => set({ needs: next })} /> : <SelectField label="Version" value={versionId} onChange={(v) => set({ versionId: v, choices: noChoices, plan: { ...plan, memory: null } })} required
                options={versions.map((v) => ({ value: v.version_id, label: versionLabel(v), disabled: v.problem !== null }))} />}
              <TextField label="Name" value={plan.name} onChange={(name) => setPlan({ ...plan, name })} error={nameProblem(plan.name, taken)} hint="Small letters, digits and dashes, such as survival" maxLength={40} required />
            </>
          )}
          {step === 1 && (contents.isPending ? <Loading label="Reading the pack. A large one takes a moment" />
            : pack ? <Mods pack={pack} choices={choices} onChange={(update) => set((now) => ({ choices: update(now.choices) }))} /> : <Notice tone="bad" title="This version cannot be installed">{messageOf(contents.error)}</Notice>)}
          {step === 2 && pack && (
            <>
              <JoinFields {...fields} kind="server" />
              <ResourceFields {...fields} />
              <Text tone="muted" size="small">Modpacks need more memory than other servers. The number above suits this many mods.</Text>
              <HostField plan={shown} hostId={hostId} onHost={(h) => set({ hostId: h })} diskMb={pack.disk_mb} />
            </>
          )}
          {step === 3 && (
            <>
              <GameFields value={plan.settings} onChange={(settings) => setPlan({ ...plan, settings })} kind="server" deployed={false} />
              <PlayerFields whitelist={whitelist} onWhitelist={(text) => set({ whitelist: text })} operators={operators} onOperators={(text) => set({ operators: text })} />
            </>
          )}
          {step === 4 && pack && (
            <Stack>
              <Summary plan={shown} template={{ name: fullName, memory_mb: pack.memory_mb }} label="Modpack" host={hosts.data?.find((h) => h.id === hostId)?.name ?? ""} proxy={instances.data?.find((i) => i.id === plan.proxyId)?.name} whitelist={playerNames(whitelist)} operators={playerNames(operators)} />
              <Notice title="Players need the same pack">{file ? "They have to install the modpack that this server pack belongs to, in the same version, before they can join. The CurseForge app does that." : `They have to install ${fullName} in their own game before they can join.`}</Notice>
              {pack.new_image && <Text tone="muted" size="small">{`This pack needs another version of Java. Its image ${pack.image} is added to the approved images.`}</Text>}
              <Text tone="muted" size="small">Mods have full control of their server. Only install packs that you trust.</Text>
              <EulaField {...fields} />
              {deploy.error && <Notice tone="bad">{messageOf(deploy.error)}</Notice>}
            </Stack>
          )}
          {notice}
          <FormActions>
            {step > 0 ? <Button onClick={back}>Back</Button> : <LinkButton to={parent.to} onClick={form.finish}>Cancel</LinkButton>}
            <Button submit kind="primary" busy={deploy.isPending}>{step === steps.length - 1 ? "Deploy" : "Continue"}</Button>
          </FormActions>
        </Form>
      </Section>
    </Page>
  );
}

type Needs = { software: Schema["ModpackSoftware"] | ""; minecraft: string; loader: string };

/** What the server pack does not say itself. */
function ServerPackNeeds({ info, value, onChange }: { info: FileInfo; value: Needs; onChange: (v: Needs) => void }) {
  if (info.complete) return <Text>{`This server pack needs ${softwareNames[info.software!]} ${info.minecraft_version}, with version ${info.loader_version} of the loader.`}</Text>;
  return (
    <>
      <Notice title="Check what this pack needs">The file does not say all of it. The page of the pack on CurseForge does.</Notice>
      <FieldRow>
        <SelectField label="Loader" value={value.software} onChange={(software) => onChange({ ...value, software })} placeholder="Choose one" required options={(["neoforge", "forge", "fabric"] as const).map((s) => ({ value: s, label: softwareNames[s] }))} />
        <TextField label="Minecraft version" value={value.minecraft} onChange={(minecraft) => onChange({ ...value, minecraft })} hint="Such as 1.20.1" maxLength={20} required />
        <TextField label="Loader version" optional value={value.loader} onChange={(loader) => onChange({ ...value, loader })} hint="Empty means the newest" maxLength={64} />
      </FieldRow>
    </>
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
  const sending = useSending(`mod ${keyOf(mod)}`);
  const upload = useAction((chosen: File) => sending.send(chosen, async (o) => {
    const stored = await postFile("/plugin-uploads", chosen, { query: { file_name: mod.file_name }, ...o });
    onFile(stored.version_id);
  }), { quiet: true });
  if (!on) return <Text>{`${mod.name} is left out. `}<Button small kind="quiet" label={`Install ${mod.name} after all`} onClick={() => onLeave(false)}>Install it after all</Button></Text>;
  return (
    <Stack gap="tight">
      <FileField label={mod.name} accept=".jar" file={file} disabled={sending.busy} onChange={(f) => { setFile(f); if (f) upload.mutate(f); }}
        hint={sending.busy ? "Uploading" : done ? "Uploaded" : <><TextLink to={mod.manual_url!}>Open its page</TextLink>{` to get ${mod.file_name}`}</>} />
      {sending.notice}
      {!done && <FormActions><Button small label={`Leave ${mod.name} out`} onClick={() => onLeave(true)}>Leave it out</Button></FormActions>}
    </Stack>
  );
}
