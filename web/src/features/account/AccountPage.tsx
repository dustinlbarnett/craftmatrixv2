import { useState } from "react";
import { api, call, messageOf, useAction } from "@/api";
import { useUser } from "@/app/session";
import { Button, Facts, Form, FormActions, Notice, Page, Section, TextField, Time } from "@/components";
import { NewPassword } from "../auth/SignIn";
import { roleNames } from "../users/UsersPage";

export function AccountPage() {
  const user = useUser();
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const change = useAction(() => call(api.PUT("/auth/password", { body: { current_password: current, new_password: next } })), {
    quiet: true, done: "Password changed. Your other devices are signed out", onSuccess: () => { setCurrent(""); setNext(""); },
  });
  return (
    <Page title="Your account">
      <Section title={user.username}>
        <Facts items={[{ label: "Role", value: roleNames[user.role] }, { label: "Sign-in codes", value: "On, from your authenticator app" }, { label: "Created", value: <Time value={user.created_at} /> }]} />
      </Section>
      <Section title="Change password" description="This signs you out on your other devices. If you get a new phone, ask an admin to reset your sign-in codes.">
        <Form onSubmit={() => change.mutate()}>
          <TextField label="Current password" type="password" value={current} onChange={setCurrent} autoComplete="current-password" required />
          <NewPassword value={next} onChange={setNext} />
          {change.error && <Notice tone="bad">{messageOf(change.error)}</Notice>}
          <FormActions><Button submit kind="primary" busy={change.isPending} disabled={next.length < 12}>Change password</Button></FormActions>
        </Form>
      </Section>
    </Page>
  );
}
