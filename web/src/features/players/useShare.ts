import { useQueryClient } from "@tanstack/react-query";
import { api, call, queries, useAction, type Schema } from "@/api";

type Changes = Schema["SharedPlayerChanges"]["changes"];

/** Changes the bans and whitelist of all servers. */
export function useShare() {
  const client = useQueryClient();
  return useAction((changes: Changes) => call(api.POST("/shared-players", { body: { changes } })), {
    done: (_, changes) => said(changes),
    onSuccess: (lists) => client.setQueryData(queries.sharedPlayers().queryKey, lists),
  });
}

function said(changes: Changes): string {
  const [first] = changes;
  const who = changes.length === 1 && first ? first.name : `${changes.length} players`;
  const one = changes.length === 1;
  switch (first?.action) {
    case "ban": return `${who} ${one ? "is" : "are"} banned on all servers`;
    case "unban": return `${who} ${one ? "is" : "are"} no longer banned on any server`;
    case "whitelist_add": return `${who} ${one ? "is" : "are"} on the whitelist of all servers`;
    default: return `${who} ${one ? "is" : "are"} no longer on any whitelist`;
  }
}
