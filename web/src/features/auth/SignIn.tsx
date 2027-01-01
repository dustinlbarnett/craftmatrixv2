import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Navigate, useLocation } from "react-router";
import { api, call, codeOf, messageOf, queries, setCsrf, useAction, type Schema } from "@/api";
import { Button, CheckboxField, CopyText, Form, GateLayout, Loading, Notice, QrCode, Stack, Text, TextField } from "@/components";

/** Everything between opening the console and being signed in. */
export function SignIn() {
  const client = useQueryClient();
  // The state of the page that the person was on comes back with it, such as the step of a form.
  const { from = "/servers", state } = (useLocation().state as { from?: string; state?: unknown } | null) ?? {};
  const session = useQuery(queries.session());
  const setup = useQuery(queries.setup());
  // Recovery codes are shown once, so the person confirms before moving on.
  const [codes, setCodes] = useState<string[] | null>(null);

  function enter(next: Schema["Session"]) {
    setCsrf(next.csrf_token);
    client.setQueryData(queries.session().queryKey, next);
  }

  if (codes) return <RecoveryCodes codes={codes} onDone={() => void client.invalidateQueries({ queryKey: ["session"] }).then(() => setCodes(null))} />;
  if (session.isPending || setup.isPending) return <Loading label="Opening the console" />;
  if (setup.data?.needed) return <FirstAdmin onDone={() => client.setQueryData(queries.setup().queryKey, { needed: false })} />;
  if (session.data) setCsrf(session.data.csrf_token);

  // A failed refresh keeps the old data, and then the person has to start again.
  switch (session.isError ? undefined : session.data?.next_step) {
    case "none":
      return <Navigate to={from} state={state} replace />;
    case "enter_mfa":
      return <EnterCode onDone={enter} onBack={() => void client.resetQueries({ queryKey: ["session"] })} />;
    case "enroll_mfa":
      return <SetUpCodes onDone={setCodes} />;
    case "change_password":
      return <ReplacePassword onDone={() => void client.invalidateQueries({ queryKey: ["session"] })} />;
    default:
      return <Password onDone={enter} />;
  }
}

function Password({ onDone }: { onDone: (s: Schema["Session"]) => void }) {
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const login = useAction(() => call(api.POST("/auth/login", { body: { username, password } })), { quiet: true, onSuccess: onDone });
  return (
    <GateLayout title="Sign in">
      <Form onSubmit={() => login.mutate()}>
        <TextField label="User name" value={username} onChange={setUsername} autoComplete="username" autoFocus required />
        <TextField label="Password" type="password" value={password} onChange={setPassword} autoComplete="current-password" required />
        <Failure error={login.error} />
        <Button submit kind="primary" busy={login.isPending}>Continue</Button>
      </Form>
    </GateLayout>
  );
}

function EnterCode({ onDone, onBack }: { onDone: (s: Schema["Session"]) => void; onBack: () => void }) {
  const [code, setCode] = useState("");
  const [recovery, setRecovery] = useState(false);
  const [trust, setTrust] = useState(false);
  const verify = useAction(() => call(api.POST("/auth/mfa", { body: { code: code.trim(), trust_device: trust } })), { quiet: true, onSuccess: onDone });
  const signOut = useAction(() => call(api.DELETE("/auth/session")), { onSuccess: onBack });
  return (
    <GateLayout title="Enter your code" description={recovery ? "Each recovery code works once." : "Open your authenticator app and enter the 6-digit code for CraftMatrix."}>
      <Form onSubmit={() => verify.mutate()}>
        {recovery
          ? <TextField key="recovery" label="Recovery code" value={code} onChange={setCode} mono autoFocus required />
          : <TextField key="code" label="6-digit code" value={code} onChange={setCode} inputMode="numeric" pattern="[0-9]{6}" maxLength={6} autoComplete="one-time-code" mono autoFocus required />}
        <CheckboxField label="Trust this device for 30 days" hint="Next time, only your password is needed here. Leave this off on a shared computer." checked={trust} onChange={setTrust} />
        <Failure error={verify.error} />
        <Button submit kind="primary" busy={verify.isPending}>Sign in</Button>
        <Button kind="quiet" onClick={() => { setRecovery(!recovery); setCode(""); }}>{recovery ? "Use your authenticator app" : "Use a recovery code"}</Button>
        <Button kind="quiet" onClick={() => signOut.mutate()}>Sign in as someone else</Button>
      </Form>
    </GateLayout>
  );
}

