import { LogViewer } from "../logs/LogViewer";
import { useServer } from "./ServerPage";

export function LogsTab() {
  const server = useServer();
  return <LogViewer id={server.id} name={server.name} live={server.state !== "removed"} />;
}
