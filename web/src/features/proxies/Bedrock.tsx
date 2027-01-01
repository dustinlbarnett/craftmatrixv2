import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useNavigate } from "react-router";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, CheckboxField, Dialog, Form, FormActions, LinkButton, Loading, Notice, NumberField, Row, Section, Stack, Text, TextField, CopyText } from "@/components";
import { hasPublicAddress } from "../hosts/HostParts";
import { useServer } from "../servers/ServerPage";
import { searches, signIn } from "./consoles";

type Bedrock = Schema["BedrockAccess"];

// What the game uses if a player does not type a port.
const defaultPort = 19132;
// The API raises the memory of a smaller proxy to this.
const neededMemory = 768;

/** Lets people with the Bedrock edition join through this proxy. */
export function BedrockPlayers({ bedrock }: { bedrock: Bedrock | null }) {
  const proxy = useServer();
  const admin = useMay("admin");
  const [open, setOpen] = useState<"edit" | "off" | null>(null);
  const busy = proxy.active_job_id !== null;
  if (!admin && !bedrock) return null;
  return (
    <Section title="Bedrock players" description="People who play the Bedrock edition on a phone, tablet or Windows PC can join the same servers as Java players."
      actions={admin && bedrock && <><Button onClick={() => setOpen("edit")} disabled={busy}>Change</Button><Button onClick={() => setOpen("off")} disabled={busy}>Turn off</Button></>}>
      {bedrock ? (
        <Stack gap="tight">
          <Text>{`They add a server with this address and port ${bedrock.port}:`}</Text>
          <CopyText label="Address for Bedrock players" text={bedrock.address} />
          <Text tone="muted" size="small">{`They need no Java account. A dot in front of a name, as in .Steve, marks a Bedrock player. If nobody can join, check that your router and firewall let TCP and UDP port ${bedrock.port} through.`}</Text>
          {admin && bedrock.console_players && <ConsoleAccount />}
        </Stack>
      ) : (
        <Row spread>
          <Text tone="muted">They cannot join now.</Text>
          <Button onClick={() => setOpen("edit")} disabled={busy}>Let them join</Button>
        </Row>
      )}
      {open === "edit" && <Edit bedrock={bedrock} onClose={() => setOpen(null)} />}
      {open === "off" && <TurnOff onClose={() => setOpen(null)} />}
    </Section>
  );
}

/** Leads through the sign-in of the account that consoles see the proxy with. */
function ConsoleAccount() {
  const proxy = useServer();
  const running = proxy.state === "running" || proxy.state === "unhealthy";
  const log = useQuery({ ...queries.logSearch(proxy.id, Object.values(searches)), refetchInterval: running ? 5_000 : false });
  if (log.isPending) return <Loading label="Reading the log of the proxy" />;
  if (log.error) return <Notice tone="bad">{messageOf(log.error)}</Notice>;
  const now = signIn(log.data, log.dataUpdatedAt);
  if (now.state === "signed_in") {
    return <Notice tone="good" title={`Consoles find this proxy through ${now.account}`}>{`Players add ${now.account} as a friend on Xbox Live. Then the proxy is in their list of friends in the game.`}</Notice>;
  }
  if (!running) return <Notice>Start the proxy to sign in with the account for console players.</Notice>;
  if (now.state === "code") {
    return (
      <Notice tone="warn" title="Sign in, so that consoles can find this proxy" actions={<LinkButton small kind="primary" to="https://www.microsoft.com/link">Open microsoft.com/link</LinkButton>}>
        <Stack gap="tight">
          <Text>Enter this code there, and sign in with a spare Microsoft account:</Text>
          <Text mono strong>{now.code}</Text>
        </Stack>
      </Notice>
    );
  }
  return <Notice title="Waiting for a sign-in code">It appears here within a minute after the proxy has started. A code is good for 15 minutes. Restart the proxy to get a new one.</Notice>;
}

