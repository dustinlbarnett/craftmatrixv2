import { useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { api, call, codeOf, messageOf, useAction, type Schema } from "@/api";
import { Breadcrumbs, Button, CodeField, EmptyState, LinkButton, Loading, Notice, Row, Section, Segments, Stack, Text } from "@/components";
import { QueryView } from "../QueryView";
import { useServer } from "../servers/ServerPage";
import { ManagedBy } from "./managed";
import { contentUrl, folderOf, nameOf, show, type Entry } from "./paths";

type Version = Schema["ConfigFileVersion"];
type Known = Pick<Entry, "access" | "managed_by" | "versions">;
const versionNames: Record<Version, string> = { current: "In use", waiting: "Waiting", previous: "Previous", failed: "Failed" };

// Unsaved texts stay while the person looks at other screens.
const drafts = new Map<string, { basedOn: string; text: string }>();

/** What may be done with a file. Null means that it does not exist. */
async function look(id: string, path: string): Promise<Known | null> {
  const folder = folderOf(path);
  try {
    const list = await call(api.GET("/instances/{id}/files", { params: { path: { id }, query: folder ? { path: folder } : {} } }));
    return list.items.find((i) => i.name === nameOf(path)) ?? (list.truncated ? { access: "full", managed_by: null, versions: [] } : null);
  } catch (error) {
    if (codeOf(error) === "not_found") return null;
    if (codeOf(error) !== "agent_outdated") throw error;
    // Older agents know only settings files.
    const { items } = await call(api.GET("/instances/{id}/config-files", { params: { path: { id } } }));
    const file = items.find((f) => f.path === path);
    return file ? { access: "edit", managed_by: null, versions: file.versions.filter((v) => v !== "current") } : null;
  }
}

export function FileEditor({ path }: { path: string }) {
  const server = useServer();
  const folder = folderOf(path);
  const query = useQuery({ queryKey: ["instance", server.id, "files", "one", path], queryFn: () => look(server.id, path) });
  const steps = folder ? folder.split("/") : [];
  return (
    <Stack>
      <Breadcrumbs label="Folder" steps={[{ label: "All files", to: show({}) }, ...steps.map((label, i) => ({ label, to: show({ path: steps.slice(0, i + 1).join("/") }) })), { label: nameOf(path) }]} />
      <QueryView query={query}>
        {(file) => file
          ? <OpenFile key={file.versions.join()} path={path} file={file} />
          : <EmptyState title="This file no longer exists" actions={<LinkButton to={show({ path: folder })}>Open its folder</LinkButton>}>It may have been moved, renamed or deleted.</EmptyState>}
      </QueryView>
    </Stack>
  );
}

function OpenFile({ path, file }: { path: string; file: Known }) {
  const server = useServer();
  const { access } = file;
  const writable = access === "full" || access === "edit";
  const versions: Version[] = ["waiting", "current", "previous", "failed"].filter((v): v is Version => v === "current" || file.versions.includes(v as Version));
  // A new text replaces a waiting one, so editing starts there.
  const base = versions[0]!;
  const key = `${server.id} ${path}`;
  const [shown, setShown] = useState<Version>(base);
  const [draft, setDraftState] = useState(() => drafts.get(key) ?? null);
  function setDraft(next: { basedOn: string; text: string } | null) {
    if (next) drafts.set(key, next);
    else drafts.delete(key);
    setDraftState(next);
  }
  const read = (version: Version) => ({
    queryKey: ["instance", server.id, "files", "text", path, version],
    queryFn: () => call(api.GET("/instances/{id}/config-files/content", { params: { path: { id: server.id }, query: { path, version } } })),
  });
  const original = useQuery(read(base));
  const other = useQuery({ ...read(shown), enabled: shown !== base });
  const changes = [["instance", server.id, "files"]];
  const params = { path: { id: server.id }, query: { path } };
  const save = useAction((when: "now" | "restart") =>
    call(api.PUT("/instances/{id}/config-files/content", { params, body: { based_on: draft!.basedOn, content: draft!.text, ...(when === "now" && { when }) } })),
  { quiet: true, changes, done: (_, when) => (when === "now" ? "Saved" : "Saved for the next restart"), onSuccess: () => setDraft(null) });
  const drop = useAction(() => call(api.DELETE("/instances/{id}/config-files/content", { params })), { changes, done: "The saved text was dropped" });

  const edited = draft !== null && draft.text !== original.data?.content;
  useEffect(() => {
    if (!edited) return;
    const warn = (e: BeforeUnloadEvent) => e.preventDefault();
    addEventListener("beforeunload", warn);
    return () => removeEventListener("beforeunload", warn);
  }, [edited]);

  const download = access !== "none" && <LinkButton small icon="download" download to={contentUrl(server.id, path)}>Download</LinkButton>;
  if (codeOf(original.error) === "file_not_allowed" || codeOf(original.error) === "too_large") {
    return <EmptyState title="This file cannot be shown here" actions={download}>{codeOf(original.error) === "too_large" ? "The editor opens texts of up to 1 MB. You can download the file instead." : messageOf(original.error)}</EmptyState>;
  }
  const current = original.data;
  if (!current) return <QueryView query={original}>{() => null}</QueryView>;
  const text = shown === base ? (draft?.text ?? current.content) : other.data?.content;
  const stale = edited && (draft.basedOn !== current.sha256 || codeOf(save.error) === "stale_revision");
  const running = server.state === "running";
  return (
    <Section title={nameOf(path)} actions={download}>
      <Stack>
        {versions.length > 1 && <Segments label="Version" value={shown} onChange={setShown} options={versions.map((v) => ({ value: v, label: versionNames[v] }))} />}
        {file.managed_by && <Notice title={writable ? "The console sets part of this file" : "You can read this file but not change it here"}><ManagedBy entry={file} server={server} /></Notice>}
        {file.versions.includes("waiting") && <Notice title="A saved text is waiting for the next restart" actions={<Button small onClick={() => drop.mutate()} busy={drop.isPending}>Drop it</Button>} />}
        {file.versions.includes("failed") && <Notice tone="bad" title="The server did not start with the last change" actions={<Button small onClick={() => drop.mutate()} busy={drop.isPending}>Forget it</Button>}>The text before it is back in use.</Notice>}
        {stale && (
          <Notice tone="warn" title="The file changed since you opened it" actions={<Button small onClick={() => { setDraft(null); save.reset(); void original.refetch(); }}>Load the new text</Button>}>
            Copy what you want to keep first, because your unsaved changes are lost.
          </Notice>
        )}
        {text === undefined
          ? <QueryView query={other}>{() => <Loading />}</QueryView>
          : <CodeField key={shown} label={`Text of ${path}`} fileName={path} value={text} readOnly={shown !== base || !writable} onChange={(t) => setDraft(t === current.content ? null : { basedOn: draft?.basedOn ?? current.sha256, text: t })} />}
        {save.error && !stale && <Notice tone="bad">{messageOf(save.error)}</Notice>}
        {writable && (
          <Row spread>
            <Text tone="muted" size="small">
              {!running ? "Changes are used at the next start." : access === "full" ? "If the server does not start with a text saved for the next restart, the previous one is restored. A text saved now has no such safety." : "If the server does not start with a new text, the previous one is restored."}
            </Text>
            {shown === base ? (
              <Row>
                <Button disabled={!edited || save.isPending} onClick={() => setDraft(null)}>Reset</Button>
                {access === "full" && <Button disabled={!edited || stale} busy={save.isPending && save.variables === "now"} onClick={() => save.mutate("now")}>Save now</Button>}
                <Button kind="primary" disabled={!edited || stale} busy={save.isPending && save.variables === "restart"} onClick={() => save.mutate("restart")}>Save for next restart</Button>
              </Row>
            ) : text !== undefined && <Button onClick={() => { setDraft({ basedOn: draft?.basedOn ?? current.sha256, text }); setShown(base); }}>Edit this version</Button>}
          </Row>
        )}
      </Stack>
    </Section>
  );
}
