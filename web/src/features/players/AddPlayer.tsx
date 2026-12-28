import { useState, type ReactNode } from "react";
import { Button, Form, TextField } from "@/components";

/** Names a player, with a reason for a ban. The fields empty once it worked. */
export function AddPlayer({ ban, bedrock, off, busy, onAdd, where, problem, children }: { ban: boolean; /** Gamertags can be longer and have spaces. */ bedrock?: boolean; /** Ends the text of the button, such as "on this server". */ where?: string; /** Why this name cannot be added, if so. */ problem?: (name: string) => string | null; off?: boolean; busy?: boolean; onAdd: (player: { name: string; reason?: string }) => Promise<unknown>; children?: ReactNode }) {
  const [name, setName] = useState("");
  const [reason, setReason] = useState("");
  function submit() {
    onAdd({ name: name.trim(), ...(reason ? { reason } : {}) }).then(() => { setName(""); setReason(""); }, () => { /* already reported */ });
  }
  return (
    <Form onSubmit={submit}>
      <TextField label={bedrock ? "Gamertag" : "Player name"} value={name} onChange={setName} error={problem?.(name)} {...(bedrock ? { maxLength: 20 } : { pattern: "[A-Za-z0-9_]{3,16}", maxLength: 16 })} disabled={off} required />
      {ban && <TextField label="Reason" value={reason} onChange={setReason} maxLength={100} disabled={off} optional />}
      {children}
      <Button submit icon={ban ? "ban" : "add"} disabled={off || !name} busy={busy}>{[ban ? "Ban" : "Add", where].filter(Boolean).join(" ")}</Button>
    </Form>
  );
}
