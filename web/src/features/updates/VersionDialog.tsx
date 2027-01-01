import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useNavigate } from "react-router";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { CheckboxField, ConfirmDialog, Dialog, Loading, Notice, SelectField, Stack, Text, TextLink } from "@/components";
import { count } from "@/lib/format";
import { whoIsOn, WarningFields } from "../servers/ServerActions";
import { software, softwareNames } from "../words";
import { changesFor, choicesFor, firstChoice, needsChoice, type Choice, type Fit } from "./plan";

type Instance = Schema["Instance"];

const key = (p: Pick<Fit, "source" | "project_id">) => `${p.source} ${p.project_id}`;

/** Moves a server to a newer Minecraft version, together with its plugins. */
export function VersionDialog({ instance: i, onClose }: { instance: Instance; onClose: () => void }) {
  const versions = useQuery(queries.versions(i.id));
  const title = `Change the version of ${i.name}`;
  if (versions.isPending) return <Dialog title={title} onClose={onClose}><Loading label="Reading the versions" /></Dialog>;
  if (versions.isError) return <Dialog title={title} onClose={onClose}><Notice tone="bad" title="The versions could not be read">{messageOf(versions.error)}</Notice></Dialog>;
  if (versions.data.length === 0) {
    return (
      <Dialog title={title} onClose={onClose}>
        <Stack><Text>{`There is nothing newer than ${software(i)}.`}</Text><GoBack instance={i} /></Stack>
      </Dialog>
    );
  }
  return <Pick instance={i} title={title} versions={versions.data} onClose={onClose} />;
}

function GoBack({ instance: i }: { instance: Instance }) {
  return <Text tone="muted" size="small">A world cannot go to an older version. To go back, restore a backup from that version on the <TextLink to={`/servers/${i.id}/backups`}>Backups tab</TextLink>.</Text>;
}

function Pick({ instance: i, title, versions, onClose }: { instance: Instance; title: string; versions: Schema["GameVersion"][]; onClose: () => void }) {
  const navigate = useNavigate();
  const [version, setVersion] = useState((versions.find((v) => v.stable) ?? versions[0]!).version);
  const [picked, setPicked] = useState<Record<string, Choice>>({});
  const [upgrade, setUpgrade] = useState(false);
  const [seconds, setSeconds] = useState<number | null>(30);
  const [message, setMessage] = useState("");
  const check = useQuery(queries.versionCheck(i.id, version));
  const mods = i.software === "fabric" || i.software === "forge";
  const word = mods ? "mod" : "plugin";
  const all = check.data?.plugins ?? [];
  const open = all.filter(needsChoice);
  const choice = (p: Fit) => picked[key(p)] ?? firstChoice(p, mods);
  const stuck = all.filter((p) => p.locked && p.fit === "missing");
  const stopped = i.state === "stopped";
  const run = useAction(() => call(api.PUT("/instances/{id}/version", {
    params: { path: { id: i.id } },
    body: { minecraft_version: version, accept_world_upgrade: upgrade, plugin_changes: changesFor(all, choice), warning_seconds: seconds ?? 0, ...(message ? { message } : {}) },
  })), { quiet: true, changes: [["instances"], ["instance", i.id], ["jobs"], ["backups"]], onSuccess: (batch) => void navigate(`/activity/batches/${batch.id}`) });
  return (
    <ConfirmDialog title={title} action={`Change to ${version}`} wide busy={run.isPending} error={messageOf(run.error)} onClose={onClose} onConfirm={() => run.mutate()}
      missing={stuck.length > 0 ? "Choose another version, or wait for the mod." : check.isError ? "Choose another version. This one could not be checked." : !check.data ? "Wait until the version is checked." : null} description={`It runs ${software(i)} now.`}>
      <SelectField label="New version" value={version} onChange={(v) => { setVersion(v); setPicked({}); }} required
        options={versions.map((v) => ({ value: v.version, label: v.stable ? `Minecraft ${v.version}` : `Minecraft ${v.version}, test builds only` }))} />
      {versions.find((v) => v.version === version)?.stable === false && <Notice tone="warn" title="Not finished yet">{`${softwareNames[i.software]} has only test builds for this version. Expect problems.`}</Notice>}
      {check.isPending && <Loading label={i.software === "bedrock" ? "Checking the version" : `Checking the ${word}s and the Java version`} />}
      {check.isError && <Notice tone="bad" title="This version could not be checked">{messageOf(check.error)}</Notice>}
      {stuck.map((p) => <Notice key={key(p)} tone="bad" title={`${p.name} is not ready`}>The proxy needs this mod, and it has no version for Minecraft {version} yet. Choose another version, or wait.</Notice>)}
      {check.data && all.length > open.length && <Text>{open.length === 0 ? `All ${count(all.length, word)} can stay as they are.` : `${count(all.length - open.length, word)} can stay as ${all.length - open.length === 1 ? "it is" : "they are"}.`}</Text>}
      {open.filter((p) => !stuck.includes(p)).map((p) => (
        <SelectField key={key(p)} label={p.name} value={choice(p)} onChange={(c) => setPicked({ ...picked, [key(p)]: c })} hint={hints[p.fit]} options={choicesFor(p)} />
      ))}
      <CheckboxField label={`Upgrade the world to Minecraft ${version}`} hint="The upgrade itself cannot be undone, but the backup from before can be restored." checked={upgrade} onChange={setUpgrade} required />
      <Notice title="A backup comes first">
        {`${stopped ? "" : `${whoIsOn(i, "stops")} `}The server stays down while it is backed up and upgraded, which takes longer for a big world. If the new version does not start, everything goes back to how it was. The backup is kept for 7 days.${stopped ? " The server runs afterwards." : ""}`}
        {check.data?.new_image && " This version also brings a newer Java, which is installed with it."}
      </Notice>
      {!stopped && <WarningFields seconds={seconds} onSeconds={setSeconds} message={message} onMessage={setMessage} />}
      <GoBack instance={i} />
    </ConfirmDialog>
  );
}

const hints: Record<Fit["fit"], string | undefined> = {
  fits: undefined,
  update: "The installed version does not run there, but a newer one does.",
  missing: "No version says that it runs there. It may still work.",
  unknown: "Nobody can tell whether it runs there. Check its own page.",
};
