import { useQuery } from "@tanstack/react-query";
import { useNavigate, useParams, useSearchParams } from "react-router";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, CheckboxField, EmptyState, Form, FormActions, LinkButton, Loading, Notice, Page, Section, SelectField, Stack, Text, TextLink, useMissing } from "@/components";
import { useKept } from "../drafts";
import { QueryView } from "../QueryView";
import { WarningFields, whoIsOn } from "../servers/ServerActions";
import { changesFor, choicesFor, firstChoice, fitHints, needsChoice, type Choice, type Fit } from "../updates/plan";
import { byChange, curseforgePacks, filesProblem, firstVersion, keyOf, modsRequest, needsOf, needsProblem, noChoices, targetOf, versionLabel, type Needs } from "./choices";
import { Mods, ServerPackNeeds } from "./ModpackPage";
import { Reading, Sending, useServerPack } from "./ServerPackPage";

type Instance = Schema["Instance"];
type Pack = NonNullable<Schema["InstancePlugins"]["modpack"]>;

/** Moves a server to another version of the modpack that it was made from. */
export function ModpackUpdatePage() {
  const { id } = useParams() as { id: string };
  const instance = useQuery(queries.instance(id));
  const pack = useQuery({ ...queries.plugins(id), select: (p) => p.modpack });
  const i = instance.data;
  return (
    <Page title={i ? `Update the modpack of ${i.name}` : "Update the modpack"} parent={{ to: `/servers/${id}/plugins`, label: i?.name ?? "Server" }}
      description={pack.data ? `It runs ${[pack.data.name ?? "a modpack", pack.data.version_name].filter(Boolean).join(" ")} now.` : undefined}>
      <QueryView query={instance}>
        {(server) => (
          <QueryView query={pack}>
            {(have) => !have
              ? <Section><EmptyState title="This server was not made from a modpack" actions={<LinkButton to={`/servers/${id}`}>Open the server</LinkButton>} /></Section>
              : have.source === "upload" ? <FromFile instance={server} /> : <FromSite instance={server} have={have} />}
          </QueryView>
        )}
      </QueryView>
    </Page>
  );
}

function FromSite({ instance, have }: { instance: Instance; have: Pack }) {
  const versions = useQuery({
    queryKey: ["instance", instance.id, "modpack-versions"],
    queryFn: async () => (await call(api.GET("/instances/{id}/modpack-versions", { params: { path: { id: instance.id } } }))).items,
  });
  return (
    <QueryView query={versions}>
      {(list) => firstVersion(list)
        ? <Update key={have.version_id} instance={instance} versions={list} />
        : (
          <Section>
            <EmptyState title={list.length === 0 ? "This is the newest version of the pack" : "No newer version can run on this server"} actions={have.url && <LinkButton to={have.url}>Open its page</LinkButton>}>
              {list.length === 0 ? "New versions appear here and on the page Updates." : `The newer ones, such as ${list[0]!.name}, are made for another loader. Their worlds and settings do not carry over, so make a new server from one of them.`}
            </EmptyState>
          </Section>
        )}
    </QueryView>
  );
}

function FromFile({ instance }: { instance: Instance }) {
  const [address] = useSearchParams();
  const id = address.get("id");
  const info = useServerPack(id);
  const uploads = useMay("admin");
  const page = `/servers/${instance.id}/modpack`;
  if (!uploads) return <Section><EmptyState title="Ask an Admin to update this modpack">This server was made from a file, and only an Admin of all servers can upload the newer one.</EmptyState></Section>;
  if (info.data) return <Update key={id} instance={instance} versions={[]} file={{ id: id!, name: address.get("name") ?? "Server pack.zip", info: info.data }} />;
  if (id) return <Reading error={info.error} another={page} />;
  return (
    <Stack gap="loose">
      <Notice title="Get the newer server pack first" actions={<LinkButton small to={curseforgePacks}>Browse CurseForge</LinkButton>}>
        This server was made from a file, so nobody tells CraftMatrix about new versions. Download the server pack of the version that you want, and choose it here. Take the same modpack, because the world needs its mods.
      </Notice>
      <Sending place={`server pack ${instance.id}`} page={page} cancel={`/servers/${instance.id}/plugins`} />
    </Stack>
  );
}

