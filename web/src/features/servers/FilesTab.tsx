import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useSearchParams } from "react-router";
import { api, call, codeOf, messageOf, useAction, type Schema } from "@/api";
import { Button, CodeField, DataTable, EmptyState, LinkButton, Loading, Notice, Row, Section, Segments, Stack, Status, Text, TextLink, Time } from "@/components";
import { bytes } from "@/lib/format";
import { QueryView } from "../QueryView";
import { useServer } from "./ServerPage";

type Version = Schema["ConfigFileVersion"];
const versionNames: Record<Version, string> = { current: "In use", waiting: "Waiting", previous: "Previous", failed: "Failed" };

export function FilesTab() {
  const server = useServer();
  const [search] = useSearchParams();
  const path = search.get("file");
  const query = useQuery({ queryKey: ["instance", server.id, "files"], queryFn: () => call(api.GET("/instances/{id}/config-files", { params: { path: { id: server.id } } })) });
  return (
    <QueryView query={query}>
      {({ items }) => {
        const file = items.find((f) => f.path === path);
        if (file) return <FileEditor key={`${file.path} ${file.versions.join()}`} path={file.path} versions={file.versions} />;
        return (
          <Section title="Settings files" description="Text files of the server, its plugins and its mods. Changes apply at the next restart." flush>
            <DataTable label="Settings files" rows={items} rowKey={(f) => f.path} empty={<EmptyState title="No settings files yet">Servers create them when they first start.</EmptyState>} columns={[
              { header: "File", cell: (f) => <TextLink to={`?file=${encodeURIComponent(f.path)}`}>{f.path}</TextLink> },
              { header: "State", cell: (f) => f.versions.includes("waiting") ? <Status tone="busy">Waiting for a restart</Status> : f.versions.includes("failed") ? <Status tone="bad">Last change failed</Status> : <Text tone="muted">In use</Text> },
              { header: "Size", numeric: true, cell: (f) => bytes(f.size_bytes) },
              { header: "Changed", cell: (f) => <Time value={f.modified_at} /> },
            ]} />
          </Section>
        );
      }}
    </QueryView>
  );
}

function FileEditor({ path, versions }: { path: string; versions: Version[] }) {
  const server = useServer();
  // A new text replaces a waiting one, so editing starts there.
  const base: Version = versions.includes("waiting") ? "waiting" : "current";
  const [shown, setShown] = useState<Version>(base);
  const [draft, setDraft] = useState<string | null>(null);
  const read = (version: Version) => ({
    queryKey: ["instance", server.id, "files", path, version],
    queryFn: () => call(api.GET("/instances/{id}/config-files/content", { params: { path: { id: server.id }, query: { path, version } } })),
  });
  const original = useQuery(read(base));
  const other = useQuery({ ...read(shown), enabled: shown !== base });
  const changes = [["instance", server.id, "files"]];
  const params = { path: { id: server.id }, query: { path } };
  const save = useAction(() => call(api.PUT("/instances/{id}/config-files/content", { params, body: { based_on: original.data!.sha256, content: draft! } })), { quiet: true, changes, done: "Saved for the next restart" });
  const drop = useAction(() => call(api.DELETE("/instances/{id}/config-files/content", { params })), { changes, done: "The saved text was dropped" });

  if (!original.data) return <QueryView query={original}>{() => null}</QueryView>;
  const text = shown === base ? (draft ?? original.data.content) : other.data?.content;
  const edited = draft !== null && draft !== original.data.content;
  return (
    <Section title={path} actions={<LinkButton small to={`/servers/${server.id}/files`}>All files</LinkButton>}>
      <Stack>
        {versions.length > 1 && <Segments label="Version" value={shown} onChange={setShown} options={versions.map((v) => ({ value: v, label: versionNames[v] }))} />}
        {versions.includes("waiting") && <Notice title="A saved text is waiting for the next restart" actions={<Button small onClick={() => drop.mutate()} busy={drop.isPending}>Drop it</Button>} />}
        {versions.includes("failed") && <Notice tone="bad" title="The server did not start with the last change" actions={<Button small onClick={() => drop.mutate()} busy={drop.isPending}>Forget it</Button>}>The text before it is back in use.</Notice>}
        {text === undefined ? <Loading /> : <CodeField label={`Text of ${path}`} value={text} onChange={setDraft} readOnly={shown !== base} />}
        {save.error && <Notice tone="bad">{codeOf(save.error) === "stale_revision" ? "The file changed since you opened it. Copy your text, reload the page and add your change again." : messageOf(save.error)}</Notice>}
        <Row spread>
          <Text tone="muted" size="small">If the server does not start with a new text, the previous one is restored.</Text>
          {shown === base
            ? <Row><Button onClick={() => setDraft(null)} disabled={!edited}>Reset</Button><Button kind="primary" onClick={() => save.mutate()} disabled={!edited} busy={save.isPending}>Save for next restart</Button></Row>
            : <Button onClick={() => { setDraft(text ?? null); setShown(base); }} disabled={text === undefined}>Edit this version</Button>}
        </Row>
      </Stack>
    </Section>
  );
}
