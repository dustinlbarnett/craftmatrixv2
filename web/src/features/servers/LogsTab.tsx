import { useState } from "react";
import { api, call, messageOf, useAction } from "@/api";
import { useMay } from "@/app/session";
import { CommandLine } from "@/components";
import { LogViewer, type Show } from "../logs/LogViewer";
import { useServer } from "./ServerPage";

export function LogsTab() {
  const server = useServer();
  const commands = useMay("admin", server.id) && takesCommands(server);
  return <LogViewer key={server.id} id={server.id} name={server.name} live={server.state !== "removed"} title={commands ? "Console" : "Log"}
    below={commands ? (show) => <Commands show={show} /> : undefined} />;
}

/** Whether the server has a console for commands, also while it is off. */
export const takesCommands = (server: ReturnType<typeof useServer>) => server.kind === "server" && server.state !== "removed";

function Commands({ show }: { show: Show }) {
  const server = useServer();
  const [answer, setAnswer] = useState("");
  const bedrock = server.software === "bedrock";
  const on = server.state === "running" || server.state === "unhealthy";
  const send = useAction((command: string) => call(api.POST("/instances/{id}/commands", { params: { path: { id: server.id } }, body: { command } })), { quiet: true });
  function run(command: string) {
    show("command", command);
    setAnswer("");
    send.mutate(command, {
      onSuccess: ({ output }) => {
        if (output) show("answer", output);
        setAnswer(output || "Sent");
      },
      onError: (error) => {
        const text = messageOf(error) ?? "Something went wrong.";
        show("refusal", text);
        setAnswer(text);
      },
    });
  }
  return <CommandLine label="Command" maxLength={1000} busy={send.isPending} disabled={!on} answer={answer} onSend={run}
    hint={!on ? "The server takes commands only while it is running." : bedrock ? "For example: list. The answer appears in the log." : "For example: list. The up arrow brings back earlier commands."} />;
}
