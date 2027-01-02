import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, messageOf, queries, useAction } from "@/api";
import { Button, CheckboxField, Dialog, Form, FormActions, Notice, Row, Section, Stack, Status, Text, TextLink } from "@/components";
import { RestartButton } from "../packs/parts";
import { QueryView } from "../QueryView";
import { whoIsOn } from "./ServerActions";
import { useServer } from "./ServerPage";

/** Lets only operators of the game change the worlds of a Paper server. */
export function Protection() {
  const server = useServer();
  const [open, setOpen] = useState(false);
  const query = useQuery(queries.protection(server.id));
  return (
    <Section title="Protect this server" description="Only operators can change the world. Everyone else can walk around and use doors, buttons and portals. This is made for lobbies.">
      <QueryView query={query}>
        {({ supported, protected: now, after_restart: next }) => !supported && !next
          ? <Text tone="muted">{now ? "The protection ends with the next restart." : "This needs a server with Paper for Minecraft 1.20 or newer."}</Text>
          : (
            <Stack>
              {now !== next && (
                <Notice title={next ? "The server is protected after the next restart" : "The protection ends with the next restart"} actions={<RestartButton />}>
                  {next ? "Until then, everyone can change the world." : "Until then, only operators can change the world."}
                </Notice>
              )}
              <Row spread>
                {now ? <Status tone="good">Protected</Status> : <Text tone="muted">Everyone can change the world.</Text>}
                <Button onClick={() => setOpen(true)} disabled={server.active_job_id !== null}>{next ? "End protection" : "Protect server"}</Button>
              </Row>
              {next && <Text tone="muted" size="small">To build, make yourself an operator on the <TextLink to={`/servers/${server.id}/players`}>Players</TextLink> tab.</Text>}
              {open && <Change on={!next} onClose={() => setOpen(false)} />}
            </Stack>
          )}
      </QueryView>
    </Section>
  );
}

function Change({ on, onClose }: { on: boolean; onClose: () => void }) {
  const server = useServer();
  const stopped = server.state === "stopped";
  const [now, setNow] = useState(!stopped);
  const save = useAction(() => call(api.PUT("/instances/{id}/protection", { params: { path: { id: server.id } }, body: { protected: on, restart: now && !stopped } })), {
    quiet: true, changes: [["instance", server.id], ["instances"]], onSuccess: onClose,
  });
  return (
    <Dialog title={on ? `Protect ${server.name}?` : `End the protection of ${server.name}?`} onClose={onClose}
      description={on ? "This installs a small plugin that is part of CraftMatrix. It covers every world of the server, including the Nether and the End." : "This removes the plugin for it. Everyone can then change the world again."}>
      <Form onSubmit={() => save.mutate()}>
        {on && <Notice>Players cannot break or place blocks, open chests, or hurt animals. Explosions, fire and mobs leave the world as it is, too.</Notice>}
        {!stopped && <CheckboxField label={`Restart ${server.name} now`} checked={now} onChange={setNow} hint={`${whoIsOn(server, "restarts")} Otherwise the change waits for the next restart.`} />}
        {save.error && <Notice tone="bad">{messageOf(save.error)}</Notice>}
        <FormActions><Button onClick={onClose}>Cancel</Button><Button submit kind={on ? "primary" : "danger"} busy={save.isPending}>{on ? "Protect" : "End protection"}</Button></FormActions>
      </Form>
    </Dialog>
  );
}
