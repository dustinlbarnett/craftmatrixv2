import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import {
  Button, CheckboxField, ChoiceField, CopyText, FieldRow, Form, FormActions, LinkButton, List, Notice, NumberField, Page, Section, Stack, Status, Text, TextField, TextLink, Time, WizardSteps,
} from "@/components";
import { useKept } from "../drafts";
import { HostWarnings } from "./HostsPage";
import { InstallCommand } from "./AgentUpdate";

type Enrollment = Schema["HostEnrollment"];
const parent = { to: "/hosts", label: "Hosts" };

export function AddHostPage() {
  const [enrollment, setEnrollment] = useState<Enrollment | null>(null);
  const host = useQuery({ ...queries.host(enrollment?.host.id ?? ""), enabled: enrollment !== null, refetchInterval: (q) => (q.state.data?.status === "online" ? false : 5_000) });
  const online = host.data?.status === "online";
  return (
    <Page title="Add host" parent={parent}>
      <WizardSteps steps={["Describe the host", "Run the installer", "Connected"]} current={!enrollment ? 0 : online ? 2 : 1} />
      {!enrollment ? <Describe onDone={setEnrollment} />
        : online ? <Connected host={host.data!} />
        : <Install enrollment={enrollment} host={host.data ?? enrollment.host} onRenew={setEnrollment} />}
    </Page>
  );
}

function Describe({ onDone }: { onDone: (e: Enrollment) => void }) {
  const form = useKept("host", () => ({
    name: "", address: "", port: 9443 as number | null, firewalled: false, chosen: "wireguard" as Schema["NetworkMode"], privateAddress: "", endpoint: "",
    first: 25600 as number | null, last: 25699 as number | null,
  }));
  const { set } = form;
  const { name, address, port, firewalled, chosen, privateAddress, endpoint, first, last } = form.value;
  const mode = firewalled ? "wireguard" : chosen;
  const range = useQuery(queries.wireguard());
  const create = useAction(() => call(api.POST("/hosts", {
    body: {
      name: name.trim(), agent_address: address.trim() || undefined, behind_firewall: firewalled, agent_port: port ?? undefined, network_mode: mode, backend_port_min: first ?? undefined, backend_port_max: last ?? undefined,
      ...(mode === "shared" ? { private_address: privateAddress.trim() || null } : endpoint.trim() && !firewalled ? { wireguard_endpoint: endpoint.trim() } : {}),
    },
  })), { quiet: true, changes: [["hosts"]], onSuccess: (made) => { form.finish(); onDone(made); } });
  return (
    <Section>
      <Form onSubmit={() => create.mutate()}>
        {form.notice}
        <Text tone="muted">You need root access to a machine with a current Ubuntu LTS, Debian or Rocky Linux. The <TextLink to="/guide.html#add-a-game-host">install guide</TextLink> explains each step.</Text>
        <TextField label="Name" value={name} onChange={(v) => set({ name: v })} maxLength={64} hint="Only used in this console" autoFocus required />
        <CheckboxField label="This host is behind a firewall or router that blocks incoming connections" checked={firewalled} onChange={(v) => set({ firewalled: v })}
          hint="The host then connects to the control plane, and no port has to be opened for it." />
        <FieldRow>
          {firewalled
            ? <TextField label="Address for players" value={address} onChange={(v) => set({ address: v })} hint="Only if players join servers on this host directly. Servers behind a proxy on another host do not need it" optional />
            : <TextField label="Address" value={address} onChange={(v) => set({ address: v })} hint="IP address or name, as the control plane reaches it" required />}
          <NumberField label="Agent port" value={port} onChange={(v) => set({ port: v })} min={1} max={65535} hint={firewalled ? "Used inside WireGuard only" : "Open it only for the control plane"} required />
        </FieldRow>
        {firewalled && (
          <Notice title="The control plane needs one open port">
            {range.data ? <>The host connects to <Text mono>{range.data.panel_endpoint}</Text> over UDP. Open that port at the control plane, and make sure that the name leads to it directly and not to Cloudflare&apos;s proxy. <TextLink to="/settings">Change the address</TextLink></> : "The host connects to it over UDP."}
          </Notice>
        )}
        {!firewalled && <ChoiceField label="Do your hosts share a private network already?" value={mode} onChange={(v) => set({ chosen: v })} options={[
          { value: "wireguard", label: "No, set one up", description: <>The installer creates an encrypted WireGuard network between your hosts{range.data && `, in the range ${range.data.subnet}`}. {range.data && !range.data.locked && <TextLink to="/settings">Change the range</TextLink>}</> },
          { value: "shared", label: "Yes, use it", description: "For hosts in one data center network or an existing VPN that only you control." },
        ]} />}
        {firewalled ? null : mode === "shared"
          ? <TextField label="Private address of this host" value={privateAddress} onChange={(v) => set({ privateAddress: v })} hint="Proxies on other hosts use it. Leave it empty if you have one host" optional />
          : <TextField label="WireGuard address and port" value={endpoint} onChange={(v) => set({ endpoint: v })} hint="Only if other hosts reach it at another address than the one above. UDP port 51820 must be open" optional />}
        <FieldRow>
          <NumberField label="First port for proxied servers" value={first} onChange={(v) => set({ first: v })} min={1024} max={65535} required />
          <NumberField label="Last port" value={last} onChange={(v) => set({ last: v })} min={1024} max={65535} hint="Must be unused on the host" required />
        </FieldRow>
        {create.error && <Notice tone="bad">{messageOf(create.error)}</Notice>}
        <FormActions><LinkButton to="/hosts" onClick={form.finish}>Cancel</LinkButton><Button submit kind="primary" busy={create.isPending}>Continue</Button></FormActions>
      </Form>
    </Section>
  );
}

