import { useQuery } from "@tanstack/react-query";
import { queries, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { CopyText, LinkButton, Notice, Section, Stack, Text } from "@/components";
import { hasPublicAddress } from "../hosts/HostParts";

/** What to do next once a server and its proxy are up: where players connect, and what is left for consoles. */
export function HowToJoin({ batch }: { batch: Schema["Batch"] }) {
  const admin = useMay("admin");
  const instances = useQuery(queries.instances()).data;
  const made = batch.jobs.map((j) => instances?.find((i) => i.id === j.instance_id));
  const server = made.find((i) => i?.kind === "server");
  const proxy = made.find((i) => i?.kind === "proxy");
  const host = useQuery({ ...queries.host(proxy?.host_id ?? ""), enabled: proxy !== undefined }).data;
  const config = useQuery({ ...queries.proxy(proxy?.id ?? ""), enabled: proxy !== undefined }).data;
  if (!server || !proxy || !host || !config) return null;
  const { bedrock } = config;
  // Players reach both editions on the same host.
  const address = hasPublicAddress(host) ? host.agent_address : bedrock?.address;
  return (
    <Section title="How players join" actions={<LinkButton kind="primary" to={`/servers/${server.id}`}>Open {server.name}</LinkButton>}>
      <Stack>
        {address && proxy.host_port !== null
          ? <Stack gap="tight"><Text>Java players connect to this address:</Text><CopyText label="Address for Java players" text={`${address}:${proxy.host_port}`} /></Stack>
          : <Text>{`Java players connect to ${proxy.name}, on port ${proxy.host_port}. Its host is behind a firewall, so forward the port to it for players on the internet.`}</Text>}
        {bedrock && (
          <Stack gap="tight">
            <Text>{`Bedrock players open Play, then Servers, and add a server with this address and port ${bedrock.port}:`}</Text>
            <CopyText label="Address for Bedrock players" text={bedrock.address} />
          </Stack>
        )}
        {bedrock?.console_players && admin && (
          <Notice tone="warn" title="One step is left for Xbox, PlayStation and Switch" actions={<LinkButton small to={`/servers/${proxy.id}/proxy`}>Sign in for consoles</LinkButton>}>
            {`Sign in with a spare Microsoft account on the page of ${proxy.name}. Consoles find the server after that.`}
          </Notice>
        )}
      </Stack>
    </Section>
  );
}
