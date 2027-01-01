import { useQuery } from "@tanstack/react-query";
import { useLocation, useNavigate, useSearchParams } from "react-router";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { Button, Facts, Form, FormActions, LinkButton, Loading, Notice, Page, Section, Stack, WizardSteps, useMissing } from "@/components";
import { megabytes, num } from "@/lib/format";
import { inWords } from "@/lib/settings";
import { worldFit } from "@/lib/version";
import { AddonFields } from "../addons/AddonFields";
import { namesOf } from "../addons/addons";
import { useKept } from "../drafts";
import { useSending } from "../sending";
import { GameFields } from "../servers/GameFields";
import { badGamertags, badNames, emptyPlan, gamertags, nameProblem, newProxy, playerNames, proxyNameOf, standsAlone, toRequest, withAccess, withTemplate, type Plan } from "./plan";
import { BothFields, BothPorts, EulaField, HostField, JoinFields, PlayerFields, ResourceFields, TemplateFields, placeProblem, useBothAddress, usePlacement, WorldVersion } from "./PlanFields";
import { useSteps } from "./useSteps";

type AddonFile = Schema["AddonFile"];
const steps = ["Template", "Access and host", "Settings", "Review"];

/**
 * Deploys a new server or proxy, also with the add-ons that a page hands over in the history entry, or one on data that was kept from a
 * removed server.
 */
export function DeployPage() {
  const [search] = useSearchParams();
  const volumeId = search.get("volume");
  const given = (useLocation().state as { addons?: AddonFile[] } | null)?.addons ?? [];
  const volumes = useQuery({ ...queries.volumes(), enabled: volumeId !== null });
  const templates = useQuery(queries.templates());
  if (templates.isPending || (volumeId && volumes.isPending)) return <Loading />;
  const volume = volumes.data?.find((v) => v.id === volumeId && v.state === "retained");
  if (volumeId && !volume) return <Page title="New server"><Notice tone="bad" title="This data is no longer available" actions={<LinkButton small to="/data">Backups and data</LinkButton>}>It is in use, or it was deleted.</Notice></Page>;
  const host = volume?.host_id ?? search.get("host") ?? "";
  const software = search.get("software");
  // Each way to come here has a form of its own.
  const key = ["deploy", volumeId, host, software, ...given.map((a) => a.sha256)].join(" ");
  return <Wizard key={key} name={key} given={given} volume={volume ?? null} host={host} software={software} templates={templates.data ?? []} />;
}

