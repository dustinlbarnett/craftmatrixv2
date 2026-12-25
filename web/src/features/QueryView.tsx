import type { UseQueryResult } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { codeOf, messageOf } from "@/api";
import { Button, EmptyState, Loading } from "@/components";

/** Shows a read while it loads, when it fails and when it is there. */
export function QueryView<T>({ query, children }: { query: UseQueryResult<T>; children: (data: T) => ReactNode }) {
  if (query.data !== undefined) return children(query.data);
  if (query.isPending) return <Loading />;
  const title = codeOf(query.error) === "not_found" ? "This no longer exists" : codeOf(query.error) === "host_offline" ? "The host is offline" : "This could not be loaded";
  return <EmptyState title={title} actions={<Button onClick={() => void query.refetch()}>Try again</Button>}>{messageOf(query.error)}</EmptyState>;
}
