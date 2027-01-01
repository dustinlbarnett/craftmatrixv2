import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useNavigate } from "react-router";
import { api, call, codeOf, messageOf, putFile, useAction, type Schema } from "@/api";
import { Breadcrumbs, Button, ConfirmDialog, Dialog, EmptyState, EntryList, FileName, FormActions, List, Notice, Stack, Text, TextField } from "@/components";
import { count } from "@/lib/format";
import { QueryView } from "../QueryView";
import { useServer } from "../servers/ServerPage";
import { folderQuery, join, nameProblem, show, sorted, type Entry } from "./paths";
import { startUploads, type Plan } from "./uploads";

type Change = Schema["FileChange"];
type Done = { onClose: () => void; onDone: () => void };

function useChanges(done: string, onSuccess: () => void) {
  const server = useServer();
  return useAction((changes: Change[]) => call(api.POST("/instances/{id}/files", { params: { path: { id: server.id } }, body: { changes } })), { quiet: true, done, onSuccess, changes: [["instance", server.id, "files"]] });
}

/** Changes to a running server's files can go wrong in ways it would not notice. */
function RunningWarning({ children }: { children: string }) {
  const server = useServer();
  return server.state === "running" && <Notice tone="warn" title={`${server.name} is running`}>{children}</Notice>;
}

export function NewDialog({ kind, folder, items, onClose }: { kind: "folder" | "file"; folder: string; items: Entry[]; onClose: () => void }) {
  const server = useServer();
  const navigate = useNavigate();
  const [name, setName] = useState("");
  const path = join(folder, name);
  const problem = nameProblem(name, items.map((e) => e.name));
  const create = useAction(() => kind === "file"
    ? putFile("/instances/{id}/files/content", new Blob([]), { path: { id: server.id }, query: { path } })
    : call(api.POST("/instances/{id}/files", { params: { path: { id: server.id } }, body: { changes: [{ action: "create_folder", path }] } })), {
    quiet: true, changes: [["instance", server.id, "files"]],
    onSuccess: () => { onClose(); void navigate(show(kind === "file" ? { file: path } : { path })); },
  });
  return (
    <ConfirmDialog title={`New ${kind}`} action={`Create ${kind}`} busy={create.isPending} disabled={!name || problem !== null} error={messageOf(create.error)} onConfirm={() => create.mutate()} onClose={onClose}>
      <TextField label="Name" value={name} onChange={setName} error={problem} hint={kind === "file" ? "With its ending, such as .yml or .txt" : undefined} mono autoFocus required />
    </ConfirmDialog>
  );
}

export function RenameDialog({ folder, entry, items, onClose, onDone }: Done & { folder: string; entry: Entry; items: Entry[] }) {
  const [name, setName] = useState(entry.name);
  const change = useChanges("Renamed", onDone);
  const problem = nameProblem(name, items.filter((e) => e !== entry).map((e) => e.name));
  return (
    <ConfirmDialog title={`Rename ${entry.name}`} action="Rename" busy={change.isPending} disabled={!name || name === entry.name || problem !== null} error={messageOf(change.error)}
      onConfirm={() => change.mutate([{ action: "move", path: join(folder, entry.name), to: join(folder, name) }])} onClose={onClose}>
      <TextField label="New name" value={name} onChange={setName} error={problem} mono autoFocus required />
      {entry.type === "folder" && <RunningWarning>It may still use this folder. Stop it first if you are not sure.</RunningWarning>}
    </ConfirmDialog>
  );
}

export function UnzipDialog({ folder, entry, items, onClose }: { folder: string; entry: Entry; items: Entry[]; onClose: () => void }) {
  const server = useServer();
  const navigate = useNavigate();
  const [name, setName] = useState(entry.name.slice(0, entry.name.lastIndexOf(".")));
  const to = join(folder, name);
  const problem = nameProblem(name, items.map((e) => e.name));
  const unzip = useAction(() => call(api.POST("/instances/{id}/files/unzip", { params: { path: { id: server.id } }, body: { path: join(folder, entry.name), to } })), {
    quiet: true, done: `Unzipped ${entry.name}`, changes: [["instance", server.id, "files"]],
    onSuccess: () => { onClose(); void navigate(show({ path: to })); },
  });
  const error = codeOf(unzip.error) === "network" ? "The connection was lost, but the host goes on. Look for the new folder in a moment." : messageOf(unzip.error);
  return (
    <ConfirmDialog title={`Unzip ${entry.name}`} description="Everything goes into a new folder, so no file is replaced. The archive stays." action="Unzip" busy={unzip.isPending} disabled={!name || problem !== null} error={error} onConfirm={() => unzip.mutate()} onClose={onClose}>
      <TextField label="New folder" value={name} onChange={setName} error={problem} hint={`It is created in ${folder || "the top folder"}`} mono autoFocus required disabled={unzip.isPending} />
      {unzip.isPending && <Notice>A large archive can take a few minutes.</Notice>}
    </ConfirmDialog>
  );
}

