import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { Button, ConfirmDialog, EntryList, FieldRow, Form, FormActions, Notice, NumberField, Page, Row, Section, SwitchField, Text, TextField } from "@/components";
import { KeyDialog, sourceNames } from "../plugins/sources";
import { QueryView } from "../QueryView";
import { BackupStorage } from "./BackupStorage";

export function SettingsPage() {
  const retention = useQuery(queries.retention());
  const wireguard = useQuery(queries.wireguard());
  return (
    <Page title="Settings">
      <PluginSources />
      <BackupStorage />
      <QueryView query={retention}>{(r) => <Retention key={JSON.stringify(r)} saved={r} />}</QueryView>
      <QueryView query={wireguard}>{(w) => <><PrivateNetwork key={w.subnet} saved={w} /><PanelEndpoint key={w.panel_endpoint} saved={w} /></>}</QueryView>
    </Page>
  );
}

function PluginSources() {
  const sources = useQuery(queries.pluginSources());
  const [askKey, setAskKey] = useState(false);
  const update = useAction((s: Schema["PluginSource"]) => call(api.PUT("/plugin-sources/{source}", { params: { path: { source: s.source } }, body: { enabled: !s.enabled } })), { changes: [["plugin-sources"]] });
  return (
    <Section title="Plugin sources" description="Where admins can find plugins and mods.">
      <QueryView query={sources}>
        {(all) => (
          <EntryList label="Plugin sources" entries={all.map((s) => ({
            key: s.source, title: sourceNames[s.source], note: !s.needs_key ? "Needs no key" : s.key_set ? "A key is saved" : "Optional. Searching it from here needs an API key",
            end: (
              <Row>
                {s.needs_key && <Button small icon="key" onClick={() => setAskKey(true)}>{s.key_set ? "Replace key" : "Add key"}</Button>}
                <SwitchField hideLabel label={`Use ${sourceNames[s.source]}`} checked={s.enabled} disabled={update.isPending} onChange={() => update.mutate(s)} />
              </Row>
            ),
          }))} />
        )}
      </QueryView>
      {askKey && <KeyDialog onClose={() => setAskKey(false)} />}
    </Section>
  );
}

function Retention({ saved }: { saved: Schema["Retention"] }) {
  const [logs, setLogs] = useState<number | null>(saved.log_days);
  const [metrics, setMetrics] = useState<number | null>(saved.metric_days);
  const [ask, setAsk] = useState(false);
  const less = (logs ?? 0) < saved.log_days || (metrics ?? 0) < saved.metric_days;
  const same = logs === saved.log_days && metrics === saved.metric_days;
  const save = useAction(() => call(api.PUT("/retention", { body: { log_days: logs!, metric_days: metrics! } })), { quiet: true, changes: [["retention"]], done: "Saved", onSuccess: () => setAsk(false) });
  return (
    <Section title="How long data is kept" description="At least 30 days. Logs take up space on each host, usually about 100 MB per server for 30 days.">
      <Form onSubmit={() => (less ? setAsk(true) : save.mutate())}>
        <FieldRow>
          <NumberField label="Logs" unit="days" value={logs} onChange={setLogs} min={30} max={365} required />
          <NumberField label="Performance history" unit="days" value={metrics} onChange={setMetrics} min={30} max={365} required />
        </FieldRow>
        {save.error && !ask && <Notice tone="bad">{messageOf(save.error)}</Notice>}
        <FormActions><Button submit kind="primary" disabled={same} busy={save.isPending && !ask}>Save</Button></FormActions>
      </Form>
      {ask && <ConfirmDialog title="Delete older data?" danger action="Save and delete" busy={save.isPending} error={messageOf(save.error)} onConfirm={() => save.mutate()} onClose={() => setAsk(false)} description="Logs or history older than the new limit are deleted for good." />}
    </Section>
  );
}

function PanelEndpoint({ saved }: { saved: Schema["WireguardSettings"] }) {
  const [endpoint, setEndpoint] = useState(saved.panel_endpoint);
  const save = useAction(() => call(api.PUT("/wireguard-settings", { body: { panel_endpoint: endpoint.trim() === saved.default_panel_endpoint ? null : endpoint.trim() || null } })), { quiet: true, changes: [["wireguard"], ["hosts"], ["host"]], done: "Saved" });
  return (
    <Section title="Hosts behind a firewall" description="These hosts open the connection to the control plane by themselves, with WireGuard.">
      <Form onSubmit={() => save.mutate()}>
        <TextField label="Where they reach the control plane" value={endpoint} onChange={setEndpoint} mono optional
          hint={`Address and UDP port. It must lead to this control plane directly, because Cloudflare's proxy does not pass WireGuard on. Leave it empty for ${saved.default_panel_endpoint}`} />
        {save.error && <Notice tone="bad">{messageOf(save.error)}</Notice>}
        <FormActions>
          <Text tone="muted" size="small">Connected hosts get a new address by themselves.</Text>
          <Button submit kind="primary" disabled={endpoint.trim() === saved.panel_endpoint} busy={save.isPending}>Save</Button>
        </FormActions>
      </Form>
    </Section>
  );
}

function PrivateNetwork({ saved }: { saved: Schema["WireguardSettings"] }) {
  const [subnet, setSubnet] = useState(saved.subnet);
  const save = useAction(() => call(api.PUT("/wireguard-settings", { body: { subnet: subnet.trim() } })), { quiet: true, changes: [["wireguard"], ["hosts"], ["host"]], done: "Saved" });
  return (
    <Section title="Private network between hosts" description="Hosts that use WireGuard get their addresses from this range.">
      <Form onSubmit={() => save.mutate()}>
        <TextField label="Address range" value={subnet} onChange={setSubnet} mono disabled={saved.locked} hint={saved.locked ? "A WireGuard host is connected, so the range can no longer change" : "A private range that ends in .0/24, and that none of your hosts use yet"} required />
        {save.error && <Notice tone="bad">{messageOf(save.error)}</Notice>}
        {!saved.locked && (
          <FormActions>
            <Text tone="muted" size="small">Hosts that are still waiting need their install command copied again.</Text>
            <Button submit kind="primary" disabled={subnet.trim() === saved.subnet} busy={save.isPending}>Save</Button>
          </FormActions>
        )}
      </Form>
    </Section>
  );
}
