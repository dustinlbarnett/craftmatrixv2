import { useQuery } from "@tanstack/react-query";
import { useNavigate, useSearchParams } from "react-router";
import { api, call } from "@/api";
import { DataTable, EmptyState, Row, Section, Segments, Stack, Status, Text, TextLink, Time } from "@/components";
import { bytes } from "@/lib/format";
import { QueryView } from "../QueryView";
import { useServer } from "../servers/ServerPage";
import { Explorer } from "./Explorer";
import { FileEditor } from "./FileEditor";
import { show } from "./paths";

export function FilesTab() {
  const [search] = useSearchParams();
  const navigate = useNavigate();
  const file = search.get("file");
  if (file) return <FileEditor key={file} path={file} />;
  const view = search.get("view") === "settings" ? "settings" : "all";
  const path = search.get("path") ?? "";
  return (
    <Stack>
      <Row><Segments label="Show" value={view} onChange={(v) => void navigate(show(v === "settings" ? { view: v } : {}))} options={[{ value: "all", label: "All files" }, { value: "settings", label: "Settings files" }]} /></Row>
      {view === "settings" ? <SettingsFiles /> : <Explorer key={path} path={path} />}
    </Stack>
  );
}

function SettingsFiles() {
  const server = useServer();
  const query = useQuery({ queryKey: ["instance", server.id, "files", "settings"], queryFn: () => call(api.GET("/instances/{id}/config-files", { params: { path: { id: server.id } } })) });
  return (
    <QueryView query={query}>
      {({ items }) => (
        <Section title="Settings files" description="Text files with settings from every folder of the server, in one list." flush>
          <DataTable label="Settings files" rows={items} rowKey={(f) => f.path} empty={<EmptyState title="No settings files yet">Servers create them when they first start.</EmptyState>} columns={[
            { header: "File", cell: (f) => <TextLink to={show({ file: f.path })}>{f.path}</TextLink> },
            { header: "State", cell: (f) => f.versions.includes("waiting") ? <Status tone="busy">Waiting for a restart</Status> : f.versions.includes("failed") ? <Status tone="bad">Last change failed</Status> : <Text tone="muted">In use</Text> },
            { header: "Size", numeric: true, cell: (f) => bytes(f.size_bytes) },
            { header: "Changed", cell: (f) => <Time value={f.modified_at} /> },
          ]} />
        </Section>
      )}
    </QueryView>
  );
}
