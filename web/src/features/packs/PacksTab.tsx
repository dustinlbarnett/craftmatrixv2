import { useSearchParams } from "react-router";
import { Stack } from "@/components";
import { KindSwitch } from "../customizations/KindSwitch";
import { DataPacks } from "./DataPacks";
import { ResourcePack } from "./ResourcePack";

/** Data packs change the game on the server, and the resource pack how it looks for players. */
export function PacksTab() {
  const [search] = useSearchParams();
  const resource = search.get("view") === "resource-pack";
  return (
    <Stack gap="loose">
      <KindSwitch view={resource ? "packs?view=resource-pack" : "packs"} />
      {resource ? <ResourcePack /> : <DataPacks />}
    </Stack>
  );
}
