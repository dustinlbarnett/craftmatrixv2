import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useSearchParams } from "react-router";
import { queries, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, EmptyState, LinkButton, Section } from "@/components";
import { QueryView } from "../QueryView";
import { useServer } from "../servers/ServerPage";
import { BackupDialog, BackupTable } from "./Backups";
import { Contents } from "./Contents";
import { OnlyOnHost } from "./Copies";
import { canBackUp } from "./targets";

export function BackupsTab() {
  const [search] = useSearchParams();
  const open = search.get("backup");
  return open ? <OpenBackup id={open} /> : <List />;
}

function OpenBackup({ id }: { id: string }) {
  const server = useServer();
  const backups = useQuery(queries.backups());
  return (
    <QueryView query={backups}>
      {(all) => {
        const b = all.find((x) => x.id === id && x.instance_id === server.id);
        return b?.state === "ready" ? <Contents backup={b} server={server} /> : <EmptyState title="This backup does not exist" actions={<LinkButton to="?">All backups</LinkButton>}>It may have been deleted.</EmptyState>;
      }}
    </QueryView>
  );
}

function List() {
  const i = useServer();
  const operator = useMay("operator", i.id);
  const host = useQuery(queries.host(i.host_id));
  const [asking, setAsking] = useState(false);
  const ready = canBackUp(i) && host.data?.status === "online";
  const own = (b: Schema["Backup"]) => b.instance_id === i.id || b.volume_id === i.volume_id;
  return (
    <>
      <OnlyOnHost show={own} />
      <Section title="Backups" flush actions={operator && i.state !== "removed" && (
        <>
          <LinkButton to="/groups" icon="schedules">Schedules</LinkButton>
          <Button kind="primary" icon="data" disabled={!ready} onClick={() => setAsking(true)}>Back up now</Button>
        </>
      )}>
        <BackupTable show={own} empty={<EmptyState title="No backups yet">Make one now, or add a schedule that makes them for you.</EmptyState>} />
      </Section>
      {asking && <BackupDialog instance={i} onClose={() => setAsking(false)} />}
    </>
  );
}
