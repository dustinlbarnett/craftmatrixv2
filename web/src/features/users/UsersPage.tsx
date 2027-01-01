import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { useUser } from "@/app/session";
import { Button, CheckboxField, ChoiceField, ConfirmDialog, DataTable, Dialog, Form, FormActions, Menu, Notice, Page, Section, Stack, Status, Tag, Text, TextField, Time } from "@/components";
import { NewPassword } from "../auth/SignIn";
import { QueryView } from "../QueryView";

type User = Schema["User"];
export const roleNames: Record<Schema["Role"], string> = { viewer: "Viewer", operator: "Operator", admin: "Admin" };
const roles = [
  { value: "viewer", label: "Viewer", description: "Sees servers, hosts, performance, plugins and activity. Cannot read logs." },
  { value: "operator", label: "Operator", description: "Also starts, stops and restarts servers, kicks players, manages schedules and reads logs." },
  { value: "admin", label: "Admin", description: "Can do everything, including deploying, deleting and managing accounts." },
] as const;

type Open = { what: "role" | "reset" | "disable" | "delete"; user: User } | { what: "new" } | null;

export function UsersPage() {
  const me = useUser();
  const users = useQuery(queries.users());
  const [open, setOpen] = useState<Open>(null);
  const close = () => setOpen(null);
  const enable = useAction((u: User) => call(api.PATCH("/users/{id}", { params: { path: { id: u.id } }, body: { disabled: false } })), { changes: [["users"]], done: (u) => `${u.username} can sign in again` });
  return (
    <Page title="Users" description="Everyone who can sign in here. Each account needs an authenticator app." actions={<Button kind="primary" icon="add" onClick={() => setOpen({ what: "new" })}>New user</Button>}>
      <Section flush>
        <QueryView query={users}>
          {(all) => (
            <DataTable label="Users" rows={all} rowKey={(u) => u.id} columns={[
              { header: "Name", cell: (u) => <><Text strong>{u.username}</Text> {u.id === me.id && <Tag>You</Tag>}</> },
              { header: "Role", cell: (u) => roleNames[u.role] },
              { header: "State", cell: (u) => u.disabled ? <Status tone="idle">Turned off</Status> : u.mfa_enabled ? <Status tone="good">Active</Status> : <Status tone="warn">Has not set up codes</Status> },
              { header: "Created", cell: (u) => <Time value={u.created_at} /> },
              {
                header: "Actions", actions: true,
                cell: (u) => <Menu label={`Actions for ${u.username}`} items={[
                  { label: "Change role", icon: "users", onSelect: () => setOpen({ what: "role", user: u }) },
                  { label: "Reset sign-in", icon: "key", onSelect: () => setOpen({ what: "reset", user: u }) },
                  u.disabled ? { label: "Turn on", icon: "done", onSelect: () => enable.mutate(u) } : { label: "Turn off", icon: "ban", onSelect: () => setOpen({ what: "disable", user: u }) },
                  "separator",
                  { label: "Delete", icon: "remove", danger: true, onSelect: () => setOpen({ what: "delete", user: u }) },
                ]} />,
              },
            ]} />
          )}
        </QueryView>
      </Section>
      {open?.what === "new" && <NewUser onClose={close} />}
      {open?.what === "role" && <ChangeRole user={open.user} onClose={close} />}
      {open?.what === "reset" && <ResetSignIn user={open.user} onClose={close} />}
      {(open?.what === "disable" || open?.what === "delete") && <TakeAccess user={open.user} forGood={open.what === "delete"} onClose={close} />}
    </Page>
  );
}

function NewUser({ onClose }: { onClose: () => void }) {
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [role, setRole] = useState<Schema["Role"]>("viewer");
  const create = useAction(() => call(api.POST("/users", { body: { username, role, temporary_password: password } })), { quiet: true, changes: [["users"]], done: `${username} can sign in now`, onSuccess: onClose });
  return (
    <Dialog title="New user" onClose={onClose}>
      <Form onSubmit={() => create.mutate()}>
        <TextField label="User name" value={username} onChange={setUsername} pattern="[A-Za-z0-9._\-]{3,32}" maxLength={32} hint="3 to 32 letters, digits, dots, dashes or underscores" required />
        <ChoiceField label="Role" value={role} onChange={setRole} options={[...roles]} />
        <NewPassword label="Temporary password" value={password} onChange={setPassword} />
        <Text tone="muted" size="small">Pass it on safely. They choose their own at the first sign-in.</Text>
        {create.error && <Notice tone="bad">{messageOf(create.error)}</Notice>}
        <FormActions><Button onClick={onClose}>Cancel</Button><Button submit kind="primary" busy={create.isPending} disabled={password.length < 12}>Create user</Button></FormActions>
      </Form>
    </Dialog>
  );
}

function ChangeRole({ user, onClose }: { user: User; onClose: () => void }) {
  const [role, setRole] = useState(user.role);
  const save = useAction(() => call(api.PATCH("/users/{id}", { params: { path: { id: user.id } }, body: { role } })), { quiet: true, changes: [["users"], ["session"]], done: `${user.username} is now ${roleNames[role].toLowerCase()}`, onSuccess: onClose });
  return (
    <ConfirmDialog title={`Role of ${user.username}`} action="Save" busy={save.isPending} disabled={role === user.role} error={messageOf(save.error)} onConfirm={() => save.mutate()} onClose={onClose}>
      <ChoiceField label="Role" value={role} onChange={setRole} options={[...roles]} />
    </ConfirmDialog>
  );
}

function ResetSignIn({ user, onClose }: { user: User; onClose: () => void }) {
  const [password, setPassword] = useState("");
  const [clear, setClear] = useState(false);
  const save = useAction(() => call(api.PUT("/users/{id}/credentials", { params: { path: { id: user.id } }, body: { temporary_password: password, clear_mfa: clear } })), { quiet: true, changes: [["users"]], done: `${user.username} has a temporary password`, onSuccess: onClose });
  return (
    <ConfirmDialog title={`Reset sign-in of ${user.username}?`} action="Reset" busy={save.isPending} disabled={password.length < 12} error={messageOf(save.error)} onConfirm={() => save.mutate()} onClose={onClose} description="They are signed out everywhere and choose a new password when they return.">
      <Stack>
        <NewPassword label="Temporary password" value={password} onChange={setPassword} />
        <CheckboxField label="They lost their authenticator app" hint="They set up a new one at the next sign-in" checked={clear} onChange={setClear} />
      </Stack>
    </ConfirmDialog>
  );
}

function TakeAccess({ user, forGood, onClose }: { user: User; forGood: boolean; onClose: () => void }) {
  const at = { params: { path: { id: user.id } } };
  const run = useAction<unknown>(() => (forGood ? call(api.DELETE("/users/{id}", at)) : call(api.PATCH("/users/{id}", { ...at, body: { disabled: true } }))), {
    quiet: true, changes: [["users"]], done: forGood ? `${user.username} was deleted` : `${user.username} can no longer sign in`, onSuccess: onClose,
  });
  return (
    <ConfirmDialog title={`${forGood ? "Delete" : "Turn off"} ${user.username}?`} danger action={forGood ? "Delete user" : "Turn off"} busy={run.isPending} error={messageOf(run.error)} onConfirm={() => run.mutate()} onClose={onClose}
      description={forGood ? "The account is gone for good. The audit log keeps the name." : "They are signed out and cannot sign in until you turn the account on again."} />
  );
}
