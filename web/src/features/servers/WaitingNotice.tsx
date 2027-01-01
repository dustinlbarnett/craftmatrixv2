import { useState } from "react";
import type { Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, EntryList, Notice, TextLink } from "@/components";
import { can, StopDialog } from "./ServerActions";
import { useWaiting } from "./waiting";

/** Lists what the next restart changes, with links to where each was saved. */
export function WaitingNotice({ instance: i }: { instance: Schema["Instance"] }) {
  const waiting = useWaiting(i);
  const operator = useMay("operator", i.id);
  const [asking, setAsking] = useState(false);
  if (waiting.length === 0) return null;
  const stopped = i.state === "stopped" || i.state === "crashed";
  return (
    <>
      <Notice title={`Changes are waiting for the next ${stopped ? "start" : "restart"}`} actions={operator && !stopped && <Button small disabled={!can("restart", i)} onClick={() => setAsking(true)}>Restart now</Button>}>
        <EntryList label="Waiting changes" entries={waiting.map((w) => ({ key: w.key, title: <TextLink to={w.to}>{w.title}</TextLink>, note: w.note }))} />
      </Notice>
      {asking && <StopDialog instance={i} restart onClose={() => setAsking(false)} />}
    </>
  );
}
