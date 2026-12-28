import { useQuery } from "@tanstack/react-query";
import { api, call, queries, type Schema } from "@/api";
import { CheckboxField, ChoiceField, EmptyState, FieldRow, LinkButton, Loading, Notice, NumberField, SelectField, Stack, TextAreaField, TextField, TextLink } from "@/components";
import { megabytes } from "@/lib/format";
import { worldFit } from "@/lib/version";
import { AccessFields } from "../servers/SettingsTab";
import { whoIsOn } from "../servers/ServerActions";
import { softwareNames } from "../words";
import { badGamertags, badNames, gamertags, nameProblem, playerNames, withTemplate, type Plan } from "./plan";

type Props = { plan: Plan; onChange: (plan: Plan) => void };
type Template = Schema["Template"];

export function TemplateFields({ plan, onChange, fits, own }: Props & { fits?: (t: Template) => boolean; /** Offered above the templates, for a world. */ own?: Template | null }) {
  const templates = useQuery(queries.templates());
  const instances = useQuery(queries.instances());
  const list = [...(own ? [own] : []), ...(templates.data?.filter((t) => !fits || fits(t)) ?? [])];
  const problem = nameProblem(plan.name, instances.data?.map((i) => i.name) ?? []);
  if (templates.isPending) return <Loading />;
  if (list.length === 0) return <EmptyState title="No template fits" actions={<LinkButton to="/templates" kind="primary">Go to templates</LinkButton>}>A template sets the server type and Minecraft version.</EmptyState>;
  return (
    <Stack>
      <ChoiceField required label="Template" value={plan.templateId || null} onChange={(id) => onChange(withTemplate(plan, list.find((t) => t.id === id)!))}
        options={list.map((t) => ({ value: t.id, label: t.name, description: [t.kind === "proxy" ? "Proxy that leads players to your servers" : t.software === "bedrock" ? "Server for phones, consoles and Windows that runs add-ons" : `${softwareNames[t.software]} server`, megabytes(t.memory_mb), t === own ? "the version that the world is from" : null, (own ? t === own : t.software === "paper") ? "recommended" : null].filter(Boolean).join(", ") }))} />
      <TextField label="Name" value={plan.name} onChange={(name) => onChange({ ...plan, name })} error={problem} hint="Small letters, digits and dashes, such as survival" maxLength={40} required />
    </Stack>
  );
}

export function ResourceFields({ plan, onChange }: Props) {
  return (
    <FieldRow>
      <NumberField label="Memory" unit="MB" value={plan.memory} onChange={(memory) => onChange({ ...plan, memory })} min={256} step={256} required />
      <NumberField label="CPU limit" unit="cores" value={plan.cpu} onChange={(cpu) => onChange({ ...plan, cpu })} min={0.1} step={0.1} hint="Empty means no limit" optional />
    </FieldRow>
  );
}

const problems: Record<Schema["PlacementResultList"]["items"][number]["problems"][number], string> = {
  host_offline: "It is offline", not_enough_memory: "Not enough memory left", not_enough_disk: "Not enough disk space", port_used: "The port is in use there",
};

export function usePlacement(plan: Plan, diskMb?: number) {
  const body = { memory_mb: Math.max(256, plan.memory ?? 256), host_port: plan.exposure === "direct" ? plan.port : null, disk_mb: diskMb ?? null };
  return useQuery({ queryKey: ["hosts", "placement", body], queryFn: () => call(api.POST("/placement-checks", { body })), staleTime: 0 });
}

/** What is wrong with the choice of a host, or null. */
export function placeProblem(placement: Schema["PlacementResultList"] | undefined, hostId: string): string | null {
  if (!placement) return "Wait until the hosts are checked.";
  if (!hostId) return placement.items.some((r) => r.fits) ? "Choose a host." : "No host has room for it. Lower the memory, or add a host.";
  return placement.items.find((r) => r.host_id === hostId)?.fits ? null : "The chosen host has no room for it, or its port is in use. Lower the memory, or choose another host or port.";
}

/** Lets the person pick a host. One that cannot fit the server says why. */
export function HostField({ plan, hostId, onHost, only, diskMb }: { plan: Plan; hostId: string; onHost: (id: string) => void; only?: string; diskMb?: number }) {
  const hosts = useQuery(queries.hosts());
  const placement = usePlacement(plan, diskMb);
  if (!hosts.data || !placement.data) return <Loading label="Checking which hosts have room" />;
  if (hosts.data.length === 0) return <EmptyState title="No hosts yet" actions={<LinkButton to="/hosts/new" kind="primary">Add host</LinkButton>} />;
  return (
    <ChoiceField required label="Host" value={hostId || null} onChange={onHost} hint={only && "The data is on this host, so the server has to run there too."} options={hosts.data.filter((h) => !only || h.id === only).map((h) => {
      const result = placement.data.items.find((r) => r.host_id === h.id);
      const c = h.capacity;
      return {
        value: h.id, label: h.name, disabled: !result?.fits,
        description: result && !result.fits ? result.problems.map((p) => problems[p]).join(". ")
          : c && `${megabytes(Math.max(0, c.memory_total_mb - c.memory_reserved_mb - c.memory_allocated_mb))} memory and ${megabytes(c.disk_free_mb)} disk free`,
      };
    })} />
  );
}