function Install({ enrollment, host, onRenew }: { enrollment: Enrollment; host: Schema["Host"]; onRenew: (e: Enrollment) => void }) {
  const at = { params: { path: { id: host.id } } };
  const changes = [["host", host.id], ["hosts"]];
  const renew = useAction(() => call(api.POST("/hosts/{id}/enrollment-token", at)), { changes, onSuccess: onRenew });
  const retry = useAction(() => call(api.POST("/hosts/{id}/enroll", at)), { quiet: true, changes });
  const state = host.enrollment?.state ?? "waiting_for_agent";
  return (
    <Stack gap="loose">
      <Section title="1. Run this command on the host">
        <Stack>
          <InstallCommand install={enrollment.install} />
          <Text tone="muted" size="small">It checks the host before it changes anything, then lists its changes and asks you to confirm.</Text>
        </Stack>
      </Section>
      <Section title="2. Paste this token when the installer asks">
        <Stack>
          <CopyText label="One-time token" text={enrollment.token} secret />
          <Text tone="muted" size="small">It is shown only now, works once and expires <Time value={enrollment.expires_at} />.</Text>
        </Stack>
      </Section>
      <Section title="3. Wait for the connection" actions={<Button small onClick={() => retry.mutate()} busy={retry.isPending}>Try now</Button>}>
        <Stack>
          {state === "waiting_for_agent" && <Status tone="busy">Waiting for the agent</Status>}
          {state === "failed" && <Notice tone="bad" title="Something answered, but it did not pass the checks">{host.enrollment?.message}</Notice>}
          {state !== "waiting_for_agent" && <Notice tone="warn" title={state === "token_expired" ? "The token has expired" : "You may need a new token"} actions={<Button small onClick={() => renew.mutate()} busy={renew.isPending}>Get a new token</Button>}>Run the command again with the new token.</Notice>}
          {retry.error && <Text tone="muted">{messageOf(retry.error)}</Text>}
          <List items={[
            "The control plane keeps trying by itself, so you can leave this page.",
            <>Problems that the installer finds show up in the terminal only. The <TextLink to="/guide.html#problems-and-fixes">install guide</TextLink> has a fix for each.</>,
            host.network.behind_firewall
              ? "Nothing happens? After a minute, the installer says what to check. Usually the control plane's UDP port is closed."
              : `Nothing happens? Check that the control plane can reach ${host.agent_address} on port ${host.agent_port}.`,
          ]} />
        </Stack>
      </Section>
    </Stack>
  );
}

function Connected({ host }: { host: Schema["Host"] }) {
  return (
    <Section>
      <Stack>
        <Notice tone="good" title={`${host.name} is connected`}>You can run servers on it now.</Notice>
        <HostWarnings host={host} />
        <FormActions><LinkButton to={`/hosts/${host.id}`}>Open host</LinkButton><LinkButton kind="primary" to={`/deploy?host=${host.id}`}>New server on this host</LinkButton></FormActions>
      </Stack>
    </Section>
  );
}
