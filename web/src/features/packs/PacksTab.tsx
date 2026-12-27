import { useNavigate, useSearchParams } from "react-router";
import { Row, Segments, Stack } from "@/components";
import { DataPacks } from "./DataPacks";
import { ResourcePack } from "./ResourcePack";

/** Data packs change the game on the server, and the resource pack how it looks for players. */
export function PacksTab() {
  const [search] = useSearchParams();
  const navigate = useNavigate();
  const view = search.get("view") === "resource-pack" ? "resource-pack" : "data-packs";
  return (
    <Stack gap="loose">
      <Row><Segments label="Show" value={view} onChange={(v) => void navigate(v === "data-packs" ? "." : `?view=${v}`)} options={[{ value: "data-packs", label: "Data packs" }, { value: "resource-pack", label: "Resource pack" }]} /></Row>
      {view === "data-packs" ? <DataPacks /> : <ResourcePack />}
    </Stack>
  );
}