/** The first players and operators. */
export function PlayerFields({ whitelist, onWhitelist, operators, onOperators, bedrock }: { bedrock?: boolean; whitelist: string; onWhitelist: (v: string) => void; operators: string; onOperators: (v: string) => void }) {
  if (bedrock) {
    const bad = badGamertags(gamertags(whitelist));
    return <TextAreaField label="Whitelist" value={whitelist} onChange={onWhitelist} rows={2} hint="Gamertags, separated by commas. You can make players operators once they have joined" error={bad.length > 0 ? `Not a gamertag: ${bad.join(", ")}` : null} optional />;
  }
  const wrong = [...badNames(playerNames(whitelist)), ...badNames(playerNames(operators))];
  return (
    <>
      <TextAreaField label="Whitelist" value={whitelist} onChange={onWhitelist} rows={2} hint="Player names, separated by spaces or commas" optional />
      <TextAreaField label="Operators" value={operators} onChange={onOperators} rows={2} hint="They can use every command in the game" error={wrong.length > 0 ? `Not a player name: ${wrong.join(", ")}` : null} optional />
    </>
  );
}

/** How players get in, directly or through one of the proxies. */
export function JoinFields({ plan, onChange, kind, bedrock }: Props & { kind: Schema["InstanceKind"]; bedrock?: boolean }) {
  const instances = useQuery(queries.instances());
  const proxies = instances.data?.filter((i) => i.kind === "proxy") ?? [];
  const proxy = proxies.find((p) => p.id === plan.proxyId);
  return (
    <Stack>
      <AccessFields proxy={kind === "proxy"} bedrock={bedrock} exposure={plan.exposure} onExposure={(exposure) => onChange({ ...plan, exposure, accessChosen: true })} port={plan.port} onPort={(port) => onChange({ ...plan, port })} />
      {kind === "server" && plan.exposure === "proxy_only" && (
        <>
          <SelectField label="Proxy" value={plan.proxyId} onChange={(proxyId) => onChange({ ...plan, proxyId, proxyRestart: false, accessChosen: true })} placeholder="None for now" options={proxies.map((p) => ({ value: p.id, label: p.name }))}
            hint={!plan.proxyId && "Players cannot join until the server has a proxy. You can add it later"} />
          {proxy && (
            <>
              <TextField label="Name for players" value={plan.alias} onChange={(alias) => onChange({ ...plan, alias })} placeholder={plan.name} maxLength={64} hint="They type /server and this name" optional />
              <CheckboxField label="Players can land here" hint="It goes to the end of the landing servers" checked={plan.landing} onChange={(landing) => onChange({ ...plan, landing })} />
              <CheckboxField label={`Restart ${proxy.name} when the server is ready`} hint={whoIsOn(proxy, "restarts")} checked={plan.proxyRestart} onChange={(proxyRestart) => onChange({ ...plan, proxyRestart })} required />
            </>
          )}
        </>
      )}
    </Stack>
  );
}

export function EulaField({ plan, onChange }: Props) {
  return <CheckboxField label={<>I accept the <TextLink to="https://www.minecraft.net/eula">Minecraft EULA</TextLink></>} checked={plan.eula} onChange={(eula) => onChange({ ...plan, eula })} required />;
}

/** Warns when a world meets another Minecraft version. */
export function WorldVersion({ world, template, plan, onChange }: Props & { world: string | null | undefined; template: Template }) {
  const fit = worldFit(world, template.minecraft_version);
  if (template.kind === "proxy" || fit === "same") return null;
  if (world === undefined) return null;
  if (template.software === "bedrock" && !template.minecraft_version) return <CheckboxField label="Upgrade the world" hint={`The server gets the newest version of Minecraft. If that is newer than ${world ?? "the one of the world"}, the world is upgraded, which cannot be undone.`} checked={plan.upgrade} onChange={(upgrade) => onChange({ ...plan, upgrade })} required />;
  if (fit === "unknown") return <CheckboxField label="Open the world anyway" hint={`${world ? `It is from ${world}, which is not a full version of Minecraft.` : "It does not say which Minecraft version saved it."} Keep the original until you have checked it here.`} checked={plan.upgrade} onChange={(upgrade) => onChange({ ...plan, upgrade })} required />;
  if (fit === "downgrade") return <Notice tone="bad" title={`This world is from Minecraft ${world}`}>It cannot be loaded on the older {template.minecraft_version}. Choose a template with {world} or newer.</Notice>;
  return (
    <Stack gap="tight">
      <Notice tone="warn" title={`The world is upgraded from Minecraft ${world} to ${template.minecraft_version}`}>This cannot be undone. Keep a copy of the original.</Notice>
      <CheckboxField label="Upgrade the world" checked={plan.upgrade} onChange={(upgrade) => onChange({ ...plan, upgrade })} required />
    </Stack>
  );
}
