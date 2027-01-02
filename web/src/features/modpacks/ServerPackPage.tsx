import { useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { useNavigate, useSearchParams } from "react-router";
import { api, call, messageOf, useAction } from "@/api";
import { Button, EmptyState, FileField, LinkButton, Loading, Notice, Page, Progress, Row, Section, Stack, Text } from "@/components";
import { bytes } from "@/lib/format";
import { receive } from "@/lib/handed";
import { hint, useUpload } from "../deploy/upload";
import { curseforgePacks, packProblem } from "./choices";
import { Wizard } from "./ModpackPage";

const parent = { to: "/browse/modpacks", label: "Modpacks" };

/** Makes a new server from a server pack that a person has downloaded. Once it is uploaded, the address says which one it is. */
export function ServerPackPage() {
  const [address] = useSearchParams();
  const id = address.get("id");
  const name = address.get("name") ?? "Server pack.zip";
  const info = useServerPack(id);
  if (info.data) return <Wizard key={id} from={{ source: "upload", id: name, fileId: id!, info: info.data }} />;
  return (
    <Page title="New server from a modpack" parent={parent} description={id ? name : undefined}>
      {!id ? <Sending place="server pack" page="/browse/modpacks/upload" cancel="/browse/modpacks" /> : <Reading error={info.error} another="/browse/modpacks" />}
    </Page>
  );
}

/** What an uploaded server pack says about itself. */
export const useServerPack = (id: string | null) => useQuery({
  queryKey: ["modpacks", "file", id],
  queryFn: () => call(api.GET("/modpack-files/{id}", { params: { path: { id: id! } } })),
  enabled: id !== null, staleTime: Infinity, gcTime: 0, retry: false,
});

/** Stands in for a server pack that is not read yet, or cannot be. */
export function Reading({ error, another }: { error: Error | null; another: string }) {
  if (!error) return <Section><Loading label="Reading the pack" /></Section>;
  return (
    <Section>
      <EmptyState title="This file cannot be used" actions={<><LinkButton to={curseforgePacks}>Browse CurseForge</LinkButton><LinkButton kind="primary" to={another}>Choose another file</LinkButton></>}>
        {messageOf(error)}
      </EmptyState>
    </Section>
  );
}

/** Uploads a server pack, and then opens `page` with its id and name. */
export function Sending({ place, page, cancel }: { place: string; page: string; cancel: string }) {
  const navigate = useNavigate();
  const upload = useUpload(place);
  const { now } = upload;
  const [file, setFile] = useState<File | null>(null);
  const create = useAction((chosen: File) => call(api.POST("/modpack-files", { body: { file_name: chosen.name, size_bytes: chosen.size } })), {
    quiet: true,
    onSuccess: (to, chosen) => upload.send(chosen, to, `${page}?${new URLSearchParams({ id: to.id, name: chosen.name })}`),
  });
  const problem = file && packProblem(file);
  const start = (chosen: File | null) => {
    setFile(chosen);
    if (chosen && !packProblem(chosen)) create.mutate(chosen);
  };
  useEffect(() => receive(/\.zip$/i, (files) => start(files.at(-1)!)), []); // eslint-disable-line react-hooks/exhaustive-deps
  const sent = now?.state === "sent";
  useEffect(() => {
    if (!now || !sent) return;
    now.stop();
    void navigate(now.page, { replace: true });
  }, [sent]); // eslint-disable-line react-hooks/exhaustive-deps
  if (!now && !create.isPending) return (
    <Section>
      <Stack>
        <FileField label="Server pack that you downloaded" accept=".zip" file={null} onChange={start} hint="A .zip file up to 2 GB, with the mods inside" />
        {(problem || create.error) && <Notice tone="bad">{problem || messageOf(create.error)}</Notice>}
      </Stack>
    </Section>
  );
  return (
    <Section title={`Upload ${now?.name ?? file?.name}`}>
      <Stack>
        {now ? <Progress label={`${bytes(now.sent)} of ${bytes(now.size)}`} value={(now.sent / now.size) * 100} /> : <Loading label="Starting the upload" />}
        <Text tone="muted">{hint}</Text>
        {now?.error && <Notice tone="warn" title="The upload is paused">{now.error}</Notice>}
        <Row spread>
          <LinkButton to={cancel} onClick={now?.stop}>Cancel</LinkButton>
          {now?.state === "sending" && <Button icon="pause" onClick={upload.pause}>Pause</Button>}
          {now?.state === "paused" && <Button kind="primary" onClick={upload.resume}>Resume</Button>}
        </Row>
      </Stack>
    </Section>
  );
}
