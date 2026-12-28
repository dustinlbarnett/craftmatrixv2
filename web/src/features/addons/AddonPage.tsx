import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useNavigate, useParams, useSearchParams } from "react-router";
import { api, call, codeOf, messageOf, queries, useAction, type Schema } from "@/api";
import { Button, EmptyState, Form, FormActions, LinkButton, Notice, Page, Section, SelectField, Stack, Text, Time } from "@/components";
import { bytes } from "@/lib/format";
import { KeyDialog } from "../plugins/sources";
import { QueryView } from "../QueryView";
import { firstFile, largest, newBedrock, versionLabel } from "./addons";

/** Picks a file of an add-on and the Bedrock server that gets it, which can be a new one. */
export function AddonPage() {
  const { id = "" } = useParams();
  const [address] = useSearchParams();
  const [asked, setAsked] = useState(true);
  const serverId = address.get("server");
  const instances = useQuery(queries.instances());
  const versions = useQuery({
    queryKey: ["addons", "versions", id],
    queryFn: async () => (await call(api.GET("/addons/versions", { params: { query: { project_id: id } } }))).items,
    gcTime: 0,
  });
  const code = codeOf(versions.error);
  const back = `/addons${serverId ? `?server=${serverId}` : ""}`;
  return (
    <Page title="Get an add-on" parent={{ to: back, label: "Add-ons" }} description="It goes into the world of a Bedrock server, and players get what they need when they join.">
      <QueryView query={versions}>
        {(list) => list.some((v) => !v.problem)
          ? (
            <QueryView query={instances}>
              {(all) => <Choose id={id} versions={list} servers={all.filter((i) => i.software === "bedrock" && i.state !== "removed")} serverId={serverId} back={back} />}
            </QueryView>
          )
          : <Section><EmptyState title="No file of this add-on can be used" actions={<LinkButton to={back} kind="primary">Other add-ons</LinkButton>}>{list.length === 0 ? "It has no files yet." : `Only .mcaddon, .mcpack and .zip files of up to ${largest} MB can.`}</EmptyState></Section>}
      </QueryView>
      {asked && (code === "source_key_missing" || code === "source_key_rejected") && <KeyDialog rejected={code === "source_key_rejected"} onSaved={() => void versions.refetch()} onClose={() => setAsked(false)} />}
    </Page>
  );
}

/** Stands for a server that is made with the add-on. */
const fresh = "new";

function Choose({ id, versions, servers, serverId, back }: { id: string; versions: Schema["AddonVersion"][]; servers: Schema["Instance"][]; serverId: string | null; back: string }) {
  const navigate = useNavigate();
  const [versionId, setVersionId] = useState(firstFile(versions)!.version_id);
  const [picked, setPicked] = useState(serverId ?? (servers.length === 0 ? fresh : servers.length === 1 ? servers[0]!.id : ""));
  const version = versions.find((v) => v.version_id === versionId)!;
  const server = servers.find((s) => s.id === picked);
  const add = useAction(() => call(api.POST("/instances/{id}/addon-downloads", { params: { path: { id: picked } }, body: { project_id: id, version_id: versionId } })), {
    quiet: true, changes: [["instance", picked]], done: `Add-on added${server?.state === "running" ? ". It counts from the next restart" : ""}`, onSuccess: () => void navigate(`/servers/${picked}/addons`),
  });
  const keep = useAction(() => call(api.POST("/addon-file-downloads", { body: { project_id: id, version_id: versionId } })), {
    quiet: true, onSuccess: (addon) => void navigate(newBedrock, { state: { addon } }),
  });
  const { isPending, error, mutate } = picked === fresh ? keep : add;
  return (
    <Section>
      <Form onSubmit={() => mutate()}>
        <SelectField label="Version" value={versionId} onChange={setVersionId} required options={versions.map((v) => ({ value: v.version_id, label: versionLabel(v), disabled: v.problem !== null }))} />
        <Text tone="muted" size="small">{`${version.file_name}, ${bytes(version.size_bytes)}, from `}<Time value={version.published_at} /></Text>
        <SelectField label="Server" value={server || picked === fresh ? picked : ""} onChange={setPicked} placeholder="Choose a Bedrock server" required options={[...servers.map((s) => ({ value: s.id, label: s.name })), { value: fresh, label: "A new Bedrock server" }]} />
        {version.manual_url ? (
          <Notice tone="warn" title="Its author only allows downloads on CurseForge" actions={
            <Stack gap="tight"><LinkButton small icon="download" to={version.manual_url}>Open CurseForge</LinkButton>{(server || picked === fresh) && <LinkButton small icon="import" to={server ? `/servers/${server.id}/addons` : newBedrock}>Upload the file</LinkButton>}</Stack>
          }>{`Download the file there, and then upload it ${picked === fresh ? "in the form for the new server" : "on the page Add-ons of the server"}.`}</Notice>
        ) : <Text tone="muted" size="small">Some authors offer the behavior pack and the resource pack as two files. {`Add both then${picked === fresh ? ", the second one in the next step" : ""}.`}</Text>}
        {error && <Notice tone="bad">{messageOf(error)}</Notice>}
        <FormActions><LinkButton to={back}>Cancel</LinkButton><Button submit kind="primary" busy={isPending} disabled={version.manual_url !== null || (picked !== fresh && (!server || server.active_job_id !== null))}>{picked === fresh ? "Continue" : "Add to server"}</Button></FormActions>
      </Form>
    </Section>
  );
}
