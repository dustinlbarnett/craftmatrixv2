import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useNavigate, useParams } from "react-router";
import { api, call, codeOf, messageOf, queries, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import {
  Button, CheckboxField, ConfirmDialog, CopyText, Dialog, EmptyState, EntryList, Facts, FieldRow, Form, FormActions, LinkButton, Loading, Menu, Notice,
  NumberField, Page, Section, Split, Stack, Status, Text, TextField, Time,
} from "@/components";
import { bytes, count } from "@/lib/format";
import { AlertNotices } from "../alerts/AlertNotices";
import { hasCopy } from "../backups/targets";
import { QueryView } from "../QueryView";
import { ServerTable } from "../servers/ServerTable";
import { checkNames } from "../words";
import { InstallAgent, InstallCommand } from "./AgentUpdate";
import { engineText, hasPublicAddress, HostMeters, HostStatus, MemoryUse } from "./HostParts";
import { HostWarnings } from "./HostsPage";

export const hostTabs = (id: string) => [{ to: `/hosts/${id}`, label: "Overview", end: true }, { to: `/hosts/${id}/performance`, label: "Performance" }];

type Open = "edit" | "install" | "remove" | "token" | null;

export function HostPage() {
  const { id = "" } = useParams();
  return <QueryView query={useQuery(queries.host(id))}>{(host) => <HostDetail host={host} />}</QueryView>;
}

function HostDetail({ host }: { host: Schema["Host"] }) {
  const admin = useMay("admin");
  const instances = useQuery(queries.instances());
  const [open, setOpen] = useState<Open>(null);
  const here = instances.data?.filter((i) => i.host_id === host.id);
  const close = () => setOpen(null);
  return (
    <Page title={host.name} parent={{ to: "/hosts", label: "Hosts" }} status={<HostStatus host={host} />} description={engineText(host)} tabs={hostTabs(host.id)}
      actions={admin && (
        <>
          {host.status === "online" && <LinkButton to={`/deploy?host=${host.id}`} icon="add">New server</LinkButton>}
          <Menu label={`More actions for ${host.name}`} items={[
            { label: "Edit", icon: "edit", onSelect: () => setOpen("edit") },
            { label: "Update or repair the agent", icon: "download", onSelect: () => setOpen("install") },
            { label: "Enroll again", icon: "key", onSelect: () => setOpen("token") },
            "separator",
            { label: "Remove host", icon: "remove", danger: true, onSelect: () => setOpen("remove") },
          ]} />
        </>
      )}>
      {host.status === "offline" && host.agent_update?.state !== "running" && <Notice tone="bad" title="This host does not answer">Its servers may still be running, but they cannot be managed until the agent is back. Last seen <Time value={host.last_seen_at} />.</Notice>}
      {host.status === "pending" && <Pending host={host} onToken={() => setOpen("token")} />}
      <AlertNotices of={host.id} except={["host_offline"]} />
      <HostWarnings host={{ ...host, checks: [] }} />
      <Section title="Servers" flush>
        {here ? <ServerTable instances={here} hideHost empty={<EmptyState title="No servers on this host yet" />} /> : <Loading />}
      </Section>
      <Split
        aside={
          <>
            <Section title="Details"><Details host={host} /></Section>
            {host.checks.length > 0 && <Section title="Agent checks"><Checks checks={host.checks} /></Section>}
          </>
        }
      >
        {host.capacity && (
          <Section title="Capacity" description="Each server gets a fixed share of memory, also while it is stopped.">
            <Stack gap="loose"><MemoryUse host={host} instances={here ?? []} /><HostMeters host={host} /></Stack>
          </Section>
        )}
      </Split>
      {open === "edit" && <EditHost host={host} onClose={close} onReconnect={() => setOpen("install")} />}
      {open === "install" && <InstallAgent host={host} onClose={close} />}
      {open === "token" && <NewToken host={host} onClose={close} />}
      {open === "remove" && <RemoveHost host={host} onClose={close} />}
    </Page>
  );
}

function Pending({ host, onToken }: { host: Schema["Host"]; onToken: () => void }) {
  const admin = useMay("admin");
  const e = host.enrollment;
  const bad = e && e.state !== "waiting_for_agent";
  return (
    <Notice tone={bad ? "bad" : "info"} title={bad ? "The host is not connected" : "Waiting for the agent"}
      actions={admin && <Button small onClick={onToken}>Get a new token</Button>}>
      {e?.message ?? (e?.state === "token_expired" ? "The token has expired." : "Run the install command on the host. The console connects by itself.")}
    </Notice>
  );
}

function Details({ host }: { host: Schema["Host"] }) {
  return (
    <Facts items={[
      host.network.behind_firewall
        ? { label: "Connection", value: "Behind a firewall. It connects to the control plane" }
        : { label: "Address", value: <Text mono>{`${host.agent_address}:${host.agent_port}`}</Text> },
      { label: "Private address", value: host.private_address ? <Text mono>{host.private_address}</Text> : "None" },
      { label: "Private network", value: host.network.mode === "wireguard" ? (host.network.up_to_date ? "WireGuard" : "WireGuard, updating") : "Your own" },
      { label: "Ports for proxied servers", value: `${host.backend_port_min} to ${host.backend_port_max}` },
      { label: "Agent", value: host.agent_version ?? "Not connected yet" },
      { label: "Last seen", value: <Time value={host.last_seen_at} /> },
    ]} />
  );
}

function Checks({ checks }: { checks: Schema["HostCheck"][] }) {
  const tones = { pass: "good", warn: "warn", fail: "bad" } as const;
  const words = { pass: "Fine", warn: "Check", fail: "Problem" };
  return <EntryList label="Agent checks" entries={checks.map((c) => ({ key: c.name, title: checkNames[c.name] ?? c.name, note: c.message, end: <Status tone={tones[c.result]}>{words[c.result]}</Status> }))} />;
}

const at = (host: Schema["Host"]) => ({ params: { path: { id: host.id } } });

/** Where other hosts connect to a host without an endpoint of its own. */
const usualEndpoint = (address: string) => `${address.includes(":") ? `[${address}]` : address}:51820`;

function EditHost({ host, onClose, onReconnect }: { host: Schema["Host"]; onClose: () => void; onReconnect: () => void }) {
  const wireguard = host.network.mode === "wireguard";
  const [name, setName] = useState(host.name);
  const [firewalled, setFirewalled] = useState(host.network.behind_firewall);
  const [address, setAddress] = useState(hasPublicAddress(host) ? host.agent_address : "");
  const changed = firewalled !== host.network.behind_firewall;
  const [port, setPort] = useState<number | null>(host.agent_port);
  // The usual endpoint is left out, so that it follows the address.
  const own = host.network.endpoint === usualEndpoint(host.agent_address) ? null : host.network.endpoint;
  const [endpoint, setEndpoint] = useState((wireguard ? own : host.private_address) ?? "");
  const [from, setFrom] = useState<number | null>(host.backend_port_min);
  const [to, setTo] = useState<number | null>(host.backend_port_max);
  const save = useAction(() => call(api.PATCH("/hosts/{id}", {
    ...at(host),
    body: {
      name, agent_address: address.trim() || (firewalled ? host.private_address ?? undefined : undefined), agent_port: port ?? undefined, backend_port_min: from ?? undefined, backend_port_max: to ?? undefined,
      ...(wireguard ? { behind_firewall: firewalled } : {}),
      ...(wireguard ? (firewalled ? {} : { wireguard_endpoint: endpoint.trim() || null }) : { private_address: endpoint || null }),
    },
  })), { quiet: true, done: "Host saved", changes: [["host", host.id], ["hosts"]], onSuccess: changed && host.status !== "pending" ? onReconnect : onClose });
  return (
    <Dialog title={`Edit ${host.name}`} onClose={onClose}>
      <Form onSubmit={() => save.mutate()}>
        <TextField label="Name" value={name} onChange={setName} maxLength={64} required />
        {wireguard && <CheckboxField label="Behind a firewall or router that blocks incoming connections" checked={firewalled} onChange={setFirewalled} hint="The host then connects to the control plane, and no port has to be opened for it." />}
        {changed && <Notice tone="warn" title="The host needs its install command again">You get it after saving. Until you run it on the host, the console may not reach the host. Servers keep running.</Notice>}
        <FieldRow>
          {firewalled
            ? <TextField label="Address for players" value={address} onChange={setAddress} hint="Only if players join servers on this host directly" optional />
            : <TextField label="Address" value={address} onChange={setAddress} hint="As the control plane reaches it" required />}
          <NumberField label="Agent port" value={port} onChange={setPort} min={1} max={65535} required />
        </FieldRow>
        {firewalled ? null : wireguard
          ? <TextField label="WireGuard address and port" value={endpoint} onChange={setEndpoint} hint="Only if other hosts reach it at another address than the one above. UDP port 51820 must be open" optional />
          : <TextField label="Private address" value={endpoint} onChange={setEndpoint} hint="Proxies on other hosts use it to reach servers here" optional />}
        <FieldRow>
          <NumberField label="First port for proxied servers" value={from} onChange={setFrom} min={1024} max={65535} required />
          <NumberField label="Last port" value={to} onChange={setTo} min={1024} max={65535} required />
        </FieldRow>
        {save.error && <Notice tone="bad">{messageOf(save.error)}</Notice>}
        <FormActions><Button onClick={onClose}>Cancel</Button><Button submit kind="primary" busy={save.isPending}>Save</Button></FormActions>
      </Form>
    </Dialog>
  );
}

function NewToken({ host, onClose }: { host: Schema["Host"]; onClose: () => void }) {
  const renew = useAction(() => call(api.POST("/hosts/{id}/enrollment-token", at(host))), { quiet: true, changes: [["host", host.id], ["hosts"]] });
  if (renew.data) {
    return (
      <Dialog title="New token" description="Run the command on the host, and paste the token when the installer asks. The token is shown once and works for an hour." onClose={onClose} wide>
        <Stack><InstallCommand install={renew.data.install} /><CopyText label="One-time token" text={renew.data.token} secret /></Stack>
      </Dialog>
    );
  }
  return (
    <ConfirmDialog title={`Enroll ${host.name} again?`} action="Create token" busy={renew.isPending} error={messageOf(renew.error)} onConfirm={() => renew.mutate()} onClose={onClose}
      description="Use this for a host that never connected or was rebuilt. Any earlier token stops working." />
  );
}

function RemoveHost({ host, onClose }: { host: Schema["Host"]; onClose: () => void }) {
  const navigate = useNavigate();
  const [abandon, setAbandon] = useState(false);
  const instances = useQuery(queries.instances());
  const volumes = useQuery(queries.volumes());
  const kept = volumes.data?.filter((v) => v.host_id === host.id && (v.state === "retained" || v.state === "pending_deletion")) ?? [];
  const backups = useQuery(queries.backups()).data?.filter((b) => b.host_id === host.id && b.state !== "deleting" && b.on_host && !hasCopy(b));
  const left = kept.length > 0 || (backups?.length ?? 0) > 0;
  const busy = instances.data?.some((i) => i.host_id === host.id);
  const remove = useAction(() => call(api.DELETE("/hosts/{id}", { params: { path: { id: host.id }, query: { abandon_volumes: abandon } } })), {
    quiet: true, done: `${host.name} was removed`, changes: [["hosts"], ["volumes"], ["backups"]], onSuccess: () => void navigate("/hosts"),
  });
  return (
    <ConfirmDialog title={`Remove ${host.name}?`} danger action="Remove host" busy={remove.isPending} missing={busy ? "Remove its servers first." : !volumes.data || !backups ? "Wait until the data on this host is checked." : null}
      error={codeOf(remove.error) ? messageOf(remove.error) : null} onConfirm={() => remove.mutate()} onClose={onClose}
      description="The platform forgets the host and stops trusting its agent. Nothing on the host is deleted, but its logs can no longer be read here.">
      {busy && <Notice tone="warn">This host still has servers. Remove them first.</Notice>}
      {!busy && backups && left && (
        <Stack>
          <Notice tone="warn" title="This host still holds data">You will no longer be able to restore it from the console.</Notice>
          <EntryList label="Data on this host" entries={[
            ...kept.map((v) => ({ key: v.id, title: v.label, end: v.size_mb !== null && <Text tone="muted">{bytes(v.size_mb * 1024 * 1024)}</Text> })),
            ...(backups.length > 0 ? [{ key: "backups", title: count(backups.length, "backup"), end: <Text tone="muted">{bytes(backups.reduce((sum, b) => sum + (b.size_bytes ?? 0), 0))}</Text> }] : []),
          ]} />
          <CheckboxField label="Leave this data on the host" checked={abandon} onChange={setAbandon} required />
        </Stack>
      )}
    </ConfirmDialog>
  );
}
