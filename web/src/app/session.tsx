import { createContext, useContext } from "react";
import type { Schema } from "@/api";

const rank: Record<Schema["Role"], number> = { limited: 0, viewer: 1, operator: 2, admin: 3 };
export const allows = (has: Schema["Role"], needs: Schema["Role"]) => rank[has] >= rank[needs];

type User = Pick<Schema["User"], "role" | "servers">;
type ServerRole = Schema["ServerRole"];

/** A role on one server adds to the role for all of them. Without a server, only the one for all counts. */
export const mayOn = (user: User, needs: ServerRole, server?: string | null) =>
  allows(user.role, needs) || (server != null && user.servers.some((s) => s.instance_id === server && allows(s.role, needs)));
export const mayAnywhere = (user: User, needs: ServerRole) => allows(user.role, needs) || user.servers.some((s) => allows(s.role, needs));

export const SessionContext = createContext<Schema["Session"] | null>(null);

export function useUser(): Schema["User"] {
  const session = useContext(SessionContext);
  if (!session) throw new Error("useUser needs a signed-in session");
  return session.user;
}

/** Whether the person may do something on a server, or on all of them if none is given. The API checks again, so this only decides what to show. */
export function useMay(needs: ServerRole, server?: string | null): boolean {
  return mayOn(useUser(), needs, server);
}

/** The same for a server that is picked later, such as one of a list. */
export function useMayOn(): (needs: ServerRole, server?: string | null) => boolean {
  const user = useUser();
  return (needs, server) => mayOn(user, needs, server);
}

/** Whether the person may do something on at least one server. */
export function useMayAnywhere(needs: ServerRole): boolean {
  return mayAnywhere(useUser(), needs);
}