function Wizard({ name, given, volume, host, software, templates }: { /** Names what is kept of it. */ name: string; given: AddonFile[]; volume: Schema["Volume"] | null; host: string; software: string | null; templates: Schema["Template"][] }) {
  const navigate = useNavigate();
  const instances = useQuery(queries.instances());
  const hosts = useQuery(queries.hosts());
  const original = templates.find((t) => t.id === volume?.template_id);
  const form = useKept(name, () => {
    const start = { ...emptyPlan, name: volume?.label ?? "" };
    const first = original ?? templates.find((t) => t.software === software);
    return { plan: first ? withTemplate(start, first) : start, hostId: host, whitelist: "", operators: "", addons: given, link: "", wantsBeta: null as boolean | null, reached: 0 };
  });
  const { set } = form;
  const { plan: filled, hostId, whitelist, operators, addons, link, wantsBeta } = form.value;
  const sending = useSending(name);
  const beta = addons.length > 0 && (wantsBeta ?? addons.some((a) => a.needs_beta_apis));
  const template = templates.find((t) => t.id === filled.templateId);
  // The template may be gone when the person comes back.
  const { step, next, back } = useSteps(template ? form.value.reached : 0, (reached) => set({ reached }));
  const plan = template && standsAlone(template) ? filled : withAccess(filled, instances.data);
  const placement = usePlacement(plan);
  const { both } = plan;
  const address = useBothAddress(both, hostId);
  const taken = instances.data?.map((i) => i.name) ?? [];
  const bedrock = template?.software === "bedrock";
  const wrong = bedrock ? badGamertags(gamertags(whitelist)) : [...badNames(playerNames(whitelist)), ...badNames(playerNames(operators))];
  const deploy = useAction(() => call(api.POST("/instances", {
    body: {
      ...toRequest(plan, template!), host_id: hostId, volume_id: volume?.id ?? null,
      ...(both ? { new_proxy: newProxy(plan, both, address) } : {}),
      ...(template!.kind === "server" && !volume ? (bedrock ? { initial_whitelist: gamertags(whitelist), addons: addons.map(({ sha256, file_name }) => ({ sha256, file_name })), beta_apis: beta } : { initial_whitelist: playerNames(whitelist), initial_operators: playerNames(operators) }) : {}),
    },
  })), {
    quiet: true, changes: [["instances"], ["hosts"], ["volumes"]],
    onSuccess: (out) => {
      form.finish();
      void navigate(out.batch ? `/activity/batches/${out.batch.id}` : `/servers/${out.instance.id}`);
    },
  });
  const old = template && volume && worldFit(volume.minecraft_version, template.minecraft_version) === "downgrade";
  const missing = [
    !template ? "Choose a template." : !plan.name ? "Give the server a name." : nameProblem(plan.name, taken) ?? (both ? nameProblem(proxyNameOf(plan), [...taken, plan.name]) : null) ?? (old ? "Choose a template with the version of the world or a newer one." : bedrock && sending.busy ? "Wait until the add-on is uploaded, or cancel it." : bedrock && !volume && link.trim() ? "Press Add from link, or clear the link." : null),
    both && plan.port === both.bedrockPort ? "Choose two different ports." : placeProblem(placement.data, hostId),
    wrong.length > 0 ? "Correct the player names." : null,
    null,
  ][step] ?? null;
  const { guard, notice } = useMissing(missing, step);
  const send = guard(() => (step < steps.length - 1 ? next() : deploy.mutate()));
  const fields = { plan, onChange: (next: Plan) => set({ plan: next }) };

  return (
    <Page title={volume ? `Deploy ${volume.label} again` : "New server"} parent={volume ? { to: "/data", label: "Backups and data" } : { to: "/servers", label: "Servers" }}
      description={volume && `On the data that was kept${volume.minecraft_version ? `, from Minecraft ${volume.minecraft_version}` : ""}.`}>
      <WizardSteps steps={steps} current={step} />
      {form.notice}
      <Section>
        <Form onSubmit={send}>
          {step === 0 && (
            <>
              <TemplateFields {...fields} offerBoth={!volume} fits={original && ((t) => t.kind === original.kind && (t.software === "bedrock") === (original.software === "bedrock"))} />
              {bedrock && !volume && <AddonFields place={name} files={addons} onFiles={(change) => set((now) => ({ addons: change(now.addons) }))} beta={beta} onBeta={(on) => set({ wantsBeta: on })} link={link} onLink={(text) => set({ link: text })} />}
              {volume && template && <WorldVersion {...fields} world={volume.minecraft_version} template={template} />}
            </>
          )}
          {step === 1 && template && (
            <>
              {both ? <BothPorts {...fields} both={both} /> : <JoinFields {...fields} kind={template.kind} bedrock={bedrock} />}
              <ResourceFields {...fields} />
              <HostField plan={plan} hostId={hostId} onHost={(id) => set({ hostId: id })} only={volume?.host_id} />
              {both && hostId && <BothFields {...fields} both={both} address={address} />}
            </>
          )}
          {step === 2 && template && (
            <>
              <GameFields value={plan.settings} onChange={(settings) => fields.onChange({ ...plan, settings })} kind={template.kind} bedrock={bedrock} deployed={volume !== null} />
              {template.kind === "server" && !volume && <PlayerFields bedrock={bedrock} whitelist={whitelist} onWhitelist={(text) => set({ whitelist: text })} operators={operators} onOperators={(text) => set({ operators: text })} />}
            </>
          )}
          {step === 3 && template && (
            <Stack>
              <Summary plan={plan} template={template} host={hosts.data?.find((h) => h.id === hostId)?.name ?? ""} proxy={instances.data?.find((i) => i.id === plan.proxyId)?.name} addons={bedrock ? addons : []} beta={beta} address={address} {...(template.kind === "server" && !volume ? { whitelist: bedrock ? gamertags(whitelist) : playerNames(whitelist), operators: bedrock ? [] : playerNames(operators) } : {})} />
              {template.kind === "server" && <EulaField {...fields} />}
              {deploy.error && <Notice tone="bad">{messageOf(deploy.error)}</Notice>}
            </Stack>
          )}
          {notice}
          <FormActions>
            {step > 0 ? <Button onClick={back}>Back</Button> : <LinkButton to="/servers" onClick={form.finish}>Cancel</LinkButton>}
            <Button submit kind="primary" busy={deploy.isPending}>{step === steps.length - 1 ? "Deploy" : "Continue"}</Button>
          </FormActions>
        </Form>
      </Section>
    </Page>
  );
}

export function Summary({ plan, template, label = "Template", host, proxy, addons = [], beta, address, whitelist = [], operators = [] }: { plan: Plan; template: Pick<Schema["Template"], "name" | "memory_mb">; label?: string; host: string; proxy?: string; addons?: Schema["AddonFile"][]; beta?: boolean; address?: string; /** The first players. */ whitelist?: string[]; operators?: string[] }) {
  const { both } = plan;
  return (
    <Facts items={[
      { label: "Name", value: plan.name },
      { label, value: template.name },
      { label: "Host", value: host },
      { label: "Memory", value: megabytes(plan.memory ?? template.memory_mb) },
      { label: "CPU limit", value: plan.cpu ? `${num(plan.cpu)} cores` : "None" },
      ...(both ? [{ label: "Proxy", value: `${proxyNameOf(plan)}, with ${megabytes(both.proxyMemory)} of memory` }] : []),
      { label: both ? "Java players join" : "Players join", value: both ? `On port ${plan.port}` : plan.exposure === "direct" ? `Directly on port ${plan.port}` : proxy ? `Through ${proxy}, as ${plan.alias.trim() || plan.name}` : "Not yet, it has no proxy" },
      ...(both ? [
        { label: "Bedrock players join", value: `At ${address}, port ${both.bedrockPort}${both.consoles ? ", and consoles through a friend" : ""}` },
        { label: "Local network", value: both.lan ? "Java players there find it by themselves" : "Not shown" },
      ] : []),
      ...(addons.length > 0 ? [{ label: "Add-ons", value: `${namesOf(addons)}${beta ? ", with Beta APIs" : ""}` }] : []),
      ...inWords(plan.settings),
      ...(whitelist.length > 0 ? [{ label: "Players on the whitelist", value: whitelist.join(", ") }] : []),
      ...(operators.length > 0 ? [{ label: "Operators", value: operators.join(", ") }] : []),
    ]} />
  );
}