function SetUpCodes({ onDone }: { onDone: (codes: string[]) => void }) {
  const [code, setCode] = useState("");
  const secret = useQuery({ queryKey: ["mfa-enrollment"], queryFn: () => call(api.POST("/auth/mfa/enrollment")), staleTime: Infinity, gcTime: 0, refetchOnWindowFocus: false });
  const confirm = useAction(() => call(api.PUT("/auth/mfa/enrollment", { body: { code } })), { quiet: true, onSuccess: (out) => onDone(out.recovery_codes) });
  return (
    <GateLayout title="Set up sign-in codes" description="Every account needs an authenticator app, such as Google Authenticator, 1Password or Aegis.">
      <Form onSubmit={() => confirm.mutate()}>
        <Failure error={secret.error} />
        {secret.isPending && <Loading />}
        {secret.data && (
          <Stack>
            <QrCode label="Scan this with your authenticator app" text={secret.data.otpauth_uri} />
            <CopyText label="Key to type instead" text={secret.data.secret} />
          </Stack>
        )}
        <TextField label="6-digit code from the app" value={code} onChange={setCode} inputMode="numeric" pattern="[0-9]{6}" maxLength={6} autoComplete="one-time-code" mono required />
        <Failure error={confirm.error} />
        <Button submit kind="primary" busy={confirm.isPending} disabled={!secret.data}>Turn on</Button>
      </Form>
    </GateLayout>
  );
}

function RecoveryCodes({ codes, onDone }: { codes: string[]; onDone: () => void }) {
  const [saved, setSaved] = useState(false);
  return (
    <GateLayout title="Save your recovery codes" description="They let you in if you lose your phone. Each works once, and they are not shown again.">
      <Form onSubmit={onDone}>
        <CopyText label="Recovery codes" text={codes.join("\n")} secret />
        <CheckboxField label="I saved these codes somewhere safe" checked={saved} onChange={setSaved} />
        <Button submit kind="primary" disabled={!saved}>Go to the console</Button>
      </Form>
    </GateLayout>
  );
}

function ReplacePassword({ onDone }: { onDone: () => void }) {
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const change = useAction(() => call(api.PUT("/auth/password", { body: { current_password: current, new_password: next } })), { quiet: true, onSuccess: onDone });
  return (
    <GateLayout title="Choose a new password" description="An admin gave you a temporary password. Replace it with your own.">
      <Form onSubmit={() => change.mutate()}>
        <TextField label="Temporary password" type="password" value={current} onChange={setCurrent} autoComplete="current-password" autoFocus required />
        <NewPassword value={next} onChange={setNext} />
        <Failure error={change.error} />
        <Button submit kind="primary" busy={change.isPending} disabled={next.length < 12}>Save password</Button>
      </Form>
    </GateLayout>
  );
}

function FirstAdmin({ onDone }: { onDone: () => void }) {
  const [token, setToken] = useState("");
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const create = useAction(() => call(api.POST("/setup", { body: { setup_token: token.trim(), username, password } })), { quiet: true, onSuccess: onDone });
  return (
    <GateLayout title="Create the first admin" description={<>The installer showed a setup token at the end. To see it again, run <Text mono>sudo ./craftmatrix token</Text> on the control plane.</>}>
      <Form onSubmit={() => create.mutate()}>
        <TextField label="Setup token" value={token} onChange={setToken} mono autoFocus required />
        <TextField label="User name" value={username} onChange={setUsername} autoComplete="username" pattern="[A-Za-z0-9._\-]{3,32}" hint="3 to 32 letters, digits, dots, dashes or underscores" required />
        <NewPassword value={password} onChange={setPassword} />
        <Failure error={create.error} />
        <Button submit kind="primary" busy={create.isPending} disabled={password.length < 12}>Create account</Button>
      </Form>
    </GateLayout>
  );
}

export function NewPassword({ value, onChange, label = "New password" }: { value: string; onChange: (v: string) => void; label?: string }) {
  return <TextField label={label} type="password" value={value} onChange={onChange} autoComplete="new-password" hint="At least 12 characters" maxLength={256} required />;
}

function Failure({ error }: { error: unknown }) {
  if (!error) return null;
  if (codeOf(error) === "rate_limited") return <Notice tone="bad" title="Too many attempts"><Text>Wait a little before you try again.</Text></Notice>;
  return <Notice tone="bad">{messageOf(error)}</Notice>;
}
