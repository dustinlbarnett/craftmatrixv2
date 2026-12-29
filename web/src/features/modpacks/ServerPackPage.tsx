import { useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { useSearchParams } from "react-router";
import { api, call, messageOf, useAction } from "@/api";
import { Button, EmptyState, FileField, LinkButton, Loading, Notice, Page, Progress, Row, Section, Stack, Text } from "@/components";
import { bytes } from "@/lib/format";
import { receive } from "@/lib/handed";
import { useUpload } from "../deploy/upload";
import { curseforgePacks, packProblem } from "./choices";
import { Wizard } from "./ModpackPage";

const parent = { to: "/browse/modpacks", label: "Modpacks" };

/** Makes a new server from a server pack that a person has downloaded. Once it is uploaded, the address says which one it is. */
export function ServerPackPage() {
  const [address, setAddress] = useSearchParams();
  const id = address.get("id");
  const name = address.get("name") ?? "Server pack.zip";
  const info = useQuery({
    queryKey: ["modpacks", "file", id],
    queryFn: () => call(api.GET("/modpack-files/{id}", { params: { path: { id: id! } } })),
    enabled: id !== null, staleTime: Infinity, gcTime: 0, retry: false,
  });
  if (info.data) return <Wizard key={id} from={{ source: "upload", id: name, fileId: id!, info: info.data }} />;
  return (
    <Page title="New server from a modpack" parent={parent} description={id ? name : undefined}>
      {!id ? <Sending onSent={(sent, file) => setAddress({ id: sent, name: file }, { replace: true })} />
        : info.error
          ? (
            <Section>
              <EmptyState title="This file cannot be used" actions={<><LinkButton to={curseforgePacks}>Browse CurseForge</LinkButton><LinkButton kind="primary" to="/browse/modpacks">Choose another file</LinkButton></>}>
                {messageOf(info.error)}
              </EmptyState>
            </Section>
          )
          : <Section><Loading label="Reading the pack" /></Section>}
    </Page>
  );
}

function Sending({ onSent }: { onSent: (id: string, name: string) => void }) {
  const upload = useUpload();
  const [file, setFile] = useState<File | null>(null);
  const [id, setId] = useState<string | null>(null);
  const create = useAction((chosen: File) => call(api.POST("/modpack-files", { body: { file_name: chosen.name, size_bytes: chosen.size } })), {
    quiet: true,
    onSuccess: (to, chosen) => {
      setId(to.id);
      upload.send(chosen, to);
    },
  });
  const problem = file && packProblem(file);
  const start = (chosen: File | null) => {
    setFile(chosen);
    if (chosen && !packProblem(chosen)) create.mutate(chosen);
  };
  useEffect(() => receive(/\.zip$/i, (files) => start(files.at(-1)!)), []); // eslint-disable-line react-hooks/exhaustive-deps
  const sent = upload.state === "sent";
  useEffect(() => { if (sent && id && file) onSent(id, file.name); }, [sent]); // eslint-disable-line react-hooks/exhaustive-deps
  if (!file || problem || create.error) return (
    <Section>
      <Stack>
        <FileField label="Server pack that you downloaded" accept=".zip" file={null} onChange={start} hint="A .zip file up to 2 GB, with the mods inside" />
        {(problem || create.error) && <Notice tone="bad">{problem || messageOf(create.error)}</Notice>}
      </Stack>
    </Section>
  );
  return (
    <Section title={`Upload ${file.name}`}>
      <Stack>
        <Progress label={`${bytes(upload.sent)} of ${bytes(file.size)}`} value={(upload.sent / file.size) * 100} />
        <Text tone="muted">Keep this page open. If the connection drops, the upload goes on where it stopped.</Text>
        {upload.error && <Notice tone="warn" title="The upload is paused">{upload.error}</Notice>}
        <Row spread>
          <LinkButton to="/browse/modpacks">Cancel</LinkButton>
          {upload.state === "sending" && <Button icon="pause" onClick={upload.pause}>Pause</Button>}
          {upload.state === "paused" && <Button kind="primary" onClick={upload.resume}>Resume</Button>}
        </Row>
      </Stack>
    </Section>
  );
}
