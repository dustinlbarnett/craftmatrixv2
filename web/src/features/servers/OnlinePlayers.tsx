import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, codeOf, messageOf, queries, useAction } from "@/api";
import { useMay } from "@/app/session";
import { Button, ConfirmDialog, EmptyState, EntryList, LinkButton, Section, Stack, Text, TextField } from "@/components";
import { count } from "@/lib/format";
import { QueryView } from "../QueryView";
import { useServer } from "./ServerPage";

/** Who plays on the server now, each with a button to kick them. */
export function OnlinePlayers() {
  const server = useServer();
  const runs = !["stopped", "crashed", "missing"].includes(server.state);
  return (
    <Section title="Online now">
      {runs ? <Names /> : <Text tone="muted">The server is not running, so nobody can be online.</Text>}
    </Section>
  );
}

function Names() {
  const server = useServer();
  const query = useQuery(queries.onlinePlayers(server.id, server.players?.online));
  const hosts = useMay("viewer");
  const [kicking, setKicking] = useState<string | null>(null);
  if (codeOf(query.error) === "agent_outdated") {
    return <EmptyState title="The agent on this host is too old to show names" actions={hosts && <LinkButton to={`/hosts/${server.host_id}`}>Open the host</LinkButton>}>{hosts ? "Update the agent to see who is online." : "An Admin can update it."}</EmptyState>;
  }
  return (
    <QueryView query={query}>
      {({ online, names }) => (
        <Stack>
          {online === 0 && <Text tone="muted">Nobody</Text>}
          {names.length > 0 && (
            <EntryList label="Online now" entries={names.map((name) => ({
              key: name, title: name, end: <Button small icon="signOut" label={`Kick ${name}`} onClick={() => setKicking(name)}>Kick</Button>,
            }))} />
          )}
          {online > names.length && <Text tone="muted" size="small">{names.length ? `And ${count(online - names.length, "more player")}, whose names the server did not give.` : `${count(online, "player")}, but the server did not give their names.`}</Text>}
          {kicking && <KickDialog name={kicking} onClose={() => setKicking(null)} />}
        </Stack>
      )}
    </QueryView>
  );
}

function KickDialog({ name, onClose }: { name: string; onClose: () => void }) {
  const server = useServer();
  const admin = useMay("admin", server.id);
  const [reason, setReason] = useState("");
  const instead = server.software === "bedrock" ? "Use the whitelist to keep them out." : admin ? "Ban them to keep them out." : "An Admin can ban them to keep them out.";
  const kick = useAction(() => call(api.POST("/instances/{id}/kick", { params: { path: { id: server.id } }, body: { name, ...(reason ? { reason } : {}) } })), {
    quiet: true, done: `${name} was kicked`, changes: [["instance", server.id, "online"]], onSuccess: onClose,
  });
  return (
    <ConfirmDialog title={`Kick ${name}?`} action="Kick" danger busy={kick.isPending} error={messageOf(kick.error)} onConfirm={() => kick.mutate()} onClose={onClose}
      description={`They are disconnected${server.proxy_id ? ", or moved to another server of the proxy," : ","} but can join again. ${instead}`}>
      <TextField label="Reason" value={reason} onChange={setReason} maxLength={100} hint="Shown to the player" optional />
    </ConfirmDialog>
  );
}
