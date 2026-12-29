import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useNavigate, useParams, useSearchParams } from "react-router";
import { api, call, codeOf, messageOf, queries, useAction, type Schema } from "@/api";
import { Button, EmptyState, Form, FormActions, LinkButton, Loading, Notice, Page, Section, SelectField, Stack, Text, Time } from "@/components";
import { bytes } from "@/lib/format";
import { QueryView } from "../QueryView";
import { KeyDialog } from "../plugins/sources";

type Version = Schema["WorldVersion"];

const problems: Record<NonNullable<Version["problem"]>, string> = { not_an_archive: "not a .zip or .tar.gz", too_large: "over 4 GB" };
const label = (v: Version) => {
  const game = v.minecraft_versions[0];
  return `${v.name}${game ? `, Minecraft ${game}` : ""}${v.channel === "release" ? "" : `, ${v.channel}`}${v.problem ? ` (${problems[v.problem]})` : ""}`;
};

/** Picks a file of a world and the host that gets it. The import page goes on from there. */
export function WorldPage() {
  const { id = "" } = useParams();
  const [address] = useSearchParams();
  const [asked, setAsked] = useState(true);
  const serverId = address.get("server");
  const server = useQuery({ ...queries.instance(serverId ?? ""), enabled: serverId !== null });
  const versions = useQuery({
    queryKey: ["worlds", "versions", id],
    queryFn: async () => (await call(api.GET("/worlds/versions", { params: { query: { project_id: id } } }))).items,
    gcTime: 0,
  });
  const code = codeOf(versions.error);
  const back = `/browse/worlds${serverId ? `?server=${serverId}` : ""}`;
  return (
    <Page title="Get a world" parent={{ to: back, label: "Worlds" }} description="It is downloaded to the host first. You decide what happens with it after that.">
      <QueryView query={versions}>
        {(list) => serverId && server.isPending ? <Loading />
          : list.some((v) => !v.problem) ? <Choose id={id} versions={list} server={server.data} back={back} />
          : <Section><EmptyState title="No file of this world can be used" actions={<LinkButton to={back} kind="primary">Other worlds</LinkButton>}>{list.length === 0 ? "It has no files yet." : "Only .zip and .tar.gz files of up to 4 GB can."}</EmptyState></Section>}
      </QueryView>
      {asked && (code === "source_key_missing" || code === "source_key_rejected") && <KeyDialog rejected={code === "source_key_rejected"} onSaved={() => void versions.refetch()} onClose={() => setAsked(false)} />}
    </Page>
  );
}

function Choose({ id, versions, server, back }: { id: string; versions: Version[]; server?: Schema["Instance"]; back: string }) {
  const navigate = useNavigate();
  const hosts = useQuery(queries.hosts());
  // The newest finished one, and rather one that needs no detour.
  const usable = versions.filter((v) => !v.problem);
  const [versionId, setVersionId] = useState((usable.find((v) => v.channel === "release" && !v.manual_url) ?? usable.find((v) => !v.manual_url) ?? usable[0]!).version_id);
  const [picked, setPicked] = useState("");
  const hostId = server?.host_id ?? picked;
  const version = versions.find((v) => v.version_id === versionId)!;
  const query = new URLSearchParams({ ...(server ? { server: server.id } : { host: hostId }) });
  const create = useAction(() => call(api.POST("/imports", { body: { host_id: hostId, content: "world", curseforge: { project_id: id, version_id: versionId } } })), {
    quiet: true, changes: [["imports"]], onSuccess: (made) => void navigate(`/import?id=${made.id}&${query}`),
  });
  return (
    <Section>
      <Form onSubmit={() => create.mutate()}>
        <SelectField label="Version" value={versionId} onChange={setVersionId} required options={versions.map((v) => ({ value: v.version_id, label: label(v), disabled: v.problem !== null }))} />
        <Text tone="muted" size="small">{`${version.file_name}, ${bytes(version.size_bytes)}, from `}<Time value={version.published_at} /></Text>
        <SelectField label="Host" value={hostId} onChange={setPicked} placeholder="Choose a host" required disabled={server !== undefined}
          hint={server ? `${server.name} runs there` : "A new server runs there. To replace a world, choose the host of that server"}
          options={(hosts.data ?? []).map((h) => ({ value: h.id, label: h.status === "online" ? h.name : `${h.name} (not connected)`, disabled: h.status !== "online" }))} />
        {version.manual_url && (
          <Notice tone="warn" title="Its author only allows downloads on CurseForge" actions={
            <Stack gap="tight"><LinkButton small icon="download" to={version.manual_url}>Open CurseForge</LinkButton><LinkButton small icon="import" to={`/import?content=world&${query}`}>Upload the file</LinkButton></Stack>
          }>Download the file there, and then upload it here.</Notice>
        )}
        {create.error && <Notice tone="bad">{messageOf(create.error)}</Notice>}
        <FormActions><LinkButton to={back}>Cancel</LinkButton><Button submit kind="primary" busy={create.isPending} disabled={!hostId || version.manual_url !== null}>Get this world</Button></FormActions>
      </Form>
    </Section>
  );
}