function useChange() {
  const proxy = useServer();
  const navigate = useNavigate();
  return useAction((bedrock: Bedrock | null) => call(api.PUT("/instances/{id}/proxy/bedrock", { params: { path: { id: proxy.id } }, body: { bedrock, confirm_restart: true } })), {
    quiet: true, changes: [["instance"], ["instances"]], onSuccess: (batch) => void navigate(`/activity/batches/${batch.id}`),
  });
}

function Edit({ bedrock, onClose }: { bedrock: Bedrock | null; onClose: () => void }) {
  const proxy = useServer();
  const host = useQuery(queries.host(proxy.host_id)).data;
  const [typed, setTyped] = useState<string | null>(bedrock?.address ?? null);
  const [port, setPort] = useState<number | null>(bedrock?.port ?? defaultPort);
  const [consoles, setConsoles] = useState(bedrock?.console_players ?? false);
  const [sure, setSure] = useState(false);
  const save = useChange();
  const address = typed ?? (host && hasPublicAddress(host) ? host.agent_address : "");
  const stopped = proxy.state === "stopped";
  return (
    <Dialog title={bedrock ? "Change how Bedrock players join" : `Let Bedrock players join ${proxy.name}?`} onClose={onClose}
      description={bedrock ? undefined : "This installs Geyser and Floodgate on the proxy and connects them. Your servers need no plugins. If something fails, everything goes back to how it was."}>
      <Form onSubmit={() => save.mutate({ address: address.trim(), port: port!, console_players: consoles })}>
        <TextField label="Address for players" value={address} onChange={setTyped} maxLength={253} mono required hint="The public IP address or domain name of the host. The game connects to exactly this address, so players on the internet cannot join with a private one." />
        <NumberField label="Port" value={port} onChange={setPort} min={1024} max={65535} required hint={`Open it for TCP and UDP in your router and firewall. With ${defaultPort}, players do not have to type a port.`} />
        <CheckboxField label="Show this proxy to Xbox, PlayStation and Switch" checked={consoles} onChange={setConsoles} hint="Consoles have no button to add a server. With MCXboxBroadcast, the proxy appears as the game of a friend instead." />
        {consoles && !bedrock?.console_players && <Notice tone="warn" title="Use a spare Microsoft account">You sign in with it after the restart. Microsoft may ban the account, because this is not an official way to join. Never use your own.</Notice>}
        <Notice>iPhones and iPads may not be able to join. Their game can ask for a domain name with a certificate, which is not set up here.</Notice>
        {!bedrock && proxy.memory_mb < neededMemory && <Notice>{`Geyser needs more memory, so ${proxy.name} gets ${neededMemory} MB instead of ${proxy.memory_mb} MB.`}</Notice>}
        {!stopped && <CheckboxField label={`Restart ${proxy.name} now. This disconnects everyone who plays through it`} checked={sure} onChange={setSure} required />}
        {save.error && <Notice tone="bad">{messageOf(save.error)}</Notice>}
        <FormActions><Button onClick={onClose}>Cancel</Button><Button submit kind="primary" busy={save.isPending}>{bedrock ? "Save" : "Let them join"}</Button></FormActions>
      </Form>
    </Dialog>
  );
}

function TurnOff({ onClose }: { onClose: () => void }) {
  const proxy = useServer();
  const save = useChange();
  return (
    <Dialog title="Stop letting Bedrock players join?" onClose={onClose} description={`This removes Geyser and what belongs to it, and closes the port. Their settings files and the memory of the proxy stay as they are.${proxy.state === "stopped" ? "" : ` ${proxy.name} restarts, which disconnects everyone who plays through it.`}`}>
      <Form onSubmit={() => save.mutate(null)}>
        {save.error && <Notice tone="bad">{messageOf(save.error)}</Notice>}
        <FormActions><Button onClick={onClose}>Cancel</Button><Button submit kind="danger" busy={save.isPending}>{proxy.state === "stopped" ? "Turn off" : "Turn off and restart"}</Button></FormActions>
      </Form>
    </Dialog>
  );
}
