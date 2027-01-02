import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { useUser } from "@/app/session";
import { Button, CheckboxField, ChoiceField, ConfirmDialog, DataTable, Dialog, Form, FormActions, Menu, Notice, Page, Section, SelectField, Stack, Status, Tag, Text, TextField, Time, useMissing } from "@/components";
import { NewPassword } from "../auth/SignIn";
import { QueryView } from "../QueryView";
import { above, lacks, needed, roleNames, same, serversIn, type Access } from "./access";

type User = Schema["User"];
const roles = [
  { value: "limited", label: "Chosen servers only", description: "Sees nothing but the servers that you pick below, with a role for each." },
  { value: "viewer", label: "Viewer", description: "Sees servers, hosts, performance, plugins and activity. Cannot read logs." },
  { value: "operator", label: "Operator", description: "Also starts, stops and restarts servers, kicks players, manages schedules and reads logs." },
  { value: "admin", label: "Admin", description: "Can do everything, including deploying, deleting and managing accounts." },
] as const;

type Open = { what: "role" | "reset" | "disable" | "delete"; user: User } | { what: "new" } | null;

export function UsersPage() {
  const me = useUser();
  const users = useQuery(queries.users());
  const [open, setOpen] = useState<Open>(null);
  const instances = useQuery(queries.instances());
  const close = () => setOpen(null);
  const enable = useAction((u: User) => call(api.PATCH("/users/{id}", { params: { path: { id: u.id } }, body: { disabled: false } })), { changes: [["users"]], done: (u) => `${u.username} can sign in again` });
  return (
    <Page title="Users" description="Everyone who can sign in here. Each account needs an authenticator app." actions={<Button kind="primary" icon="add" onClick={() => setOpen({ what: "new" })}>New user</Button>}>
      <Section flush>
        <QueryView query={users}>
          {(all) => (
            <DataTable label="Users" rows={all} rowKey={(u) => u.id} columns={[
              { header: "Name", cell: (u) => <><Text strong>{u.username}</Text> {u.id === me.id && <Tag>You</Tag>}</> },
              { header: "Role", cell: (u) => <Stack gap="none"><Text>{roleNames[u.role]}</Text>{u.servers.length > 0 && <Text tone="muted" size="small">{serversIn(u.servers, instances.data ?? [])}</Text>}</Stack> },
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
  const [access, setAccess] = useState<Access>({ role: "viewer", servers: [] });
  const create = useAction(() => call(api.POST("/users", { body: { username, ...needed(access), temporary_password: password } })), { quiet: true, changes: [["users"]], done: `${username} can sign in now`, onSuccess: onClose });
  const { guard, notice } = useMissing(lacks(access) ? "Add a server." : null);
  return (
    <Dialog title="New user" onClose={onClose}>
      <Form onSubmit={guard(() => create.mutate())}>
        <TextField label="User name" value={username} onChange={setUsername} pattern="[A-Za-z0-9._\-]{3,32}" maxLength={32} hint="3 to 32 letters, digits, dots, dashes or underscores" required />
        <AccessFields value={access} onChange={setAccess} />
        <NewPassword label="Temporary password" value={password} onChange={setPassword} />
        <Text tone="muted" size="small">Pass it on safely. They choose their own at the first sign-in.</Text>
        {create.error && <Notice tone="bad">{messageOf(create.error)}</Notice>}
        {notice}
        <FormActions><Button onClick={onClose}>Cancel</Button><Button submit kind="primary" busy={create.isPending}>Create user</Button></FormActions>
      </Form>
    </Dialog>
  );
}

function ChangeRole({ user, onClose }: { user: User; onClose: () => void }) {
  const before = { role: user.role, servers: user.servers };
  const [access, setAccess] = useState<Access>(before);
  const { role } = access;
  const save = useAction(() => call(api.PATCH("/users/{id}", { params: { path: { id: user.id } }, body: needed(access) })), { quiet: true, changes: [["users"], ["session"]], done: role === user.role || role === "limited" ? `The access of ${user.username} is changed` : `${user.username} is now ${roleNames[role].toLowerCase()}`, onSuccess: onClose });
  return (
    <ConfirmDialog title={`Role of ${user.username}`} action="Save" busy={save.isPending} missing={lacks(access) ? "Add a server." : same(needed(access), before) ? "Choose another role." : null} error={messageOf(save.error)} onConfirm={() => save.mutate()} onClose={onClose}>
      <AccessFields value={access} onChange={setAccess} />
    </ConfirmDialog>
  );
}

/** The role for all servers, and those on single ones that add to it. */
function AccessFields({ value: { role, servers }, onChange }: { value: Access; onChange: (value: Access) => void }) {
  const all = useQuery(queries.instances()).data ?? [];
  const offered = above(role);
  const set = (list: Access["servers"]) => onChange({ role, servers: list });
  const shown = needed({ role, servers }).servers;
  const left = all.filter((i) => !shown.some((s) => s.instance_id === i.id));
  return (
    <>
      <ChoiceField label="Role" value={role} onChange={(next) => onChange({ role: next, servers })} options={[...roles]} />
      {role !== "admin" && (
        <Stack gap="tight">
          <Text strong>{role === "limited" ? "Their servers" : "More on single servers"}</Text>
          {shown.map((s) => {
            const name = all.find((i) => i.id === s.instance_id)?.name ?? "a server";
            return (
              <SelectField<Schema["ServerRole"] | "none"> key={s.instance_id} label={`Role on ${name}`} value={s.role}
                onChange={(next) => set(servers.flatMap((x) => (x.instance_id !== s.instance_id ? [x] : next === "none" ? [] : [{ ...x, role: next }])))}
                options={[...offered.map((r) => ({ value: r, label: roleNames[r] })), { value: "none", label: role === "limited" ? "No access" : `Only ${roleNames[role]}` }]} />
            );
          })}
          {left.length > 0 && <SelectField label={role === "limited" ? "Add a server" : "Give them more on a server"} value="" placeholder="Choose a server or proxy" options={left.map((i) => ({ value: i.id, label: i.kind === "proxy" ? `${i.name} (proxy)` : i.name }))}
            onChange={(id) => set([...servers.filter((x) => x.instance_id !== id), { instance_id: id, role: offered.includes("operator") ? "operator" : "admin" }])} />}
          {shown.some((s) => s.role === "admin") && <Text tone="muted" size="small">An admin of one server changes its settings, files and plugins, and restores its backups. That lets them run programs in it and read its secrets, so choose people you trust. They cannot remove it, or change its memory and how players join.</Text>}
        </Stack>
      )}
    </>
  );
}

function ResetSignIn({ user, onClose }: { user: User; onClose: () => void }) {
  const [password, setPassword] = useState("");
  const [clear, setClear] = useState(false);
  const save = useAction(() => call(api.PUT("/users/{id}/credentials", { params: { path: { id: user.id } }, body: { temporary_password: password, clear_mfa: clear } })), { quiet: true, changes: [["users"]], done: `${user.username} has a temporary password`, onSuccess: onClose });
  return (
    <ConfirmDialog title={`Reset sign-in of ${user.username}?`} action="Reset" busy={save.isPending} error={messageOf(save.error)} onConfirm={() => save.mutate()} onClose={onClose} description="They are signed out everywhere and choose a new password when they return.">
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
