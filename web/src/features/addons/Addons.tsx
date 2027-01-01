import { useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { useNavigate, useSearchParams } from "react-router";
import { api, call, postFile, queries, useAction, type Schema } from "@/api";
import { Button, EntryList, FileField, Form, FormActions, IconButton, Loading, Notice, Section, useToast } from "@/components";
import { bytes } from "@/lib/format";
import { receive } from "@/lib/handed";
import { useKept } from "../drafts";
import { useSending } from "../sending";
import { SiteLinks } from "../plugins/categories";
import { PlanetMinecraftLink } from "../plugins/PlanetMinecraft";
import { CurseForgeSearch } from "../plugins/CurseForgeSearch";
import { ServerField } from "./AddonFields";
import { fileProblem, fresh, largest, newBedrock, onBedrock } from "./addons";

/** Add-ons for the Bedrock server in `?server=` or for one that is chosen here. A file that is opened with the installed app comes here too. */
export function Addons() {
  const [address] = useSearchParams();
  const serverId = address.get("server");
  const instances = useQuery(queries.instances());
  const servers = onBedrock(instances.data ?? []);
  const server = servers.find((s) => s.id === serverId);
  return (
    <>
      {instances.isPending ? <Loading /> : <FromSite servers={servers} serverId={server?.id ?? null} />}
      <CurseForgeSearch of="addon" what="add-on" name="addons" to={(id) => `/browse/addons/${id}${serverId ? `?server=${serverId}` : ""}`}
        search={({ q, category, sort, cursor }) => call(api.GET("/addons", { params: { query: { q, category, sort, cursor } } }))} />
    </>
  );
}

type Chosen = { file: File; stored?: Schema["AddonFile"] };

function FromSite({ servers, serverId }: { servers: Schema["Instance"][]; serverId: string | null }) {
  const navigate = useNavigate();
  const say = useToast();
  // Some authors offer the behavior pack and the resource pack as two files.
  // They stay if the person leaves, and one for a new server is not sent twice.
  const { value: { files }, set, finish } = useKept<{ files: Chosen[] }>("addons", () => ({ files: [] }));
  const setFiles = (change: (now: Chosen[]) => Chosen[]) => set((now) => ({ files: change(now.files) }));
  const sending = useSending("addons");
  const [problem, setProblem] = useState<string | null>(null);
  const [picked, setPicked] = useState(serverId ?? (servers.length === 0 ? fresh : servers.length === 1 ? servers[0]!.id : ""));
  const server = servers.find((s) => s.id === picked);
  const add = useAction(async () => {
    const kept: Schema["AddonFile"][] = [];
    for (const { file, stored } of files) {
      const query = { file_name: file.name };
      if (server) {
        await sending.send(file, (o) => postFile("/instances/{id}/addons", file, { path: { id: server.id }, query, ...o }));
        setFiles((left) => left.filter((f) => f.file !== file)); // a second try goes on with the rest
      } else {
        const last = file === files.at(-1)!.file;
        const addon = stored ?? await sending.send(file, (o) => postFile("/addon-files", file, { query, ...o }), last ? `${file.name} is uploaded.` : undefined);
        setFiles((all) => all.map((f) => (f.file === file ? { file, stored: addon } : f)));
        kept.push(addon);
      }
    }
    return kept;
  }, {
    quiet: true, changes: [["instance", picked]],
    onSuccess: () => { if (server) say("good", `Add-on added${server.state === "running" ? ". It counts from the next restart" : ""}`); },
  });
  const busy = add.isPending || sending.busy;
  // Only leads on if the person is still here.
  const submit = () => add.mutate(undefined, {
    onSuccess: (addons) => {
      finish();
      void navigate(server ? `/servers/${server.id}/addons` : newBedrock, { state: server ? null : { addons } });
    },
  });
  const take = (more: File[]) => {
    const wrong = more.map((f) => fileProblem(f)).find(Boolean);
    setProblem(wrong ?? null);
    sending.forget();
    setFiles((all) => [...all, ...more.filter((f) => !fileProblem(f) && !all.some((x) => x.file.name === f.name && x.file.size === f.size)).map((file) => ({ file }))].slice(0, 10));
  };
  useEffect(() => receive(/\.(mcaddon|mcpack)$/i, take), []); // eslint-disable-line react-hooks/exhaustive-deps
  return (
    <>
      <Section title="1. Download an add-on" description="The sites open in a new tab, and need no key.">
        <SiteLinks of="addon" />
        <PlanetMinecraftLink of="addon" />
      </Section>
      <Section title="2. Add it to a server">
        <Form onSubmit={submit}>
          {files.length > 0 && (
            <EntryList label="Chosen files" entries={files.map(({ file: f }) => ({
              key: `${f.name} ${f.size}`, title: f.name, note: bytes(f.size),
              end: <IconButton icon="remove" label={`Leave out ${f.name}`} disabled={busy} onClick={() => { sending.forget(); setFiles((all) => all.filter((x) => x.file !== f)); }} />,
            }))} />
          )}
          <FileField label={files.length > 0 ? "Another file" : "File that you downloaded"} accept=".mcaddon,.mcpack,.zip" file={null} disabled={busy || files.length >= 10} onChange={(file) => file && take([file])}
            hint={`A .mcaddon, .mcpack or .zip file up to ${largest}. Some add-ons come as two files. Only use files you trust`} />
          {problem && <Notice tone="bad">{problem}</Notice>}
          <ServerField servers={servers} value={picked} onChange={setPicked} />
          {sending.notice}
          <FormActions><Button submit kind="primary" busy={busy} disabled={files.length === 0 || (picked !== fresh && (!server || server.active_job_id !== null))}>{picked === fresh ? "Continue" : "Add to server"}</Button></FormActions>
        </Form>
      </Section>
    </>
  );
}
