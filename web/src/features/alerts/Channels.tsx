import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { forgetDevice, pushState, turnOn, type PushState } from "@/app/push";
import { useMay } from "@/app/session";
import { Button, CheckboxField, ConfirmDialog, Dialog, EmptyState, EntryList, Form, FormActions, IconButton, Notice, Row, Section, Stack, Text, TextField, TextLink, Time } from "@/components";
import { QueryView } from "../QueryView";

type Channel = Schema["AlertChannel"];
type Category = Schema["AlertCategory"];

const categories: { value: Category; label: string; short: string; hint: string }[] = [
  { value: "offline", label: "Offline", short: "offline", hint: "A server crashes, stops or does not respond, or a host cannot be reached" },
  { value: "performance", label: "Performance", short: "performance", hint: "A server lags, CPU or memory use stays high, or a disk is almost full" },
  { value: "failure", label: "Failures", short: "failures", hint: "A backup or anything else on a schedule fails" },
];

const receives = (c: Channel) => c.categories.length === categories.length ? "Everything" : c.categories.length === 0 ? "Nothing" : `Only ${categories.filter((x) => c.categories.includes(x.value)).map((x) => x.short).join(" and ")}`;

export function Channels() {
  const channels = useQuery(queries.alertChannels());
  const device = useQuery({ queryKey: ["push-state"], queryFn: pushState });
  const admin = useMay("admin");
  const [editing, setEditing] = useState<Channel | null>(null);
  const [removing, setRemoving] = useState<Channel | null>(null);
  const [adding, setAdding] = useState(false);
  const test = useAction((c: Channel) => call(api.POST("/alert-channels/{id}/test", { params: { path: { id: c.id } } })), { changes: [["alert-channels"]], done: (_, c) => `A test is on its way to ${c.name}` });
  const list = (label: string, all: Channel[]) => (
    <EntryList label={label} entries={all.map((c) => ({
      key: c.id, title: c.endpoint && c.endpoint === device.data?.endpoint ? `${c.name} (this device)` : c.name,
      note: c.error ? <Text tone="bad">{c.error}</Text> : <>{receives(c)}{c.last_sent_at && <>, last message <Time value={c.last_sent_at} /></>}</>,
      end: (
        <Row>
          <Button small label={`Test ${c.name}`} busy={test.isPending && test.variables?.id === c.id} onClick={() => test.mutate(c)}>Test</Button>
          <IconButton icon="edit" label={`Edit ${c.name}`} onClick={() => setEditing(c)} />
          <IconButton icon="remove" label={`Remove ${c.name}`} onClick={() => setRemoving(c)} />
        </Row>
      ),
    }))} />
  );
  return (
    <QueryView query={channels}>
      {({ items, push_key }) => {
        const devices = items.filter((c) => c.type === "push");
        const discord = items.filter((c) => c.type === "discord");
        const known = devices.some((c) => c.endpoint === device.data?.endpoint);
        return (
          <>
            <Section title="Your phones and computers" description="Alerts arrive as notifications, also while the console is closed. You hear again when a problem is over.">
              <Stack>
                {device.data && !known && <ThisDevice state={device.data.state} pushKey={push_key} />}
                {devices.length > 0 && list("Your devices", devices)}
              </Stack>
            </Section>
            {admin && (
              <Section title="Discord" description="Everyone in the channel sees the names of your servers and hosts." actions={discord.length > 0 && <Button icon="add" onClick={() => setAdding(true)}>Add channel</Button>}>
                {discord.length > 0 ? list("Discord channels", discord) : <EmptyState title="No Discord channel yet" actions={<Button icon="add" onClick={() => setAdding(true)}>Add channel</Button>} />}
              </Section>
            )}
            {editing && <Edit channel={editing} onClose={() => setEditing(null)} />}
            {removing && <Remove channel={removing} here={removing.endpoint !== null && removing.endpoint === device.data?.endpoint} onClose={() => setRemoving(null)} />}
            {adding && <AddDiscord onClose={() => setAdding(false)} />}
          </>
        );
      }}
    </QueryView>
  );
}

const cannot: Record<Exclude<PushState, "on" | "off">, [string, ReactNode]> = {
  "home-screen": ["Add CraftMatrix to your Home Screen first", <>An iPhone or iPad only allows notifications from there. Choose Share, then Add to Home Screen, and open this page in the app. <TextLink to="/guide.html#install-the-console-as-an-app">Show me how</TextLink></>],
  untrusted: ["This browser does not trust the certificate", <>Notifications need a certificate that the browser trusts. <TextLink to="/guide.html#trust-a-private-certificate">How to trust it</TextLink></>],
  blocked: ["Notifications are blocked", "Allow them for this site in the settings of your browser or phone, then reload this page."],
  unsupported: ["This browser cannot show alerts", "Try a current version of Chrome, Edge, Firefox or Safari."],
};