const named = (entries: Entry[]) => (entries.length === 1 ? entries[0]!.name : count(entries.length, "item"));

export function MoveDialog({ folder, entries, onClose, onDone }: Done & { folder: string; entries: Entry[] }) {
  const server = useServer();
  const [to, setTo] = useState(folder);
  const query = useQuery(folderQuery(server.id, to));
  const change = useChanges(`Moved ${named(entries)}`, onDone);
  const steps = to ? to.split("/") : [];
  // A folder cannot go into itself.
  const moving = new Set(entries.map((e) => join(folder, e.name)));
  return (
    <Dialog title={`Move ${named(entries)}`} description="Open the folder it should go to." onClose={onClose}>
      <Stack>
        <Breadcrumbs label="Move to" steps={[{ label: "All files", onOpen: () => setTo("") }, ...steps.map((label, i) => ({ label, onOpen: () => setTo(steps.slice(0, i + 1).join("/")) }))]} />
        <QueryView query={query}>
          {(list) => {
            const folders = sorted(list.items).filter((e) => e.type === "folder" && !moving.has(join(to, e.name)));
            return folders.length === 0
              ? <EmptyState title="No folders in here" />
              : <EntryList label="Folders" entries={folders.map((e) => ({ key: e.name, title: <FileName icon="folder" name={e.name} onOpen={() => setTo(join(to, e.name))} /> }))} />;
          }}
        </QueryView>
        <RunningWarning>It may still use these files. Stop it first if you are not sure.</RunningWarning>
        {change.error && <Notice tone="bad">{messageOf(change.error)}</Notice>}
        <FormActions>
          <Button onClick={onClose}>Cancel</Button>
          <Button kind="primary" disabled={to === folder || !query.data} busy={change.isPending} onClick={() => change.mutate(entries.map((e) => ({ action: "move", path: join(folder, e.name), to: join(to, e.name) })))}>Move here</Button>
        </FormActions>
      </Stack>
    </Dialog>
  );
}

export function DeleteDialog({ folder, entries, onClose, onDone }: Done & { folder: string; entries: Entry[] }) {
  const change = useChanges(`Deleted ${named(entries)}`, onDone);
  const folders = entries.some((e) => e.type === "folder");
  return (
    <ConfirmDialog title={`Delete ${named(entries)}?`} danger action="Delete" busy={change.isPending} error={messageOf(change.error)}
      description={`${folders ? "Everything inside goes with it. " : ""}This cannot be undone.`}
      typeName={!folders ? undefined : entries.length === 1 ? entries[0]!.name : "delete"}
      onConfirm={() => change.mutate(entries.map((e) => ({ action: "delete", path: join(folder, e.name) })))} onClose={onClose}>
      {entries.length > 1 && <Names names={entries.map((e) => e.name)} />}
      <RunningWarning>It may still use these files, and a world can break. Stop it first if you are not sure.</RunningWarning>
    </ConfirmDialog>
  );
}

function Names({ names }: { names: string[] }) {
  const rest = names.length - 8;
  return <List items={[...names.slice(0, 8).map((n) => <Text key={n} mono>{n}</Text>), ...(rest > 0 ? [`and ${rest} more`] : [])]} />;
}

/** Asks before an upload replaces files, and names those that cannot be uploaded. */
export function UploadDialog({ plan, onClose }: { plan: Plan; onClose: () => void }) {
  const server = useServer();
  const client = useQueryClient();
  const { fresh, taken, refused } = plan;
  function start(replace: boolean) {
    startUploads(client, server.id, [...fresh.map((f) => ({ ...f, replace: false })), ...(replace ? taken.map((f) => ({ ...f, replace: true })) : [])]);
    onClose();
  }
  return (
    <Dialog title={taken.length > 0 ? `Replace ${count(taken.length, "file")}?` : "Some files cannot be uploaded"} onClose={onClose}>
      <Stack>
        {taken.length > 0 && <><Text block>These are on the server already. The old ones cannot be restored.</Text><Names names={taken.map((f) => f.path)} /></>}
        {refused.length > 0 && <Notice tone="warn" title={`${count(refused.length, "file")} will be left out`}><Names names={refused.map((f) => `${f.path}: ${f.why}`)} /></Notice>}
        {taken.length > 0 && <RunningWarning>It may still use these files, and a world can break. Stop it first if you are not sure.</RunningWarning>}
        <FormActions>
          <Button onClick={onClose}>Cancel</Button>
          {fresh.length > 0 && <Button kind={taken.length > 0 ? "normal" : "primary"} onClick={() => start(false)}>{taken.length > 0 ? "Upload only new files" : `Upload ${count(fresh.length, "file")}`}</Button>}
          {taken.length > 0 && <Button kind="danger" onClick={() => start(true)}>{fresh.length > 0 ? "Upload all and replace" : "Replace"}</Button>}
        </FormActions>
      </Stack>
    </Dialog>
  );
}
