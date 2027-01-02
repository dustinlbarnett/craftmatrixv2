import { useQuery } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { useNavigate, useSearchParams } from "react-router";
import { api, call, codeOf, messageOf, queries, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Breadcrumbs, Button, CheckboxField, ConfirmDialog, DataTable, EmptyState, FileName, Inset, LinkButton, Loading, Notice, Row, Section, Segments, Stack, Status, Text, TextField, Time, Toolbar, type IconName } from "@/components";
import { bytes, count, when } from "@/lib/format";
import { worldFit } from "@/lib/version";
import { ManagedBy } from "../files/managed";
import { folderOf, folderQuery, join, nameOf, sorted } from "../files/paths";
import { QueryView } from "../QueryView";
import { WarningFields, whoIsOn } from "../servers/ServerActions";
import { canBackUp, compare, inside, type Compared } from "./targets";

type Backup = Schema["Backup"];
type Instance = Schema["Instance"];
type Player = Schema["BackupPlayerList"]["items"][number];

const at = (b: Backup) => ({ params: { path: { id: b.id } } });
const iconOf: Record<Compared["type"], IconName> = { folder: "folder", file: "file", link: "link" };

/** What is in a backup, to bring back only a part of it. */
export function Contents({ backup: b, server }: { backup: Backup; server: Instance }) {
  const [search] = useSearchParams();
  const navigate = useNavigate();
  const admin = useMay("admin", server.id);
  const java = b.kind === "server" && b.software !== "bedrock";
  const path = search.get("path") ?? "";
  const files = !java || search.has("path");
  const from = `Backup from ${when(b.created_at)}`;
  const back = <LinkButton to="?" icon="undo">All backups</LinkButton>;
  if (!admin) return <EmptyState title="Only an Admin can look into a backup" actions={back} />;
  return (
    <Stack>
      <Toolbar label="Backup" end={back}>
        {java
          ? <Segments label="Show" value={files ? "files" : "players"} onChange={(v) => void navigate(inside(b.id, v === "files" ? "" : undefined))} options={[{ value: "players", label: "Players" }, { value: "files", label: "Files" }]} />
          : <Text strong>{from}</Text>}
      </Toolbar>
      {files ? <Files key={path} backup={b} server={server} path={path} title={from} /> : <Players backup={b} server={server} title={from} />}
    </Stack>
  );
}

/** An older backup has no list yet, and its host has to read all of it for one. */
function Waiting() {
  return <Stack><Loading /><Text tone="muted">The first look into an older backup can take a few minutes, because its host reads all of it.</Text></Stack>;
}

function Problem({ error, server, children }: { error: unknown; server: Instance; children: ReactNode }) {
  if (codeOf(error) === "agent_outdated") return <EmptyState title="The agent on this host is too old to look into a backup" actions={<LinkButton to={`/hosts/${server.host_id}`}>Open the host</LinkButton>}>{messageOf(error)}</EmptyState>;
  if (codeOf(error) === "wrong_state") return <EmptyState title="There is no list of what is in this backup" actions={<LinkButton to="?">All backups</LinkButton>}>{messageOf(error)}</EmptyState>;
  return children;
}

function useReady(server: Instance) {
  const host = useQuery(queries.host(server.host_id));
  return canBackUp(server) && host.data?.status === "online";
}

