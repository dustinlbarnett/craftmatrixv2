import { useQuery } from "@tanstack/react-query";
import { Outlet, useOutletContext, useParams } from "react-router";
import { queries, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { LinkButton, Notice, Page } from "@/components";
import { QueryView } from "../QueryView";
import { software } from "../words";
import { ServerActions } from "./ServerActions";
import { ServerStatus } from "./ServerTable";

type Instance = Schema["Instance"];

/** The server that the open tab belongs to. */
export const useServer = () => useOutletContext<Instance>();

export function ServerPage() {
  const { id = "" } = useParams();
  return <QueryView query={useQuery(queries.instance(id))}>{(instance) => <ServerFrame instance={instance} />}</QueryView>;
}

function ServerFrame({ instance: i }: { instance: Instance }) {
  const operator = useMay("operator");
  const host = useQuery(queries.host(i.host_id));
  const to = `/servers/${i.id}`;
  const removed = i.state === "removed";
  const tabs = [{ to, label: "Overview", end: true }];
  return (
    <Page title={i.name} parent={{ to: "/servers", label: "Servers" }} status={<ServerStatus instance={i} />}
      description={`${software(i)}${host.data ? ` on ${host.data.name}` : ""}`} tabs={tabs} actions={!removed && <ServerActions instance={i} />}>
      {removed && <Notice title="This server was removed" actions={operator && <LinkButton small to="/data">Stored data</LinkButton>}>Its world is kept until someone deletes it, and its logs stay until they expire.</Notice>}
      {host.data?.status === "offline" && <Notice tone="warn" title={`${host.data.name} is offline`}>The server may still be running, but it cannot be managed until its host is back.</Notice>}
      {i.state === "missing" && <Notice tone="bad" title="The container is gone">Something outside the console removed it. The world is still there.</Notice>}
      <Outlet context={i} />
    </Page>
  );
}
