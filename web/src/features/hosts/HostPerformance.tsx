import { useQuery } from "@tanstack/react-query";
import { useParams } from "react-router";
import { queries } from "@/api";
import { Page } from "@/components";
import { QueryView } from "../QueryView";
import { Performance } from "../servers/PerformanceTab";
import { HostStatus } from "./HostParts";
import { hostTabs } from "./HostPage";

export function HostPerformancePage() {
  const { id = "" } = useParams();
  return (
    <QueryView query={useQuery(queries.host(id))}>
      {(host) => <Page title={host.name} parent={{ to: "/hosts", label: "Hosts" }} status={<HostStatus host={host} />} tabs={hostTabs(host.id)}><Performance of="hosts" id={host.id} /></Page>}
    </QueryView>
  );
}
