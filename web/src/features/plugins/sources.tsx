import { useState } from "react";
import { api, call, messageOf, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, Dialog, Form, FormActions, Notice, Text, TextField, TextLink } from "@/components";

export const sourceNames: Record<Schema["PluginOrigin"], string> = { hangar: "Hangar", modrinth: "Modrinth", curseforge: "CurseForge", manual: "Uploaded", geysermc: "GeyserMC", craftmatrix: "Part of CraftMatrix" };

type KeyProps = { rejected?: boolean; onSaved?: () => void; onClose: () => void };

/** Asks for the CurseForge key, which is the same for all servers. */
export function KeyDialog(props: KeyProps) {
  if (useMay("admin")) return <AskKey {...props} />;
  return (
    <Dialog title="CurseForge needs an API key" onClose={props.onClose} description="Only an admin of all servers can add one. Without it, you can download files on CurseForge and upload them here.">
      <FormActions><Button onClick={props.onClose}>Close</Button></FormActions>
    </Dialog>
  );
}

/** The key is only saved when CurseForge accepts it. */
function AskKey({ rejected, onSaved, onClose }: KeyProps) {
  const [key, setKey] = useState("");
  const save = useAction(() => call(api.PUT("/plugin-sources/{source}", { params: { path: { source: "curseforge" } }, body: { enabled: true, api_key: key.trim() } })), {
    quiet: true, changes: [["plugin-sources"], ["plugin-search"], ["plugin-versions"], ["modpacks"], ["worlds"], ["addons"]], done: "CurseForge accepted the key", onSuccess: () => { onSaved?.(); onClose(); },
  });
  return (
    <Dialog title="Search CurseForge with an API key" onClose={onClose}
      description={<>{rejected && "CurseForge refused the saved key. It may have been replaced, or not be allowed to search. "}This is optional. Without a key, you can download files on CurseForge and upload them here. CurseForge reviews each request for a key, so it can take a while. <TextLink to="https://support.curseforge.com/support/solutions/articles/9000208346-about-the-curseforge-api-and-how-to-apply-for-a-key">Apply for a key</TextLink>.</>}>
      <Form onSubmit={() => save.mutate()}>
        <TextField label="API key" type="password" value={key} onChange={setKey} required autoFocus
          hint={`It usually starts with $2a$10$ and has 60 characters${key.trim() ? `. This has ${key.trim().length}` : ""}`} />
        <Text tone="muted" size="small">The key is tried first, then stored encrypted. It is never shown again.</Text>
        {save.error && <Notice tone="bad">{messageOf(save.error)}</Notice>}
        <FormActions><Button onClick={onClose}>Cancel</Button><Button submit kind="primary" busy={save.isPending}>Check and save</Button></FormActions>
      </Form>
    </Dialog>
  );
}
