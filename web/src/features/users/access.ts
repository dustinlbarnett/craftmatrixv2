import type { Schema } from "@/api/client";

export type Access = { role: Schema["Role"]; servers: Schema["ServerAccess"][] };

export const roleNames: Record<Schema["Role"], string> = { limited: "Chosen servers only", viewer: "Viewer", operator: "Operator", admin: "Admin" };

const order = ["viewer", "operator", "admin"] as const;

/** The roles on a server that give more than one for all servers. */
export const above = (role: Schema["Role"]) => (role === "limited" ? [...order] : order.slice(order.indexOf(role) + 1));

/** Leaves out what the role for all servers gives already. */
export const needed = ({ role, servers }: Access): Access => ({ role, servers: servers.filter((s) => above(role).includes(s.role)) });

/** Whether somebody with this could see nothing at all. */
export const lacks = (a: Access) => a.role === "limited" && a.servers.length === 0;

export function same(a: Access, b: Access): boolean {
  const list = (x: Access) => x.servers.map((s) => `${s.instance_id} ${s.role}`).sort().join();
  return a.role === b.role && list(a) === list(b);
}

/** Such as "lobby (Viewer), survival (Admin)". */
export function serversIn(servers: Access["servers"], instances: Pick<Schema["Instance"], "id" | "name">[]): string {
  return servers.map((s) => `${instances.find((i) => i.id === s.instance_id)?.name ?? "a server"} (${roleNames[s.role]})`).sort((a, b) => a.localeCompare(b)).join(", ");
}
