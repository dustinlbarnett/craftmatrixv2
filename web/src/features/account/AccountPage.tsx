import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, messageOf, queries, useAction } from "@/api";
import { useUser } from "@/app/session";
import { Button, ChoiceField, Facts, Form, FormActions, Notice, Page, Section, TextField, ThemePreview, Time } from "@/components";
import { setTheme, themes, useLook } from "@/theme";
import { NewPassword } from "../auth/SignIn";
import { roleNames, serversIn } from "../users/access";

export function AccountPage() {
  const user = useUser();
  const instances = useQuery(queries.instances()).data ?? [];
  const { theme } = useLook();
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const change = useAction(() => call(api.PUT("/auth/password", { body: { current_password: current, new_password: next } })), {
    quiet: true, done: "Password changed. Your other devices are signed out", onSuccess: () => { setCurrent(""); setNext(""); },
  });
  const forget = useAction(() => call(api.DELETE("/auth/trusted-devices")), { done: "All your devices ask for a code at the next sign-in" });
  return (
    <Page title="Your account">
      <Section title={user.username}>
        <Facts items={[{ label: "Role", value: roleNames[user.role] }, ...(user.servers.length > 0 ? [{ label: "Single servers", value: serversIn(user.servers, instances) }] : []), { label: "Sign-in codes", value: "On, from your authenticator app" }, { label: "Created", value: <Time value={user.created_at} /> }]} />
      </Section>
      <Section title="Color theme" description="The colors of Minecraft biomes. Each works in light and dark mode, and your choice is saved in this browser.">
        <ChoiceField label="Theme" value={theme} onChange={setTheme} inline options={themes.map((t) => ({ value: t.name, label: t.label, preview: <ThemePreview theme={t.name} /> }))} />
      </Section>
      <Section title="Trusted devices" description="Devices you chose to trust ask only for your password for 30 days. If you lost one or trusted it by mistake, forget them all and change your password.">
        <FormActions><Button busy={forget.isPending} onClick={() => forget.mutate()}>Forget trusted devices</Button></FormActions>
      </Section>
      <Section title="Change password" description="This signs you out on your other devices, and they ask for a code again. If you get a new phone, ask an admin to reset your sign-in codes.">
        <Form onSubmit={() => change.mutate()}>
          <TextField label="Current password" type="password" value={current} onChange={setCurrent} autoComplete="current-password" required />
          <NewPassword value={next} onChange={setNext} />
          {change.error && <Notice tone="bad">{messageOf(change.error)}</Notice>}
          <FormActions><Button submit kind="primary" busy={change.isPending}>Change password</Button></FormActions>
        </Form>
      </Section>
    </Page>
  );
}
