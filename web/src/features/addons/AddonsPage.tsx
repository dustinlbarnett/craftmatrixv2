import { useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { useNavigate, useSearchParams } from "react-router";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { Button, EntryList, FileField, Form, FormActions, IconButton, LinkButton, Loading, Notice, Page, Section, useToast } from "@/components";
import { bytes } from "@/lib/format";
import { receive } from "@/lib/handed";
import { asFile } from "../packs/files";
import { CurseForgeSearch } from "../plugins/CurseForgeSearch";
import { ServerField } from "./AddonFields";
import { curseforge, fileProblem, fresh, largest, mcpedl, newBedrock, onBedrock } from "./addons";

/** Add-ons for the Bedrock server in `?server=` or for one that is chosen here. A file that is opened with the installed app comes here too. */
export function AddonsPage() {
  const [address] = useSearchParams();
  const serverId = address.get("server");
  const instances = useQuery(queries.instances());
  const servers = onBedrock(instances.data ?? []);
  const server = servers.find((s) => s.id === serverId);
  return (
    <Page title="Add-ons" parent={server ? { to: `/servers/${server.id}/addons`, label: `Add-ons of ${server.name}` } : { to: "/servers", label: "Servers" }}
      description={server ? `New blocks, creatures and more, for ${server.name}.` : "New blocks, creatures and more, for your Bedrock servers. Java servers use plugins and mods in their place."}>
      {instances.isPending ? <Loading /> : <FromSite servers={servers} serverId={server?.id ?? null} />}
      <CurseForgeSearch what="add-on" name="addons" to={(id) => `/addons/${id}${serverId ? `?server=${serverId}` : ""}`}
        search={({ q, sort, cursor }) => call(api.GET("/addons", { params: { query: { q, sort, cursor } } }))} />
    </Page>
  );
}

function FromSite({ servers, serverId }: { servers: Schema["Instance"][]; serverId: string | null }) {
  const navigate = useNavigate();
  const say = useToast();
  // Some authors offer the behavior pack and the resource pack as two files.
  const [files, setFiles] = useState<File[]>([]);
  const [problem, setProblem] = useState<string | null>(null);
  const [picked, setPicked] = useState(serverId ?? (servers.length === 0 ? fresh : servers.length === 1 ? servers[0]!.id : ""));
  const server = servers.find((s) => s.id === picked);
  const add = useAction(async () => {
    const kept: Schema["AddonFile"][] = [];
    for (const file of files) {
      if (server) {
        await call(api.POST("/instances/{id}/addons", { params: { path: { id: server.id }, query: { file_name: file.name } }, ...asFile(file) }));
        setFiles((left) => left.filter((f) => f !== file)); // a second try goes on with the rest
      } else kept.push(await call(api.POST("/addon-files", { params: { query: { file_name: file.name } }, ...asFile(file) })));
    }
    return kept;
  }, {
    quiet: true, changes: [["instance", picked]],
    onSuccess: (addons) => {
      if (server) say("good", `Add-on added${server.state === "running" ? ". It counts from the next restart" : ""}`);
      void navigate(server ? `/servers/${server.id}/addons` : newBedrock, { state: server ? null : { addons } });
    },
  });
  const take = (more: File[]) => {
    const wrong = more.map((f) => fileProblem(f)).find(Boolean);
    setProblem(wrong ?? null);
    setFiles((all) => [...all, ...more.filter((f) => !fileProblem(f) && !all.some((x) => x.name === f.name && x.size === f.size))].slice(0, 10));
  };
  useEffect(() => receive(/\.(mcaddon|mcpack)$/i, take), []);
  return (
    <>
      <Section title="1. Download an add-on" description="Both sites open in a new tab, and need no key.">
        <FormActions>
          <LinkButton to={mcpedl}>Browse MCPEDL</LinkButton>
          <LinkButton to={curseforge} kind="primary">Browse CurseForge</LinkButton>
        </FormActions>
      </Section>
      <Section title="2. Add it to a server">
        <Form onSubmit={() => add.mutate()}>
          {files.length > 0 && (
            <EntryList label="Chosen files" entries={files.map((f) => ({
              key: `${f.name} ${f.size}`, title: f.name, note: bytes(f.size),
              end: <IconButton icon="remove" label={`Leave out ${f.name}`} disabled={add.isPending} onClick={() => setFiles(files.filter((x) => x !== f))} />,
            }))} />
          )}
          <FileField label={files.length > 0 ? "Another file" : "File that you downloaded"} accept=".mcaddon,.mcpack,.zip" file={null} disabled={add.isPending || files.length >= 10} onChange={(file) => file && take([file])}
            hint={`A .mcaddon, .mcpack or .zip file up to ${largest} MB. Some add-ons come as two files. Only use files you trust`} />
          {problem && <Notice tone="bad">{problem}</Notice>}
          <ServerField servers={servers} value={picked} onChange={setPicked} />
          {add.error && <Notice tone="bad">{messageOf(add.error)}</Notice>}
          <FormActions><Button submit kind="primary" busy={add.isPending} disabled={files.length === 0 || (picked !== fresh && (!server || server.active_job_id !== null))}>{picked === fresh ? "Continue" : "Add to server"}</Button></FormActions>
        </Form>
      </Section>
    </>
  );
}
