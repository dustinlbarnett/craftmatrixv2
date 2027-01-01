import { useState } from "react";
import { api, call, messageOf, postFile, useAction, type Schema } from "@/api";
import { useMay, useMayOn } from "@/app/session";
import { Button, CheckboxField, DataTable, FileField, FormActions, IconButton, Notice, SelectField, Stack, Text, TextField, TextLink } from "@/components";
import { bytes } from "@/lib/format";
import { useSending } from "../sending";
import { curseforge, fileProblem, fresh, largest, linkProblem, mcpedl, namesOf } from "./addons";

type AddonFile = Schema["AddonFile"];

export const linkHint = "A direct link to the file, not to a page about it";

/** The sites that have add-ons but do not let programs take them. */
export const Sites = () => <><TextLink to={curseforge}>CurseForge</TextLink> or <TextLink to={mcpedl}>MCPEDL</TextLink></>;

/** Asks which Bedrock server gets an add-on. */
export function ServerField({ servers, value, onChange }: { servers: Schema["Instance"][]; value: string; onChange: (id: string) => void }) {
  const deploys = useMay("admin");
  const mayOn = useMayOn();
  const options = [...servers.filter((s) => mayOn("admin", s.id)).map((s) => ({ value: s.id, label: s.name })), ...(deploys ? [{ value: fresh, label: "A new Bedrock server" }] : [])];
  return <SelectField label="Server" value={options.some((o) => o.value === value) ? value : ""} onChange={onChange} placeholder="Choose a Bedrock server" required options={options} />;
}

/** Add-ons for a server that does not exist yet. The control plane keeps the files until then. */
export function AddonFields({ place, files, onFiles, beta, onBeta, link, onLink }: {
  /** Names the upload. */ place: string; files: AddonFile[]; onFiles: (change: (files: AddonFile[]) => AddonFile[]) => void; beta: boolean; onBeta: (beta: boolean) => void; link: string; onLink: (link: string) => void;
}) {
  const [problem, setProblem] = useState<string | null>(null);
  const sending = useSending(place);
  const keep = (file: AddonFile) => onFiles((all) => [...all.filter((f) => f.sha256 !== file.sha256), file]);
  const upload = useAction((file: File) => sending.send(file, (o) => postFile("/addon-files", file, { query: { file_name: file.name }, ...o }), `${file.name} is uploaded.`), { quiet: true, onSuccess: keep });
  const fetch = useAction(() => call(api.POST("/addon-file-downloads", { body: { url: link.trim() } })), { quiet: true, onSuccess: (file) => { keep(file); onLink(""); } });
  const busy = sending.busy || fetch.isPending;
  const full = files.length >= 10;
  const need = files.filter((f) => f.needs_beta_apis);
  const error = problem ?? messageOf(fetch.error);
  const start = () => { setProblem(null); sending.forget(); fetch.reset(); };
  return (
    <Stack>
      {files.length > 0 && (
        <DataTable label="Add-ons for the new server" rows={files} rowKey={(f) => f.sha256} columns={[
          { header: "Add-on", cell: (f) => <Stack gap="none"><Text strong>{f.name}</Text><Text tone="muted" size="small">{`${f.file_name}, ${bytes(f.size_bytes)}`}</Text></Stack> },
          { header: "Version", cell: (f) => f.version },
          { header: "Actions", actions: true, cell: (f) => <IconButton icon="remove" label={`Leave out ${f.name}`} onClick={() => onFiles((all) => all.filter((x) => x.sha256 !== f.sha256))} /> },
        ]} />
      )}
      {full ? <Text tone="muted" size="small">These are as many as a new server can start with. Add more later on its page Add-ons.</Text> : (
        <>
          <FileField label={files.length > 0 ? "Another add-on file" : "Add-on file (optional)"} accept=".mcaddon,.mcpack,.zip" file={null} disabled={busy}
            onChange={(file) => {
              if (!file) return;
              start();
              const wrong = fileProblem(file);
              if (wrong) setProblem(wrong);
              else upload.mutate(file);
            }}
            hint={<>A .mcaddon, .mcpack or .zip file up to {largest}, for example from <Sites />. Only use files you trust</>} />
          <TextField label="Or a link to the file" value={link} onChange={onLink} error={linkProblem(link)} hint={linkHint} placeholder="https://" maxLength={2000} disabled={busy} optional />
          {link.trim() !== "" && <FormActions><Button icon="import" busy={fetch.isPending} disabled={busy || linkProblem(link) !== null} onClick={() => { start(); fetch.mutate(undefined); }}>Add from link</Button></FormActions>}
        </>
      )}
      {sending.notice}
      {error && <Notice tone="bad">{error}</Notice>}
      {files.length > 0 && <CheckboxField label="Turn on Beta APIs" checked={beta} onChange={onBeta} hint={need.length > 0 ? `${namesOf(need)} ${need.length === 1 ? "needs" : "need"} this experiment of Minecraft` : "An experiment of Minecraft that the scripts of some add-ons need. Yours do not ask for it"} />}
      {files.length > 0 && beta && <Notice tone="warn" title="Beta APIs cannot be turned off again">Minecraft marks the world for good, and players get no achievements in it.</Notice>}
    </Stack>
  );
}
