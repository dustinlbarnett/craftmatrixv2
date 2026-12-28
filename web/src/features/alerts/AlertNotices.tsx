import { useQuery } from "@tanstack/react-query";
import { queries, type Schema } from "@/api";
import { LinkButton, Notice, Time } from "@/components";

const useOpenAlerts = () => (useQuery(queries.alerts()).data ?? []).filter((a) => !a.resolved_at);
export const useAlertCount = () => useOpenAlerts().length;

/** The open problems of one host or server. `except` is what the page says already. */
export function AlertNotices({ of, except = [] }: { of: string; except?: Schema["Alert"]["kind"][] }) {
  return useOpenAlerts().filter((a) => a.subject_id === of && !except.includes(a.kind)).map((a) => (
    <Notice key={a.id} tone={a.category === "performance" ? "warn" : "bad"} title={a.title} actions={<LinkButton small to={a.link}>Look into it</LinkButton>}>
      {a.detail} Since <Time value={a.opened_at} />.
    </Notice>
  ));
}