function ThisDevice({ state, pushKey }: { state: PushState; pushKey: string }) {
  const client = useQueryClient();
  const refresh = () => void client.invalidateQueries({ queryKey: ["push-state"] });
  const enable = useAction(() => turnOn(pushKey).finally(refresh), { quiet: true, changes: [["alert-channels"]], done: "This device gets alerts now" });
  if (state !== "on" && state !== "off") return <Notice tone="warn" title={cannot[state][0]}>{cannot[state][1]}</Notice>;
  return (
    <Notice title="This device gets no alerts yet" actions={<Button small kind="primary" icon="alerts" busy={enable.isPending} onClick={() => enable.mutate()}>Turn on</Button>}>
      {enable.error ? <Text tone="bad">{messageOf(enable.error)}</Text> : "Your browser asks for permission."}
    </Notice>
  );
}

function Choices({ value, onChange }: { value: Category[]; onChange: (value: Category[]) => void }) {
  return (
    <Stack gap="tight">
      <Text strong>What it receives</Text>
      {categories.map((c) => <CheckboxField key={c.value} label={c.label} hint={c.hint} checked={value.includes(c.value)} onChange={(on) => onChange(on ? [...value, c.value] : value.filter((x) => x !== c.value))} />)}
    </Stack>
  );
}

function Edit({ channel: c, onClose }: { channel: Channel; onClose: () => void }) {
  const [name, setName] = useState(c.name);
  const [chosen, setChosen] = useState(c.categories);
  const save = useAction(() => call(api.PUT("/alert-channels/{id}", { params: { path: { id: c.id } }, body: { name: name.trim(), categories: chosen } })), { quiet: true, changes: [["alert-channels"]], done: "Saved", onSuccess: onClose });
  return (
    <Dialog title={`Edit ${c.name}`} onClose={onClose}>
      <Form onSubmit={() => save.mutate()}>
        <TextField label="Name" value={name} onChange={setName} maxLength={64} required />
        <Choices value={chosen} onChange={setChosen} />
        {save.error && <Notice tone="bad">{messageOf(save.error)}</Notice>}
        <FormActions><Button onClick={onClose}>Cancel</Button><Button submit kind="primary" busy={save.isPending}>Save</Button></FormActions>
      </Form>
    </Dialog>
  );
}

function Remove({ channel: c, here, onClose }: { channel: Channel; here: boolean; onClose: () => void }) {
  const client = useQueryClient();
  const remove = useAction(async () => {
    await call(api.DELETE("/alert-channels/{id}", { params: { path: { id: c.id } } }));
    if (here) await forgetDevice();
  }, {
    quiet: true, changes: [["alert-channels"]], done: `${c.name} gets no more alerts`,
    onSuccess: () => { void client.invalidateQueries({ queryKey: ["push-state"] }); onClose(); },
  });
  return (
    <ConfirmDialog title={`Stop alerts to ${c.name}?`} action="Stop alerts" busy={remove.isPending} error={messageOf(remove.error)} onConfirm={() => remove.mutate()} onClose={onClose}
      description={c.type === "discord" ? "The webhook stays in Discord. Delete it there if nothing else uses it." : "You can turn them on again on that device."} />
  );
}

function AddDiscord({ onClose }: { onClose: () => void }) {
  const [name, setName] = useState("");
  const [url, setUrl] = useState("");
  const [chosen, setChosen] = useState<Category[]>(categories.map((c) => c.value));
  const add = useAction(() => call(api.POST("/discord-channels", { body: { name: name.trim(), webhook_url: url.trim(), categories: chosen } })), { quiet: true, changes: [["alert-channels"]], done: "Discord has the first message", onSuccess: onClose });
  return (
    <Dialog title="Add a Discord channel" onClose={onClose} description="In Discord, open the settings of the channel, choose Integrations, then Webhooks, make one and copy its address.">
      <Form onSubmit={() => add.mutate()}>
        <TextField label="Webhook address" type="password" value={url} onChange={setUrl} placeholder="https://discord.com/api/webhooks/..." hint="Anyone who has it can write in the channel, so it is stored encrypted and not shown again" autoComplete="new-password" mono required />
        <TextField label="Name" value={name} onChange={setName} maxLength={64} hint="How it is called here, such as the name of the channel" required />
        <Choices value={chosen} onChange={setChosen} />
        {add.error && <Notice tone="bad">{messageOf(add.error)}</Notice>}
        <FormActions><Button onClick={onClose}>Cancel</Button><Button submit kind="primary" busy={add.isPending}>Send a message and save</Button></FormActions>
      </Form>
    </Dialog>
  );
}
