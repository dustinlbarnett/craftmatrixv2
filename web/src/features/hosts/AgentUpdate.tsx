import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, messageOf, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, ConfirmDialog, CopyText, Dialog, EntryList, LinkButton, Notice, Stack, Text } from "@/components";
import { QueryView } from "../QueryView";

const at = (host: Schema["Host"]) => ({ params: { path: { id: host.id } } });

const direct = (host: Schema["Host"]) => host.agent_updatable && host.status === "online";

/** Says that the agent is outdated, being updated or could not be updated, with the way to go on. */
export function AgentNotice({ host }: { host: Schema["Host"] }) {
  const update = host.agent_update;
  if (update?.state === "running") {
    return <Notice title={`Updating the agent to ${update.version}`}>Servers keep running. The host may not answer for a moment.</Notice>;
  }
  if (!host.agent_outdated && !update) return null;
  const button = <AgentButton host={host} />;
  return update
    ? <Notice tone="bad" title="The agent was not updated" actions={button}>{update.message}</Notice>
    : <Notice tone="warn" title="The agent is older than the control plane" actions={button}>
        {direct(host) ? "Update it from here. Servers keep running."
          : host.agent_updatable ? "It can be updated from here once the host answers."
            : "Run the install command on the host once more. After that, you can update it from here."}
      </Notice>;
}

/** Updates an outdated agent, or shows the command that does. A list of hosts names the host in the label. */
export function AgentButton({ host, named }: { host: Schema["Host"]; named?: boolean }) {
  const admin = useMay("admin");
  const [open, setOpen] = useState(false);
  if (!admin || host.agent_update?.state === "running") return null;
  const text = !direct(host) ? "Show the command" : host.agent_update ? "Try again" : "Update agent";
  const close = () => setOpen(false);
  return (
    <>
      <Button small label={named ? `${text} for ${host.name}` : undefined} onClick={() => setOpen(true)}>{text}</Button>
      {open && (direct(host) ? <UpdateAgent host={host} onClose={close} /> : <InstallAgent host={host} onClose={close} />)}
    </>
  );
}

const effects = "Servers keep running, and players notice nothing. You cannot manage them for about a minute, and uploads and downloads of files on the host stop. If the new version does not start, the old one comes back.";

function UpdateAgent({ host, onClose }: { host: Schema["Host"]; onClose: () => void }) {
  const update = useAction(() => call(api.POST("/hosts/{id}/agent-update", at(host))), { quiet: true, changes: [["host", host.id], ["hosts"]], onSuccess: onClose });
  return (
    <ConfirmDialog title={`Update the agent on ${host.name}?`} action="Update agent" busy={update.isPending} error={messageOf(update.error)} onConfirm={() => update.mutate()} onClose={onClose}
      description={effects} />
  );
}

/** Updates every outdated agent that can be updated from here, if there are several. */
export function UpdateAllAgents({ hosts }: { hosts: Schema["Host"][] }) {
  const admin = useMay("admin");
  const [chosen, setChosen] = useState<Schema["Host"][] | null>(null);
  const old = hosts.filter((h) => h.agent_outdated && h.agent_update?.state !== "running");
  const ready = old.filter(direct);
  return (
    <>
      {admin && ready.length > 1 && <Button small onClick={() => setChosen(ready)}>Update all agents</Button>}
      {chosen && <UpdateAgents hosts={chosen} others={old.filter((h) => !direct(h))} onClose={() => setChosen(null)} />}
    </>
  );
}

function UpdateAgents({ hosts, others, onClose }: { hosts: Schema["Host"][]; others: Schema["Host"][]; onClose: () => void }) {
  const [left, setLeft] = useState<{ host: Schema["Host"]; reason?: string }[]>(hosts.map((host) => ({ host })));
  const refused = left.some((l) => l.reason);
  // One host that refuses, for example because a job runs there, does not hold up the others.
  const update = useAction(async () => {
    const results = await Promise.all(left.map(({ host }) =>
      call(api.POST("/hosts/{id}/agent-update", at(host))).then(() => [], (error: unknown) => [{ host, reason: messageOf(error) ?? "Something went wrong." }])));
    return results.flat();
  }, { quiet: true, changes: [["host"], ["hosts"]], onSuccess: (rest) => (rest.length > 0 ? setLeft(rest) : onClose()) });
  return (
    <ConfirmDialog title={refused ? "Some updates did not start" : `Update the agents on ${hosts.length} hosts?`} action={refused ? "Try again" : "Update all agents"} busy={update.isPending} onConfirm={() => update.mutate()} onClose={onClose}
      description={refused ? "The other hosts are being updated." : effects}>
      <EntryList label="Hosts to update" entries={left.map(({ host, reason }) => ({ key: host.id, title: host.name, note: reason ?? `Has ${host.agent_version}` }))} />
      {!refused && others.length > 0 && <Text tone="muted">{`Not included: ${others.map((h) => h.name).join(", ")}. These hosts are offline or need the install command.`}</Text>}
    </ConfirmDialog>
  );
}

export function InstallAgent({ host, onClose }: { host: Schema["Host"]; onClose: () => void }) {
  const command = useQuery({ queryKey: ["host", host.id, "install"], queryFn: () => call(api.GET("/hosts/{id}/install-command", at(host))) });
  return (
    <Dialog title="Update or repair the agent" description="Run this on the host. It is safe to run again, and servers keep running." onClose={onClose} wide>
      <QueryView query={command}>{(c) => <InstallCommand install={c} />}</QueryView>
    </Dialog>
  );
}

/** The command, and bundles for a host that cannot reach the control plane. */
export function InstallCommand({ install }: { install: Schema["InstallCommand"] }) {
  const [offline, setOffline] = useState(false);
  return (
    <Stack>
      <CopyText label="Install command" text={install.command} />
      {offline ? (
        <Stack gap="tight">
          <Text tone="muted">Copy one of these files to the host, unpack it and run install.sh.</Text>
          <EntryList label="Installer files" entries={install.bundles.map((b) => ({
            key: b.file, title: b.arch === "amd64" ? "Intel and AMD (x86-64)" : "ARM64", note: <Text mono size="small">{`SHA-256 ${b.sha256}`}</Text>,
            end: <LinkButton small download icon="download" to={`/api/v1/install/${b.file}`}>Download</LinkButton>,
          }))} />
        </Stack>
      ) : <Button kind="quiet" onClick={() => setOffline(true)}>The host cannot reach the control plane</Button>}
    </Stack>
  );
}
