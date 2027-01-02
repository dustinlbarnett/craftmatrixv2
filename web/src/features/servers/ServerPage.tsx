import { useQuery } from "@tanstack/react-query";
import { createContext, Suspense, useContext, type ReactNode } from "react";
import { Outlet, useOutletContext, useParams } from "react-router";
import { queries, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { LinkButton, Loading, Notice, Page } from "@/components";
import { AlertNotices } from "../alerts/AlertNotices";
import { QueryView } from "../QueryView";
import { software } from "../words";
import { ServerActions } from "./ServerActions";
import { ServerStatus } from "./ServerTable";

type Instance = Schema["Instance"];

const Chosen = createContext<Instance | null>(null);

/** Lets the parts of a server's page work elsewhere, for a server that was chosen there. */
export function ForServer({ server, children }: { server: Instance; children: ReactNode }) {
  return <Chosen value={server}>{children}</Chosen>;
}

/** The server that the open tab belongs to, or the chosen one. */
export function useServer(): Instance {
  const open = useOutletContext<Instance>();
  return useContext(Chosen) ?? open;
}

/** Whether this is shown on the page of the server, where files can be uploaded. */
export const useOnItsPage = () => useContext(Chosen) === null;

export function ServerPage() {
  const { id = "" } = useParams();
  return <QueryView query={useQuery(queries.instance(id))}>{(instance) => <ServerFrame instance={instance} />}</QueryView>;
}

function ServerFrame({ instance: i }: { instance: Instance }) {
  const operator = useMay("operator", i.id);
  const admin = useMay("admin", i.id);
  const everywhere = useMay("operator");
  const host = useQuery(queries.host(i.host_id));
  const to = `/servers/${i.id}`;
  const removed = i.state === "removed";
  const tabs = [
    { to, label: "Overview", end: true, show: true },
    { to: `${to}/customizations`, label: "Customizations", also: [`${to}/plugins`, `${to}/packs`, `${to}/addons`], show: i.kind === "server" && !removed },
    { to: `${to}/proxy`, label: "Servers", show: i.kind === "proxy" && !removed },
    { to: `${to}/portals`, label: "Portals", show: i.software === "paper" && i.proxy_id !== null && !removed },
    { to: `${to}/map`, label: "Map", show: operator && i.kind === "server" && i.software !== "bedrock" && !removed },
    { to: `${to}/performance`, label: "Performance", show: true },
    { to: `${to}/logs`, label: admin && i.kind === "server" && !removed ? "Console" : "Logs", show: operator },
    { to: `${to}/plugins`, label: "Plugins", show: i.kind === "proxy" && !removed },
    { to: `${to}/players`, label: "Players", show: operator && i.kind === "server" && !removed },
    { to: `${to}/settings`, label: "Settings", show: admin && !removed },
    { to: `${to}/files`, label: "Files", show: admin && !removed },
    { to: `${to}/backups`, label: "Backups", show: true },
  ].filter((t) => t.show);
  return (
    <Page title={i.name} parent={{ to: "/servers", label: "Servers" }} status={<ServerStatus instance={i} />}
      description={`${software(i)}${host.data ? ` on ${host.data.name}` : ""}`} tabs={tabs} actions={!removed && <ServerActions instance={i} />}>
      {removed && <Notice title="This server was removed" actions={everywhere && <LinkButton small to="/data">Backups and data</LinkButton>}>Its world is kept until someone deletes it, and its logs stay until they expire.</Notice>}
      {host.data?.status === "offline" && <Notice tone="warn" title={`${host.data.name} is offline`}>The server may still be running, but it cannot be managed until its host is back.</Notice>}
      {i.state === "missing" && <Notice tone="bad" title="The container is gone">Something outside the console removed it. The world is still there.</Notice>}
      <AlertNotices of={i.id} />
      <Suspense fallback={<Loading />}><Outlet context={i} /></Suspense>
    </Page>
  );
}