function Players({ backup: b, server, title }: { backup: Backup; server: Instance; title: string }) {
  const ready = useReady(server);
  const query = useQuery({ queryKey: ["backups", b.id, "players"], staleTime: Infinity, queryFn: () => call(api.GET("/backups/{id}/players", at(b))) });
  const [filter, setFilter] = useState("");
  const [asking, setAsking] = useState<Player | null>(null);
  const known = (p: Player) => p.name ?? "Unknown name";
  if (query.isPending) return <Waiting />;
  return (
    <Problem error={query.error} server={server}>
      <QueryView query={query}>
        {({ items }) => (
          <Section title={title} description="Give one player back what they had: inventory, ender chest, experience, health and place, and also advancements and statistics. Nobody else loses anything." flush>
            {items.length > 20 && <Inset><TextField label="Find a player" type="search" value={filter} onChange={setFilter} /></Inset>}
            <DataTable label="Players in this backup" rowKey={(p) => p.uuid}
              rows={items.filter((p) => `${p.name ?? ""} ${p.uuid}`.toLowerCase().includes(filter.trim().toLowerCase()))}
              empty={<EmptyState title={filter ? "No player has this name" : "No players in this backup"}>{filter ? "Look for another part of the name, or the player's ID." : "Nobody had played on the server yet."}</EmptyState>}
              columns={[
                { header: "Player", cell: (p) => <Stack gap="none"><Text strong>{known(p)}</Text><Text tone="muted" size="small">{p.uuid}</Text></Stack> },
                { header: "As of", cell: (p) => <Time value={p.saved_at} exact /> },
                { header: "Actions", actions: true, cell: (p) => <Button small icon="undo" disabled={!ready} label={`Restore ${p.name ?? p.uuid}`} onClick={() => setAsking(p)}>Restore</Button> },
              ]} />
          </Section>
        )}
      </QueryView>
      {asking && <RestorePart backup={b} server={server} player={asking} onClose={() => setAsking(null)} />}
    </Problem>
  );
}

function Files({ backup: b, server, path, title }: { backup: Backup; server: Instance; path: string; title: string }) {
  const ready = useReady(server);
  const query = useQuery({ queryKey: ["backups", b.id, "files", path], staleTime: Infinity, queryFn: () => call(api.GET("/backups/{id}/files", { params: { path: { id: b.id }, query: path ? { path } : {} } })) });
  const live = useQuery({ ...folderQuery(server.id, path), retry: false });
  const [selected, setSelected] = useState<Set<string | number>>(new Set());
  const [filter, setFilter] = useState("");
  const [asking, setAsking] = useState<Compared[] | null>(null);
  if (query.isPending) return <Waiting />;
  const steps = path ? path.split("/") : [];
  const now = live.data ? live.data.items : codeOf(live.error) === "not_found" ? [] : undefined;
  return (
    <Problem error={query.error} server={server}>
      <QueryView query={query}>
        {(list) => {
          const items = sorted(compare(list.items, live.data?.truncated ? undefined : now));
          const shown = items.filter((e) => e.name.toLowerCase().includes(filter.trim().toLowerCase()));
          const chosen = shown.filter((e) => selected.has(e.name));
          return (
            <Section title={title} description="Bring back single files or folders. Everything else stays as it is now." flush>
              <Inset>
                {(path || items.length > 20) && <Toolbar label="Folder" end={items.length > 20 && <TextField label="Find in this folder" type="search" value={filter} onChange={setFilter} />}>
                  {path && <Breadcrumbs label="Folder" steps={[{ label: "All files", to: inside(b.id, "") }, ...steps.map((label, i) => ({ label, to: inside(b.id, steps.slice(0, i + 1).join("/")) }))]} />}
                </Toolbar>}
                {chosen.length > 0 && <Notice title={`${count(chosen.length, "item")} selected`} actions={<Row><Button small icon="undo" disabled={!ready} onClick={() => setAsking(chosen)}>Restore selected</Button></Row>} />}
                {list.truncated && <Notice tone="warn" title="This folder has too many files to show them all">Restore the whole folder, or download the backup to get the rest.</Notice>}
              </Inset>
              <DataTable label={path ? `Backed up files in ${path}` : "Backed up files"} rows={shown} rowKey={(e) => e.name}
                empty={<EmptyState title={filter ? "Nothing has this name" : "This folder was empty"} />}
                select={{ selected, onChange: setSelected, name: (e) => e.name, allowed: (e) => !e.managed }}
                columns={[
                  { header: "Name", cell: (e) => <FileName icon={iconOf[e.type]} name={e.name} to={e.type === "folder" ? inside(b.id, join(path, e.name)) : undefined} note={e.managed ? <ManagedBy entry={e.managed} server={server} /> : undefined} /> },
                  { header: "Size", numeric: true, cell: (e) => bytes(e.size_bytes) },
                  { header: "On the server now", cell: (e) => <Now entry={e} /> },
                  { header: "Actions", actions: true, cell: (e) => !e.managed && <Button small icon="undo" disabled={!ready} label={`Restore ${e.name}`} onClick={() => setAsking([e])}>Restore</Button> },
                ]} />
            </Section>
          );
        }}
      </QueryView>
      {codeOf(query.error) === "not_found" && path && <Row><LinkButton to={inside(b.id, folderOf(path))}>Open the folder above</LinkButton></Row>}
      {asking && <RestorePart backup={b} server={server} files={asking.map((e) => ({ ...e, name: join(path, e.name) }))} onClose={() => setAsking(null)} />}
    </Problem>
  );
}

