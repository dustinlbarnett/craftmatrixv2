import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { queries, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, EmptyState, LinkButton, Section } from "@/components";
import { useServer } from "../servers/ServerPage";
import { BackupDialog, BackupTable } from "./Backups";
import { OnlyOnHost } from "./Copies";

export function BackupsTab() {
  const i = useServer();
  const operator = useMay("operator");
  const host = useQuery(queries.host(i.host_id));
  const [asking, setAsking] = useState(false);
  const ready = ["running", "unhealthy", "stopped", "crashed"].includes(i.state) && !i.active_job_id && host.data?.status === "online";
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
