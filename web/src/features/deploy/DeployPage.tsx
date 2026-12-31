import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useLocation, useNavigate, useSearchParams } from "react-router";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { Button, Facts, Form, FormActions, LinkButton, Loading, Notice, Page, Section, Stack, WizardSteps } from "@/components";
import { megabytes, num } from "@/lib/format";
import { worldFit } from "@/lib/version";
import { AddonFields } from "../addons/AddonFields";
import { namesOf } from "../addons/addons";
import { GameFields } from "../servers/GameFields";
import { badGamertags, badNames, emptyPlan, gamertags, nameProblem, newProxy, playerNames, proxyNameOf, standsAlone, toRequest, withAccess, withTemplate, type Plan } from "./plan";
import { useMissing } from "./Missing";
import { BothFields, BothPorts, EulaField, HostField, JoinFields, PlayerFields, ResourceFields, TemplateFields, placeProblem, useBothAddress, usePlacement, WorldVersion } from "./PlanFields";
import { useSteps } from "./useSteps";

const steps = ["Template", "Access and host", "Settings", "Review"];

/**
 * Deploys a new server or proxy, also with the add-ons that a page hands over in the history entry, or one on data that was kept from a
 * removed server.
 */
export function DeployPage() {
  const [search] = useSearchParams();
  const volumeId = search.get("volume");
  const volumes = useQuery({ ...queries.volumes(), enabled: volumeId !== null });
  const templates = useQuery(queries.templates());
  if (templates.isPending || (volumeId && volumes.isPending)) return <Loading />;
  const volume = volumes.data?.find((v) => v.id === volumeId && v.state === "retained");
  if (volumeId && !volume) return <Page title="New server"><Notice tone="bad" title="This data is no longer available" actions={<LinkButton small to="/data">Backups and data</LinkButton>}>It is in use, or it was deleted.</Notice></Page>;
  return <Wizard volume={volume ?? null} host={volume?.host_id ?? search.get("host") ?? ""} software={search.get("software")} templates={templates.data ?? []} />;
}

function Wizard({ volume, host, software, templates }: { volume: Schema["Volume"] | null; host: string; software: string | null; templates: Schema["Template"][] }) {
  const navigate = useNavigate();
  const instances = useQuery(queries.instances());
  const hosts = useQuery(queries.hosts());
  const { step, next, back } = useSteps();
  const [hostId, setHostId] = useState(host);
  const [whitelist, setWhitelist] = useState("");
  const [operators, setOperators] = useState("");
  const given = (useLocation().state as { addons?: Schema["AddonFile"][] } | null)?.addons;
  const [addons, setAddons] = useState(given ?? []);
  const [link, setLink] = useState("");
  const [wantsBeta, setBeta] = useState<boolean | null>(null);
  const beta = addons.length > 0 && (wantsBeta ?? addons.some((a) => a.needs_beta_apis));
  const original = templates.find((t) => t.id === volume?.template_id);
  const [filled, setPlan] = useState<Plan>(() => {
    const start = { ...emptyPlan, name: volume?.label ?? "" };
    const first = original ?? templates.find((t) => t.software === software);
    return first ? withTemplate(start, first) : start;
  });
  const template = templates.find((t) => t.id === filled.templateId);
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
    onSuccess: (out) => void navigate(out.batch ? `/activity/batches/${out.batch.id}` : `/servers/${out.instance.id}`),
  });
  const old = template && volume && worldFit(volume.minecraft_version, template.minecraft_version) === "downgrade";
  const missing = [
    !template ? "Choose a template." : !plan.name ? "Give the server a name." : nameProblem(plan.name, taken) ?? (both ? nameProblem(proxyNameOf(plan), [...taken, plan.name]) : null) ?? (old ? "Choose a template with the version of the world or a newer one." : bedrock && !volume && link.trim() ? "Press Add from link, or clear the link." : null),
    both && plan.port === both.bedrockPort ? "Choose two different ports." : placeProblem(placement.data, hostId),
    wrong.length > 0 ? "Correct the player names." : null,
    null,
  ][step] ?? null;
  const { guard, notice } = useMissing(missing, step);
  const send = guard(() => (step < steps.length - 1 ? next() : deploy.mutate()));
  const fields = { plan, onChange: setPlan };

  return (
    <Page title={volume ? `Deploy ${volume.label} again` : "New server"} parent={volume ? { to: "/data", label: "Backups and data" } : { to: "/servers", label: "Servers" }}
      description={volume && `On the data that was kept${volume.minecraft_version ? `, from Minecraft ${volume.minecraft_version}` : ""}.`}>
      <WizardSteps steps={steps} current={step} />
      <Section>
        <Form onSubmit={send}>
          {step === 0 && (
            <>
              <TemplateFields {...fields} offerBoth={!volume} fits={original && ((t) => t.kind === original.kind && (t.software === "bedrock") === (original.software === "bedrock"))} />
              {bedrock && !volume && <AddonFields files={addons} onFiles={setAddons} beta={beta} onBeta={setBeta} link={link} onLink={setLink} />}
              {volume && template && <WorldVersion {...fields} world={volume.minecraft_version} template={template} />}
            </>
          )}
          {step === 1 && template && (
            <>
              {both ? <BothPorts {...fields} both={both} /> : <JoinFields {...fields} kind={template.kind} bedrock={bedrock} />}
              <ResourceFields {...fields} />
              <HostField plan={plan} hostId={hostId} onHost={setHostId} only={volume?.host_id} />
              {both && hostId && <BothFields {...fields} both={both} address={address} />}
            </>
          )}
          {step === 2 && template && (
            <>
              <GameFields value={plan.settings} onChange={(settings) => setPlan({ ...plan, settings })} kind={template.kind} bedrock={bedrock} deployed={volume !== null} />
              {template.kind === "server" && !volume && <PlayerFields bedrock={bedrock} whitelist={whitelist} onWhitelist={setWhitelist} operators={operators} onOperators={setOperators} />}
            </>
          )}
          {step === 3 && template && (
            <Stack>
              <Summary plan={plan} template={template} host={hosts.data?.find((h) => h.id === hostId)?.name ?? ""} proxy={instances.data?.find((i) => i.id === plan.proxyId)?.name} addons={bedrock ? addons : []} beta={beta} address={address} />
              {template.kind === "server" && <EulaField {...fields} />}
              {deploy.error && <Notice tone="bad">{messageOf(deploy.error)}</Notice>}
            </Stack>
          )}
          {notice}
          <FormActions>
            {step > 0 ? <Button onClick={back}>Back</Button> : <LinkButton to="/servers">Cancel</LinkButton>}
            <Button submit kind="primary" busy={deploy.isPending}>{step === steps.length - 1 ? "Deploy" : "Continue"}</Button>
          </FormActions>
        </Form>
      </Section>
    </Page>
  );
}

export function Summary({ plan, template, label = "Template", host, proxy, addons = [], beta, address }: { plan: Plan; template: Pick<Schema["Template"], "name" | "memory_mb">; label?: string; host: string; proxy?: string; addons?: Schema["AddonFile"][]; beta?: boolean; address?: string }) {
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
    ]} />
  );
}
