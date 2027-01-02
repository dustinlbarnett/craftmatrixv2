import { useState, type ReactNode } from "react";
import { useAction } from "@/api";
import { useMay } from "@/app/session";
import { Button, FileField, Form, FormActions, Notice, Section } from "@/components";
import { can, StopDialog } from "../servers/ServerActions";
import { useSending } from "../sending";
import { useServer } from "../servers/ServerPage";
import { packName } from "./files";

/** Restarts the server after a question, so that it loads what changed. */
export function RestartButton() {
  const server = useServer();
  const operator = useMay("operator", server.id);
  const [ask, setAsk] = useState(false);
  if (!operator || (!ask && !can("restart", server))) return null;
  return (
    <>
      <Button small onClick={() => setAsk(true)}>Restart now</Button>
      {ask && <StopDialog instance={server} restart onClose={() => setAsk(false)} />}
    </>
  );
}

const megabyte = 1024 * 1024;

export type UploadPackSend = (name: string, file: File, options: { onProgress: (sent: number) => void; signal: AbortSignal }) => Promise<unknown>;

/** Uploads a pack from the computer of the person. `of` says which kind. */
export function UploadPack({ of, title, description, action, limit, send, children }: {
  of: string; title: string; description: ReactNode; action: string; /** In MB. */ limit: number; send: UploadPackSend; children?: ReactNode;
}) {
  const server = useServer();
  const [file, setFile] = useState<File | null>(null);
  const sending = useSending(`${of} ${server.id}`);
  const upload = useAction((f: File) => sending.send(f, (o) => send(packName(f.name), f, o)), { quiet: true, onSuccess: () => setFile(null) });
  const problem = !file ? null
    : !/\.zip$/i.test(file.name) || packName(file.name) === ".zip" ? "Choose a .zip file with letters or digits in its name."
      : file.size > limit * megabyte ? `The file is over ${limit} MB.` : null;
  return (
    <Section title={title} description={description}>
      <Form onSubmit={() => upload.mutate(file!)}>
        {children}
        <FileField label="File" accept=".zip" file={file} disabled={sending.busy} onChange={(f) => { sending.forget(); setFile(f); }} hint={`A .zip file up to ${limit} MB`} />
        {problem && <Notice tone="bad">{problem}</Notice>}
        {sending.notice}
        <FormActions><Button submit icon="import" disabled={!file || problem !== null || server.active_job_id !== null} busy={sending.busy}>{action}</Button></FormActions>
      </Form>
    </Section>
  );
}
