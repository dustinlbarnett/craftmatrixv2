import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useNavigate } from "react-router";
import { codeOf, useAction, type Schema } from "@/api";
import {
  Breadcrumbs, Button, DataTable, DropArea, EmptyState, FileName, LinkButton, Menu, Inset, Notice, pickFiles, Row, Section, Stack, startDownload, Status, TextField, Time, Toolbar,
  type IconName, type LocalFile, type MenuItem,
} from "@/components";
import { bytes, count } from "@/lib/format";
import { QueryView } from "../QueryView";
import { useServer } from "../servers/ServerPage";
import { DeleteDialog, MoveDialog, NewDialog, RenameDialog, UnzipDialog, UploadDialog } from "./dialogs";
import { ManagedBy } from "./managed";
import { contentUrl, folderOf, folderQuery, join, looksLikeArchive, looksLikeText, nameOf, show, sorted, type Entry } from "./paths";
import { UploadPanel } from "./UploadPanel";
import { plan, startUploads, type Plan } from "./uploads";

const iconOf: Record<Entry["type"], IconName> = { folder: "folder", file: "file", link: "link", other: "ban" };

type Open = { what: "folder" | "file" } | { what: "rename" | "unzip"; entry: Entry } | { what: "move" | "delete"; entries: Entry[] } | { what: "upload"; plan: Plan };

/** The folders and files of a server or proxy. */
export function Explorer({ path }: { path: string }) {
  const server = useServer();
  const query = useQuery(folderQuery(server.id, path));
  if (codeOf(query.error) === "agent_outdated") {
    return <EmptyState title="The agent on this host is too old for the file manager" actions={<LinkButton to={`/hosts/${server.host_id}`}>Open the host</LinkButton>}>Update the agent to see all files. Until then, you can still change settings files.</EmptyState>;
  }
  if (codeOf(query.error) === "not_found" && !query.data) {
    return <EmptyState title="This folder does not exist" actions={<LinkButton to={show(path ? { path: folderOf(path) } : {})}>{path ? "Open the folder above" : "Try again"}</LinkButton>}>It may have been moved, renamed or deleted, or the server has not started for the first time yet.</EmptyState>;
  }
  return <QueryView query={query}>{(list) => <Folder path={path} list={list} />}</QueryView>;
}

