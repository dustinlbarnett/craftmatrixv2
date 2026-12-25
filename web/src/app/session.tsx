import { createContext, useContext } from "react";
import type { Schema } from "@/api";

const rank: Record<Schema["Role"], number> = { viewer: 1, operator: 2, admin: 3 };
export const allows = (has: Schema["Role"], needs: Schema["Role"]) => rank[has] >= rank[needs];

export const SessionContext = createContext<Schema["Session"] | null>(null);

export function useUser(): Schema["User"] {
  const session = useContext(SessionContext);
  if (!session) throw new Error("useUser needs a signed-in session");
  return session.user;
}

/** Whether the person may do something. The API checks again, so this only decides what to show. */
export function useMay(needs: Schema["Role"]): boolean {
  return allows(useUser().role, needs);
}
