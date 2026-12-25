import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useNavigate, useSearchParams } from "react-router";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { Button, Facts, Form, FormActions, LinkButton, Loading, Notice, Page, Section, Stack, TextAreaField, WizardSteps } from "@/components";
import { megabytes, num } from "@/lib/format";
import { worldFit } from "@/lib/version";
import { GameFields } from "../servers/GameFields";
import { badNames, emptyPlan, nameProblem, playerNames, toRequest, withTemplate, type Plan } from "./plan";
import { EulaField, HostField, JoinFields, ResourceFields, TemplateFields, usePlacement, WorldVersion } from "./PlanFields";

const steps = ["Template", "Access and host", "Settings", "Review"];

/** Deploys a new server or proxy, or one on data that was kept from a removed server. */
export function DeployPage() {
  const [search] = useSearchParams();
  const volumeId = search.get("volume");
  const volumes = useQuery({ ...queries.volumes(), enabled: volumeId !== null });
  const templates = useQuery(queries.templates());
  if (templates.isPending || (volumeId && volumes.isPending)) return <Loading />;
  const volume = volumes.data?.find((v) => v.id === volumeId && v.state === "retained");
  if (volumeId && !volume) return <Page title="New server"><Notice tone="bad" title="This data is no longer available" actions={<LinkButton small to="/data">Stored data</LinkButton>}>It is in use, or it was deleted.</Notice></Page>;
  return <Wizard volume={volume ?? null} host={volume?.host_id ?? search.get("host") ?? ""} templates={templates.data ?? []} />;
}

function Wizard({ volume, host, templates }: { volume: Schema["Volume"] | null; host: string; templates: Schema["Template"][] }) {
  const navigate = useNavigate();
  const instances = useQuery(queries.instances());
  const hosts = useQuery(queries.hosts());
  const [step, setStep] = useState(0);
  const [hostId, setHostId] = useState(host);
  const [whitelist, setWhitelist] = useState("");
  const [operators, setOperators] = useState("");
  const [plan, setPlan] = useState<Plan>(() => {
    const original = templates.find((t) => t.id === volume?.template_id);
    const start = { ...emptyPlan, name: volume?.label ?? "" };
    return original ? withTemplate(start, original) : start;
  });
  const template = templates.find((t) => t.id === plan.templateId);
  const placement = usePlacement(plan);
  const fits = placement.data?.items.find((r) => r.host_id === hostId)?.fits ?? false;
  const taken = instances.data?.map((i) => i.name) ?? [];
  const wrong = [...badNames(playerNames(whitelist)), ...badNames(playerNames(operators))];
  const deploy = useAction(() => call(api.POST("/instances", {
    body: {
      ...toRequest(plan, template!), host_id: hostId, volume_id: volume?.id ?? null,
      ...(template!.kind === "server" && !volume ? { initial_whitelist: playerNames(whitelist), initial_operators: playerNames(operators) } : {}),
    },
  })), {
    quiet: true, changes: [["instances"], ["hosts"], ["volumes"]],
    onSuccess: (out) => void navigate(out.batch ? `/activity/batches/${out.batch.id}` : `/servers/${out.instance.id}`),
  });
  const ready = [
    template !== undefined && !!plan.name && !nameProblem(plan.name, taken) && (!volume || worldFit(volume.minecraft_version, template.minecraft_version) !== "downgrade"),
    hostId !== "" && fits,
    wrong.length === 0,
    true,
  ][step];
  const next = () => (step < steps.length - 1 ? setStep(step + 1) : deploy.mutate());
  const fields = { plan, onChange: setPlan };

  return (
    <Page title={volume ? `Deploy ${volume.label} again` : "New server"} parent={volume ? { to: "/data", label: "Stored data" } : { to: "/servers", label: "Servers" }}
      description={volume && `On the data that was kept${volume.minecraft_version ? `, from Minecraft ${volume.minecraft_version}` : ""}.`}>
      <WizardSteps steps={steps} current={step} />
      <Section>
        <Form onSubmit={next}>
          {step === 0 && (
            <>
              <TemplateFields {...fields} kind={volume ? templates.find((t) => t.id === volume.template_id)?.kind : undefined} />
              {volume && template && <WorldVersion {...fields} world={volume.minecraft_version} template={template} />}
            </>
          )}
          {step === 1 && template && (
            <>
              <JoinFields {...fields} kind={template.kind} />
              <ResourceFields {...fields} />
              <HostField plan={plan} hostId={hostId} onHost={setHostId} only={volume?.host_id} />
            </>
          )}
          {step === 2 && template && (
            <>
              <GameFields value={plan.settings} onChange={(settings) => setPlan({ ...plan, settings })} kind={template.kind} deployed={volume !== null} />
              {template.kind === "server" && !volume && (
                <>
                  <TextAreaField label="Whitelist" value={whitelist} onChange={setWhitelist} rows={2} hint="Player names, separated by spaces or commas" optional />
                  <TextAreaField label="Operators" value={operators} onChange={setOperators} rows={2} hint="They can use every command in the game" error={wrong.length > 0 ? `Not a player name: ${wrong.join(", ")}` : null} optional />
                </>
              )}
            </>
          )}
          {step === 3 && template && (
            <Stack>
              <Summary plan={plan} template={template} host={hosts.data?.find((h) => h.id === hostId)?.name ?? ""} proxy={instances.data?.find((i) => i.id === plan.proxyId)?.name} />
              {template.kind === "server" && <EulaField {...fields} />}
              {deploy.error && <Notice tone="bad">{messageOf(deploy.error)}</Notice>}
            </Stack>
          )}
          <FormActions>
            {step > 0 ? <Button onClick={() => setStep(step - 1)}>Back</Button> : <LinkButton to="/servers">Cancel</LinkButton>}
            <Button submit kind="primary" disabled={!ready} busy={deploy.isPending}>{step === steps.length - 1 ? "Deploy" : "Continue"}</Button>
          </FormActions>
        </Form>
      </Section>
    </Page>
  );
}

export function Summary({ plan, template, host, proxy }: { plan: Plan; template: Schema["Template"]; host: string; proxy?: string }) {
  return (
    <Facts items={[
      { label: "Name", value: plan.name },
      { label: "Template", value: template.name },
      { label: "Host", value: host },
      { label: "Memory", value: megabytes(plan.memory ?? template.memory_mb) },
      { label: "CPU limit", value: plan.cpu ? `${num(plan.cpu)} cores` : "None" },
      { label: "Players join", value: plan.exposure === "direct" ? `Directly on port ${plan.port}` : proxy ? `Through ${proxy}, as ${plan.alias.trim() || plan.name}` : "Not yet, it has no proxy" },
    ]} />
  );
}
