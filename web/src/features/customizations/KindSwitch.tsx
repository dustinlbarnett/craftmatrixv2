import { useNavigate } from "react-router";
import { Row, Segments } from "@/components";
import { useServer } from "../servers/ServerPage";
import { runsMods } from "../words";

type View = "customizations" | "addons" | "plugins" | "packs" | "packs?view=resource-pack";

/** Leads from one kind of customization of a server to the others. */
export function KindSwitch({ view }: { view: View }) {
  const server = useServer();
  const navigate = useNavigate();
  const options: { value: View; label: string }[] = [
    { value: "customizations", label: "All" },
    ...(server.software === "bedrock" ? [{ value: "addons" as const, label: "Add-ons and packs" }] : [
      { value: "plugins" as const, label: runsMods(server) ? "Mods" : "Plugins" },
      { value: "packs" as const, label: "Data packs" },
      { value: "packs?view=resource-pack" as const, label: "Resource pack" },
    ]),
  ];
  return <Row><Segments label="Show" value={view} onChange={(v) => void navigate(`/servers/${server.id}/${v}`)} options={options} /></Row>;
}
