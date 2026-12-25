import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, queries, useAction, type Schema } from "@/api";
import { Button, Columns, EntryList, Form, IconButton, Notice, Section, Text, TextField } from "@/components";
import { QueryView } from "../QueryView";
import { useServer } from "./ServerPage";

type Change = Schema["PlayerChange"];

export function PlayersTab() {
  const server = useServer();
  const query = useQuery(queries.players(server.id));
  const change = useAction((c: Change) => call(api.POST("/instances/{id}/players", { params: { path: { id: server.id } }, body: { changes: [c] } })), { changes: [["instance", server.id]] });
  const off = server.state !== "running" || server.active_job_id !== null || change.isPending;
  const list = { off, onChange: (c: Change) => change.mutateAsync(c) };
  return (
    <>
      {server.state !== "running" && <Notice>Start the server to change these lists. They live in the server's own files.</Notice>}
      <QueryView query={query}>
        {(p) => (
          <Columns>
            <Players {...list} title="Whitelist" add="whitelist_add" remove="whitelist_remove" names={p.whitelist.map((name) => ({ name }))}
              hint={server.settings.whitelist_enabled ? "Only these players can join." : "The whitelist is off, so everyone can join. Turn it on under Settings."} />
            <Players {...list} title="Operators" add="operator_add" remove="operator_remove" names={p.operators.map((name) => ({ name }))} hint="They can use every command in the game." />
            <Players {...list} title="Bans" add="ban" remove="unban" names={p.bans} hint="They cannot join." reason />
          </Columns>
        )}
      </QueryView>
    </>
  );
}

function Players({ title, hint, names, add, remove, reason, off, onChange }: {
  title: string; hint: string; names: { name: string; reason?: string | null }[]; add: Change["action"]; remove: Change["action"]; reason?: boolean; off: boolean; onChange: (c: Change) => Promise<unknown>;
}) {
  const [name, setName] = useState("");
  const [why, setWhy] = useState("");
  function submit() {
    onChange({ action: add, name, ...(why ? { reason: why } : {}) }).then(() => { setName(""); setWhy(""); }, () => { /* already reported */ });
  }
  return (
    <Section title={title} description={hint}>
      <Form onSubmit={submit}>
        {names.length === 0 ? <Text tone="muted">Nobody</Text> : (
          <EntryList label={title} entries={names.map((n) => ({
            key: n.name, title: n.name, note: n.reason,
            end: <IconButton icon="close" label={`Remove ${n.name} from ${title.toLowerCase()}`} disabled={off} onClick={() => void onChange({ action: remove, name: n.name }).catch(() => { /* already reported */ })} />,
          }))} />
        )}
        <TextField label="Player name" value={name} onChange={setName} pattern="[A-Za-z0-9_]{3,16}" maxLength={16} disabled={off} required />
        {reason && <TextField label="Reason" value={why} onChange={setWhy} maxLength={100} disabled={off} optional />}
        <Button submit icon={reason ? "ban" : "add"} disabled={off || !name}>{reason ? "Ban" : "Add"}</Button>
      </Form>
    </Section>
  );
}
