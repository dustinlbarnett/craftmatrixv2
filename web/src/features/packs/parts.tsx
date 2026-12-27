import { useState, type ReactNode } from "react";
import { api, call, messageOf, useAction } from "@/api";
import { useMay } from "@/app/session";
import { Button, ConfirmDialog, FileField, Form, FormActions, Notice, Section } from "@/components";
import { whoIsOn } from "../servers/ServerActions";
import { useServer } from "../servers/ServerPage";
import { packName } from "./files";

/** Restarts the server after a question, so that it loads what changed. */
export function RestartButton() {
  const server = useServer();
  const operator = useMay("operator");
  const [ask, setAsk] = useState(false);
  const restart = useAction(() => call(api.POST("/instances/{id}/restart", { params: { path: { id: server.id } }, body: {} })), {
    quiet: true, changes: [["instance", server.id], ["instances"]], onSuccess: () => setAsk(false),
  });
  if (!operator || server.state !== "running") return null;
  return (
    <>
      <Button small onClick={() => setAsk(true)} disabled={server.active_job_id !== null}>Restart now</Button>
      {ask && <ConfirmDialog title={`Restart ${server.name}?`} action="Restart" busy={restart.isPending} error={messageOf(restart.error)} onConfirm={() => restart.mutate()} onClose={() => setAsk(false)}
        description={`${whoIsOn(server, "restarts")} The world is saved first.`} />}
    </>
  );
}

const megabyte = 1024 * 1024;

/** Uploads a pack from the computer of the person. */
export function UploadPack({ title, description, action, limit, send, children }: {
  title: string; description: ReactNode; action: string; /** In MB. */ limit: number; send: (name: string, file: File) => Promise<unknown>; children?: ReactNode;
}) {
  const server = useServer();
  const [file, setFile] = useState<File | null>(null);
  const upload = useAction((f: File) => send(packName(f.name), f), { quiet: true, onSuccess: () => setFile(null) });
  const problem = !file ? null
    : !/\.zip$/i.test(file.name) || packName(file.name) === ".zip" ? "Choose a .zip file with letters or digits in its name."
      : file.size > limit * megabyte ? `The file is over ${limit} MB.` : null;
  return (
    <Section title={title} description={description}>
      <Form onSubmit={() => upload.mutate(file!)}>
        {children}
        <FileField label="File" accept=".zip" file={file} onChange={setFile} hint={`A .zip file up to ${limit} MB`} />
        {(problem || upload.error) && <Notice tone="bad">{problem ?? messageOf(upload.error)}</Notice>}
        <FormActions><Button submit icon="import" disabled={!file || problem !== null || server.active_job_id !== null} busy={upload.isPending}>{action}</Button></FormActions>
      </Form>
    </Section>
  );
}