function Update({ instance: i, versions, file }: { instance: Instance; versions: Schema["ModpackVersion"][]; file?: { id: string; name: string; info: Schema["ModpackFileInfo"] } }) {
  const navigate = useNavigate();
  const first = file?.id ?? firstVersion(versions)!.version_id;
  const form = useKept(`modpack update ${i.id} ${file?.id ?? ""}`, () => ({
    versionId: first, needs: file ? { ...needsOf(file.info), software: file.info.software ?? (i.software === "fabric" ? "fabric" : "forge") } as Needs : null,
    choices: noChoices, picked: {} as Record<string, Choice>, upgrade: false, seconds: 30 as number | null, message: "",
  }));
  const { set } = form;
  const { needs, choices, picked, upgrade, seconds, message } = form.value;
  // The version may be gone when the person comes back.
  const versionId = file || versions.some((v) => v.version_id === form.value.versionId) ? form.value.versionId : first;
  const asked = needs && needsProblem(needs);
  const target = file && needs ? { project_id: file.name, ...targetOf(needs) } : {};
  const check = useQuery({
    queryKey: ["instance", i.id, "modpack-update", versionId, target],
    queryFn: () => call(api.GET("/instances/{id}/modpack-update", { params: { path: { id: i.id }, query: { version_id: versionId, ...target } } })),
    enabled: !asked, staleTime: Infinity, gcTime: 0, retry: false,
  });
  const plan = asked ? undefined : check.data;
  const own = plan?.plugins ?? [];
  const choice = (p: Fit) => picked[keyOf(p)] ?? firstChoice(p, true);
  const stuck = own.filter((p) => p.locked && p.fit === "missing");
  const open = own.filter((p) => needsChoice(p) && !stuck.includes(p));
  const stopped = i.state === "stopped";
  const run = useAction(() => call(api.POST("/instances/{id}/modpack-update", {
    params: { path: { id: i.id } },
    body: {
      version_id: versionId, ...target, ...modsRequest(plan!.mods, choices), plugin_changes: changesFor(own, choice), accept_world_upgrade: upgrade && plan!.upgrades_world,
      warning_seconds: seconds ?? 0, ...(message ? { message } : {}),
    },
  })), {
    quiet: true, changes: [["instances"], ["instance", i.id], ["jobs"], ["backups"]],
    onSuccess: (batch) => {
      form.finish();
      void navigate(`/activity/batches/${batch.id}`);
    },
  });
  const { guard, notice } = useMissing(
    asked ? asked : check.isPending ? "Wait until the pack is read." : !plan ? "Choose another version. This one cannot be installed."
      : stuck.length > 0 ? "Choose another version, or wait for the mod." : i.active_job_id ? "Wait until the other job on this server ends." : filesProblem(plan.mods, choices));
  const label = plan && [plan.name, plan.version_name].filter(Boolean).join(" ");
  return (
    <Section>
      {form.notice}
      <Form onSubmit={guard(() => run.mutate())}>
        {file
          ? <><Text strong>{file.name}</Text><ServerPackNeeds info={file.info} value={needs!} onChange={(next) => set({ needs: next })} /></>
          : <SelectField label="New version" value={versionId} onChange={(v) => set({ versionId: v, choices: noChoices, picked: {}, upgrade: false })} required
            options={versions.map((v) => ({ value: v.version_id, label: versionLabel(v), disabled: v.problem !== null }))} />}
        {!asked && check.isPending && <Loading label="Reading the pack. A large one takes a moment" />}
        {!asked && check.isError && <Notice tone="bad" title="This version cannot be installed">{messageOf(check.error)}</Notice>}
        {plan && (
          <>
            {plan.url && <Text tone="muted" size="small">Read on <TextLink to={plan.url}>its page</TextLink> what changes, and whether old worlds still work.</Text>}
            {stuck.map((p) => <Notice key={keyOf(p)} tone="bad" title={`${p.name} is not ready`}>{`The proxy needs this mod, and it has no version for Minecraft ${plan.minecraft_version} yet. Choose another version, or wait.`}</Notice>)}
            <Mods mods={byChange(plan.mods)} choices={choices} onChange={(update) => set((now) => ({ choices: update(now.choices) }))} update />
            {plan.removed.length > 0 && <Notice tone="warn" title="Not in this version any more">{`${names(plan.removed)}. The server loses ${plan.removed.length === 1 ? "it" : "them"}, and what ${plan.removed.length === 1 ? "it" : "they"} added to the world.`}</Notice>}
            {plan.replaced.length > 0 && <Text>{`${names(plan.replaced)} ${plan.replaced.length === 1 ? "was added by hand and is" : "were added by hand and are"} now part of the pack, which takes over.`}</Text>}
            {open.map((p) => <SelectField key={keyOf(p)} label={p.name} value={choice(p)} onChange={(c) => set({ picked: { ...picked, [keyOf(p)]: c } })} hint={fitHints[p.fit]} options={choicesFor(p)} />)}
            {plan.upgrades_world && <CheckboxField label={`Upgrade the world to Minecraft ${plan.minecraft_version}`} hint="The upgrade itself cannot be undone, but the backup from before can be restored." checked={upgrade} onChange={(on) => set({ upgrade: on })} required />}
            <Notice title="A backup comes first">
              {`Everything is downloaded ${stopped ? "first. Then the server" : "while the server still runs. Then it stops, and"} is backed up and updated, which takes longer for a big world. ${stopped ? "" : `${whoIsOn(i, "stops")} `}If the new version does not start, everything goes back to how it was. The backup is kept for 7 days.${stopped ? " The server runs afterwards." : ""}`}
              {plan.new_image && " This version also brings a newer Java, which is installed with it."}
            </Notice>
            <Text tone="muted" size="small">The world, players and mods that you added stay. So do settings files that you edited, unless the new version changes the same file. Yours is then kept in the folder before-modpack-update.</Text>
            {!stopped && <WarningFields seconds={seconds} onSeconds={(n) => set({ seconds: n })} message={message} onMessage={(text) => set({ message: text })} />}
            <Notice title="Players need the same version">{`They have to update ${plan.version_name ? `to ${label}` : "the modpack"} in their own game, or they cannot join any more.`}</Notice>
          </>
        )}
        {run.error && <Notice tone="bad">{messageOf(run.error)}</Notice>}
        {notice}
        <FormActions>
          <LinkButton to={`/servers/${i.id}/plugins`} onClick={form.finish}>Cancel</LinkButton>
          <Button submit kind="primary" busy={run.isPending}>{plan?.version_name ? `Update to ${plan.version_name}` : "Update"}</Button>
        </FormActions>
      </Form>
    </Section>
  );
}

const names = (list: { name: string }[]) => list.map((m) => m.name).join(", ");
