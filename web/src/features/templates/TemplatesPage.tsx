import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, ConfirmDialog, DataTable, Dialog, EmptyState, FieldRow, Form, FormActions, IconButton, Notice, NumberField, Page, Section, SelectField, Text, TextField } from "@/components";
import { megabytes, num } from "@/lib/format";
import { fittingSettings, tidy } from "@/lib/settings";
import { QueryView } from "../QueryView";
import { GameFields } from "../servers/GameFields";
import { softwareNames } from "../words";

type Template = Schema["Template"];
type Image = Schema["Image"];
const at = (x: { id: string }) => ({ params: { path: { id: x.id } } });

export function TemplatesPage() {
  const templates = useQuery(queries.templates());
  const admin = useMay("admin");
  const [editing, setEditing] = useState<Template | "new" | null>(null);
  const [hiding, setHiding] = useState<Template | null>(null);
  const archive = useAction((t: Template) => call(api.DELETE("/templates/{id}", at(t))), { quiet: true, changes: [["templates"]], done: "Template removed", onSuccess: () => setHiding(null) });
  return (
    <Page title="Templates" description="What new servers start from. A change here does not affect servers that already run." actions={admin && <Button kind="primary" icon="add" onClick={() => setEditing("new")}>New template</Button>}>
      <Section flush>
        <QueryView query={templates}>
          {(all) => (
            <DataTable label="Templates" rows={all} rowKey={(t) => t.id} empty={<EmptyState title="No templates yet">You need one to deploy a server.</EmptyState>} columns={[
              { header: "Name", cell: (t) => <Text strong>{t.name}</Text> },
              { header: "Type", cell: (t) => softwareNames[t.software] },
              { header: "Minecraft", cell: (t) => t.minecraft_version ?? (t.software === "bedrock" ? "Newest" : "-") },
              { header: "Memory", numeric: true, cell: (t) => megabytes(t.memory_mb) },
              { header: "CPU limit", numeric: true, cell: (t) => (t.cpu_limit ? `${num(t.cpu_limit)} cores` : "None") },
              { header: "Actions", actions: true, cell: (t) => admin && <><IconButton icon="edit" label={`Edit ${t.name}`} onClick={() => setEditing(t)} /><IconButton icon="remove" label={`Remove ${t.name}`} onClick={() => setHiding(t)} /></> },
            ]} />
          )}
        </QueryView>
      </Section>
      <Images />
      {editing && <EditTemplate template={editing === "new" ? null : editing} onClose={() => setEditing(null)} />}
      {hiding && <ConfirmDialog title={`Remove ${hiding.name}?`} danger action="Remove template" busy={archive.isPending} error={messageOf(archive.error)} onConfirm={() => archive.mutate(hiding)} onClose={() => setHiding(null)} description="It can no longer be used for new servers. Servers made from it keep running." />}
    </Page>
  );
}

