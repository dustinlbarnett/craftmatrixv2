import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, FieldRow, Form, FormActions, Notice, NumberField, Section } from "@/components";
import { QueryView } from "../QueryView";

type Settings = Schema["AlertSettings"];

export function Limits() {
  const admin = useMay("admin");
  const settings = useQuery({ ...queries.alertSettings(), enabled: admin });
  if (!admin) return null;
  return <QueryView query={settings}>{(s) => <Edit key={JSON.stringify(s)} saved={s} />}</QueryView>;
}

function Edit({ saved }: { saved: Settings }) {
  const [now, setNow] = useState<{ [K in keyof Settings]: number | null }>(saved);
  const save = useAction(() => call(api.PUT("/alert-settings", { body: now as Settings })), { quiet: true, changes: [["alert-settings"]], done: "Saved" });
  const percent = (key: keyof Settings, label: string) =>
    <NumberField label={label} unit="%" value={now[key]} onChange={(v) => setNow({ ...now, [key]: v })} min={50} max={100} step={1} required />;
  return (
    <Section title="When use is too high" description="For each host, and for the CPU of servers that have a CPU limit. Less than 2 GB of free disk space is always a problem.">
      <Form onSubmit={() => save.mutate()}>
        <FieldRow>{percent("cpu_percent", "CPU")}{percent("memory_percent", "Memory")}</FieldRow>
        <FieldRow>
          {percent("disk_percent", "Disk")}
          <NumberField label="For at least" unit="minutes" value={now.minutes} onChange={(minutes) => setNow({ ...now, minutes })} min={2} max={60} step={1} hint="Of CPU and memory use, on average" required />
        </FieldRow>
        {save.error && <Notice tone="bad">{messageOf(save.error)}</Notice>}
        <FormActions><Button submit kind="primary" disabled={(Object.keys(saved) as (keyof Settings)[]).every((k) => now[k] === saved[k])} busy={save.isPending}>Save</Button></FormActions>
      </Form>
    </Section>
  );
}
