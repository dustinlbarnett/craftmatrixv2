import { useQuery } from "@tanstack/react-query";
import { queries, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { DataTable, EmptyState, EntryList, Page, Section, Status, TextLink, Time } from "@/components";
import { QueryView } from "../QueryView";
import { Channels } from "./Channels";
import { Limits } from "./Limits";

type Alert = Schema["Alert"];

export function AlertsPage() {
  const alerts = useQuery(queries.alerts());
  const everything = useMay("viewer");
  return (
    <Page title="Alerts" description={everything ? "Problems of your servers and hosts, and who hears about them." : "Problems of your servers."}>
      <QueryView query={alerts}>
        {(all) => {
          const open = all.filter((a) => !a.resolved_at);
          return (
            <Section title="Right now">
              {open.length === 0
                ? <EmptyState title="No problems">Servers, hosts, backups and schedules are checked every few seconds.</EmptyState>
                : <EntryList label="Open problems" entries={open.map((a) => ({
                  key: a.id, title: <TextLink to={a.link}>{a.title}</TextLink>, note: a.detail,
                  end: <Status tone={a.category === "performance" ? "warn" : "bad"}><Time value={a.opened_at} /></Status>,
                }))} />}
            </Section>
          );
        }}
      </QueryView>
      {everything && <Channels />}
      <Limits />
      <QueryView query={alerts}>{(all) => <Past alerts={all.filter((a) => a.resolved_at)} />}</QueryView>
    </Page>
  );
}

function Past({ alerts }: { alerts: Alert[] }) {
  return (
    <Section title="Earlier problems" flush>
      <DataTable label="Earlier problems" rows={alerts} rowKey={(a) => a.id} empty={<EmptyState title="None in the last 30 days" />} columns={[
        { header: "Problem", cell: (a) => <TextLink to={a.link}>{a.title}</TextLink> },
        { header: "Began", cell: (a) => <Time value={a.opened_at} exact /> },
        { header: "Ended", cell: (a) => <Time value={a.resolved_at} exact /> },
      ]} />
    </Section>
  );
}