function EditTemplate({ template, onClose }: { template: Template | null; onClose: () => void }) {
  const images = useQuery(queries.images());
  const [name, setName] = useState(template?.name ?? "");
  const [software, setSoftware] = useState<Schema["Software"]>(template?.software ?? "paper");
  const [version, setVersion] = useState(template?.minecraft_version ?? "");
  const [image, setImage] = useState(template?.image_id ?? "");
  const [memory, setMemory] = useState<number | null>(template?.memory_mb ?? 4096);
  const [cpu, setCpu] = useState<number | null>(template?.cpu_limit ?? null);
  const [stop, setStop] = useState<number | null>(template?.stop_timeout_seconds ?? 120);
  const [settings, setSettings] = useState<Schema["InstanceSettings"]>(template?.settings ?? { max_players: 20 });
  const kind = software === "velocity" ? "proxy" : "server";
  const bedrock = software === "bedrock";
  // An image is made for one of the two games. Only the usual one for Bedrock says so in its name.
  const fitting = images.data?.filter((i) => i.kind === kind && (bedrock ? !/minecraft-server:/.test(i.reference) : !/minecraft-bedrock-server/.test(i.reference))) ?? [];
  // With one image of the right kind there is nothing to choose.
  const imageId = fitting.some((i) => i.id === image) ? image : fitting.length === 1 ? fitting[0]!.id : "";
  const save = useAction(() => {
    const { motd, max_players, lan_visible } = settings;
    const body = {
      name: name.trim(), kind, software, minecraft_version: kind === "proxy" ? null : version.trim() || null, image_id: imageId, memory_mb: memory ?? 256, cpu_limit: cpu, stop_timeout_seconds: stop ?? undefined,
      settings: tidy(kind === "proxy" ? { motd, max_players, lan_visible } : fittingSettings(settings, bedrock)),
    } as const;
    return template ? call(api.PUT("/templates/{id}", { ...at(template), body })) : call(api.POST("/templates", { body }));
  }, { quiet: true, changes: [["templates"]], done: "Template saved", onSuccess: onClose });
  return (
    <Dialog wide title={template ? `Edit ${template.name}` : "New template"} onClose={onClose}>
      <Form onSubmit={() => save.mutate()}>
        <TextField label="Name" value={name} onChange={setName} maxLength={64} required />
        <FieldRow>
          <SelectField label="Type" value={software} onChange={setSoftware} options={[{ value: "paper", label: "Paper (recommended)" }, { value: "fabric", label: "Fabric" }, { value: "forge", label: "Forge" }, { value: "neoforge", label: "NeoForge" }, { value: "bedrock", label: "Bedrock" }, { value: "velocity", label: "Velocity proxy" }]} />
          {bedrock && <TextField label="Minecraft version" value={version} onChange={setVersion} placeholder="1.26.71.1" pattern="[0-9]+(\.[0-9]+){2,3}" hint="Empty means the newest one, which is what the games of players have" optional />}
          {kind === "server" && !bedrock && <TextField label="Minecraft version" value={version} onChange={setVersion} placeholder="1.21.4" pattern="[0-9]+(\.[0-9]+)+" hint={`${software === "neoforge" ? "1.20.1" : software === "forge" ? "1.14" : "1.13"} or newer`} required />}
        </FieldRow>
        <SelectField label="Image" value={imageId} onChange={setImage} placeholder="Choose an image" options={fitting.map((i) => ({ value: i.id, label: i.reference }))} required />
        <FieldRow>
          <NumberField label="Memory" unit="MB" value={memory} onChange={setMemory} min={256} step={256} required />
          <NumberField label="CPU limit" unit="cores" value={cpu} onChange={setCpu} min={0.1} step={0.1} optional />
          <NumberField label="Time to stop" unit="seconds" value={stop} onChange={setStop} min={10} max={1800} required />
        </FieldRow>
        <GameFields value={settings} onChange={setSettings} kind={kind} bedrock={bedrock} />
        {save.error && <Notice tone="bad">{messageOf(save.error)}</Notice>}
        <FormActions><Button onClick={onClose}>Cancel</Button><Button submit kind="primary" busy={save.isPending}>Save</Button></FormActions>
      </Form>
    </Dialog>
  );
}

function Images() {
  const images = useQuery(queries.images());
  const admin = useMay("admin");
  const [reference, setReference] = useState("");
  const [kind, setKind] = useState<Schema["InstanceKind"]>("server");
  const [adding, setAdding] = useState(false);
  const [removing, setRemoving] = useState<Image | null>(null);
  const changes = [["images"]];
  const approve = useAction(() => call(api.POST("/images", { body: { reference: reference.trim(), kind } })), { quiet: true, changes, done: "Image approved", onSuccess: () => { setAdding(false); setReference(""); } });
  const remove = useAction((i: Image) => call(api.DELETE("/images/{id}", at(i))), { quiet: true, changes, done: "Image removed", onSuccess: () => setRemoving(null) });
  return (
    <Section title="Approved images" description="Templates can only use these container images." flush actions={admin && <Button small icon="add" onClick={() => setAdding(true)}>Approve image</Button>}>
      <QueryView query={images}>
        {(all) => (
          <DataTable label="Approved images" rows={all} rowKey={(i) => i.id} empty={<EmptyState title="No images yet" />} columns={[
            { header: "Image", cell: (i) => <Text mono>{i.reference}</Text> },
            { header: "For", cell: (i) => (i.kind === "proxy" ? "Proxies" : "Servers") },
            { header: "Actions", actions: true, cell: (i) => admin && <IconButton icon="remove" label={`Remove ${i.reference}`} onClick={() => setRemoving(i)} /> },
          ]} />
        )}
      </QueryView>
      {adding && (
        <ConfirmDialog title="Approve an image" action="Approve" busy={approve.isPending} missing={reference.trim() ? null : "Enter the name of the image."} error={messageOf(approve.error)} onConfirm={() => approve.mutate()} onClose={() => setAdding(false)} description="The platform is made for the itzg images. Only approve images whose maker you trust.">
          <TextField label="Image" value={reference} onChange={setReference} placeholder="docker.io/itzg/minecraft-server:java21" mono required />
          <SelectField label="For" value={kind} onChange={setKind} options={[{ value: "server", label: "Servers" }, { value: "proxy", label: "Proxies" }]} />
        </ConfirmDialog>
      )}
      {removing && <ConfirmDialog title="Remove this image?" danger action="Remove image" busy={remove.isPending} error={messageOf(remove.error)} onConfirm={() => remove.mutate(removing)} onClose={() => setRemoving(null)} description={<Text mono>{removing.reference}</Text>} />}
    </Section>
  );
}