function Now({ entry: e }: { entry: Compared }) {
  switch (e.now) {
    case "gone": return <Status tone="warn">Not there</Status>;
    case "changed": return <Status tone="idle">Changed since</Status>;
    case "same": return <Text tone="muted">The same</Text>;
    default: return null;
  }
}

/** Asks before what one player has, or some files, are replaced. */
function RestorePart({ backup: b, server: i, player, files = [], onClose }: { backup: Backup; server: Instance; player?: Player; files?: Compared[]; onClose: () => void }) {
  const navigate = useNavigate();
  const [first, setFirst] = useState(true);
  const [wants, setWants] = useState(true);
  const [seconds, setSeconds] = useState<number | null>(30);
  const [message, setMessage] = useState("");
  const world = files.some((e) => e.world);
  const stopped = i.state === "stopped";
  const restart = !player && !stopped && (wants || world);
  const who = player ? player.name ?? "this player" : "";
  const what = files.length === 1 ? nameOf(files[0]!.name) : count(files.length, "item");
  const newer = (player || world) && worldFit(b.minecraft_version, i.minecraft_version) === "downgrade";
  const run = useAction(() => call(api.POST("/backups/{id}/restore-files", {
    ...at(b),
    body: { ...(player ? { player: player.uuid } : { paths: files.map((e) => e.name) }), backup_first: first, restart, warning_seconds: seconds ?? 0, ...(message ? { message } : {}) },
  })), { quiet: true, changes: [["backups"], ["instances"], ["instance", i.id], ["jobs"]], onSuccess: (batch) => void navigate(`/activity/batches/${batch.id}`) });
  return (
    <ConfirmDialog title={player ? `Restore ${player.name ?? "this player"}?` : `Restore ${what}?`} action="Restore" danger busy={run.isPending} error={messageOf(run.error)} onConfirm={() => run.mutate()} onClose={onClose}
      missing={newer ? `The backup was made with Minecraft ${b.minecraft_version}, and ${i.name} runs ${i.minecraft_version}, which is older and cannot read it.` : null}
      description={player
        ? `${player.name ?? "The player"} gets everything back as it was on ${when(player.saved_at)}.`
        : `${files.length === 1 ? "It goes" : "They go"} back to how ${files.length === 1 ? "it was" : "they were"} on ${when(b.created_at)}. Nothing else on ${i.name} changes.`}>
      {player
        ? <Notice tone="warn" title={`What ${who} has now is replaced`}>{stopped ? "The server stays stopped." : "The server keeps running. If the player is online, they are disconnected for a moment and can join again right after."}</Notice>
        : files.some((e) => e.type === "folder") && <Notice tone="warn" title="A folder becomes exactly as it was">Files that were added to it since the backup are gone. Files that the console manages stay as they are now.</Notice>}
      <CheckboxField label={`Back up ${i.name} first`} hint="Kept for 7 days" checked={first} onChange={setFirst} />
      {!player && !stopped && <CheckboxField label={`Restart ${i.name}`} checked={restart} disabled={world} onChange={setWants}
        hint={world ? "Needed for the files of a world, because a running server would write over them" : "Most files are only read at a start, and some are written again when the server stops"} />}
      {restart && <Text tone="muted" size="small">{whoIsOn(i, "restarts")}</Text>}
      {restart && i.kind === "server" && <WarningFields seconds={seconds} onSeconds={setSeconds} message={message} onMessage={setMessage} />}
    </ConfirmDialog>
  );
}