function Folder({ path, list }: { path: string; list: Schema["FileList"] }) {
  const server = useServer();
  const client = useQueryClient();
  const navigate = useNavigate();
  const [selected, setSelected] = useState<Set<string | number>>(new Set());
  const [filter, setFilter] = useState("");
  const [open, setOpen] = useState<Open | null>(null);
  const close = () => setOpen(null);
  const done = () => { setSelected(new Set()); close(); };

  const items = sorted(list.items);
  const shown = items.filter((e) => e.name.toLowerCase().includes(filter.trim().toLowerCase()));
  const chosen = shown.filter((e) => selected.has(e.name));
  const steps = path ? path.split("/") : [];

  const check = useAction((files: LocalFile[]) => plan(server.id, path, files), {
    onSuccess: (p) => {
      if (p.taken.length + p.refused.length > 0) setOpen({ what: "upload", plan: p });
      else startUploads(client, server.id, p.fresh.map((f) => ({ ...f, replace: false })));
    },
  });
  const upload = (files: LocalFile[]) => { if (files.length > 0) check.mutate(files); };

  function openEntry(e: Entry) {
    if (e.type === "folder") return show({ path: join(path, e.name) });
    return e.access !== "none" && looksLikeText(e) ? show({ file: join(path, e.name) }) : undefined;
  }
  function actionsOf(e: Entry): MenuItem[] {
    const to = openEntry(e);
    const free = e.access === "full";
    return [
      ...(to ? [{ label: e.type === "folder" ? "Open" : free || e.access === "edit" ? "Edit" : "View", icon: e.type === "folder" ? "folder" : "edit", onSelect: () => void navigate(to) } as const] : []),
      ...(e.access !== "none" && (e.type === "file" || e.type === "folder") ? [{ label: e.type === "folder" ? "Download as .zip" : "Download", icon: "download", onSelect: () => startDownload(contentUrl(server.id, join(path, e.name))) } as const] : []),
      ...(e.access !== "none" && looksLikeArchive(e) ? [{ label: "Unzip", icon: "newFolder", onSelect: () => setOpen({ what: "unzip", entry: e }) } as const] : []),
      ...(free ? [
        { label: "Rename", icon: "file", onSelect: () => setOpen({ what: "rename", entry: e }) } as const,
        { label: "Move", icon: "move", onSelect: () => setOpen({ what: "move", entries: [e] }) } as const,
        "separator" as const,
        { label: "Delete", icon: "remove", danger: true, onSelect: () => setOpen({ what: "delete", entries: [e] }) } as const,
      ] : []),
    ];
  }

  return (
    <Stack>
      <UploadPanel />
      <DropArea hint={`Drop to upload to ${path ? nameOf(path) : "the top folder"}`} onFiles={upload} disabled={check.isPending}>
        <Section title={path ? nameOf(path) : "All files"} description={path ? undefined : "Changes happen at once. Most are only noticed at the next start."} flush
          actions={<>
            <Menu label="New" text="New" icon="add" items={[
              { label: "New file", icon: "newFile", onSelect: () => setOpen({ what: "file" }) },
              { label: "New folder", icon: "newFolder", onSelect: () => setOpen({ what: "folder" }) },
            ]} />
            <Button icon="download" onClick={() => startDownload(contentUrl(server.id, path))}>{path ? "Download folder" : "Download all"}</Button>
            <Menu label="Upload" text={check.isPending ? "Checking" : "Upload"} icon="import" items={[
              { label: "Upload files", icon: "file", onSelect: () => pickFiles(false, upload) },
              { label: "Upload a folder", icon: "folder", onSelect: () => pickFiles(true, upload) },
            ]} />
          </>}>
          <Inset>
            {(path || items.length > 20) && <Toolbar label="Folder" end={items.length > 20 && <TextField label="Find in this folder" type="search" value={filter} onChange={setFilter} />}>
              {path && <Breadcrumbs label="Folder" steps={[{ label: "All files", to: show({}) }, ...steps.map((label, i) => ({ label, to: show({ path: steps.slice(0, i + 1).join("/") }) }))]} />}
            </Toolbar>}
            {chosen.length > 0 && (
              <Notice title={`${count(chosen.length, "item")} selected`} actions={<Row>
                <Button small icon="move" onClick={() => setOpen({ what: "move", entries: chosen })}>Move</Button>
                <Button small kind="danger" icon="remove" onClick={() => setOpen({ what: "delete", entries: chosen })}>Delete</Button>
              </Row>} />
            )}
            {list.truncated && <Notice tone="warn" title="This folder has too many files to show them all">Download the folder to get the rest.</Notice>}
          </Inset>
          <DataTable label={path ? `Files in ${path}` : "Files"} rows={shown} rowKey={(e) => e.name}
            empty={<EmptyState title={filter ? "Nothing has this name" : "This folder is empty"}>{filter ? "Look for another part of the name." : "Drop files here or use Upload."}</EmptyState>}
            select={{ selected, onChange: setSelected, name: (e) => e.name, allowed: (e) => e.access === "full" }}
            columns={[
              { header: "Name", cell: (e) => <FileName icon={iconOf[e.type]} name={e.name} to={openEntry(e)} note={e.type === "link" ? "A link, which cannot be opened here" : e.managed_by ? <ManagedBy entry={e} server={server} /> : undefined} /> },
              { header: "Size", numeric: true, cell: (e) => (e.size_bytes === null ? "" : bytes(e.size_bytes)) },
              { header: "Changed", cell: (e) => e.versions.includes("waiting") ? <Status tone="busy">Waiting for a restart</Status> : e.versions.includes("failed") ? <Status tone="bad">Last change failed</Status> : <Time value={e.modified_at} /> },
              { header: "Actions", actions: true, cell: (e) => { const list = actionsOf(e); return list.length > 0 && <Menu label={`Actions for ${e.name}`} items={list} />; } },
            ]} />
        </Section>
      </DropArea>
      {(open?.what === "folder" || open?.what === "file") && <NewDialog kind={open.what} folder={path} items={items} onClose={close} />}
      {open?.what === "rename" && <RenameDialog folder={path} entry={open.entry} items={items} onClose={close} onDone={done} />}
      {open?.what === "unzip" && <UnzipDialog folder={path} entry={open.entry} items={items} onClose={close} />}
      {open?.what === "move" && <MoveDialog folder={path} entries={open.entries} onClose={close} onDone={done} />}
      {open?.what === "delete" && <DeleteDialog folder={path} entries={open.entries} onClose={close} onDone={done} />}
      {open?.what === "upload" && <UploadDialog plan={open.plan} onClose={close} />}
    </Stack>
  );
}
