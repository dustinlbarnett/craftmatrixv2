import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, call, messageOf, queries, useAction, type Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, ConfirmDialog, LinkButton, Loading, Notice, Stack, Text } from "@/components";

const page = "https://www.microsoft.com/link";

/** The account that shows a Bedrock server to its friends, and how to sign in with it. */
export function FriendAccount({ instance: i }: { instance: Schema["Instance"] }) {
  const admin = useMay("admin");
  if (!admin) return <Text>Friends on consoles find it as the game of a friend. An Admin can tell you which account to add.</Text>;
  return <Account id={i.id} name={i.name} />;
}

function Account({ id, name }: { id: string; name: string }) {
  const account = useQuery(queries.friendAccount(id));
  const [asking, setAsking] = useState(false);
  const renew = useAction((forget: boolean) => call(api.POST("/instances/{id}/friend-account", { params: { path: { id } }, body: { forget } })), {
    quiet: true, changes: [["instance", id, "friend-account"]], onSuccess: () => setAsking(false),
  });
  if (account.isPending) return <Loading label="Asking the host about the account for consoles" />;
  if (account.error) return <Notice tone="bad">{messageOf(account.error)}</Notice>;
  const a = account.data;
  const again = <Button small onClick={() => renew.mutate(false)} busy={renew.isPending}>Get a new code</Button>;
  const failed = renew.error && !asking && <Notice tone="bad">{messageOf(renew.error)}</Notice>;
  switch (a.state) {
    case "off":
      return null; // the setting waits for a restart, which the page says elsewhere
    case "stopped":
      return <Text tone="muted" size="small">Friends on consoles find the server once it runs.</Text>;
    case "failed":
      return <Notice tone="bad" title="Friends on consoles cannot find this server">{`${a.message ?? "It did not work"}. The host tries again every minute.`}</Notice>;
    case "code":
      return (
        <Notice tone="warn" title="Sign in, so that friends on consoles can find this server" actions={<LinkButton small kind="primary" to={page}>Open microsoft.com/link</LinkButton>}>
          <Stack gap="tight">
            <Text>Enter this code there, and sign in with a spare Microsoft account:</Text>
            <Text mono strong>{a.code}</Text>
          </Stack>
        </Notice>
      );
    case "signed_in":
      return (
        <>
          <Notice tone="good" title={`Friends on consoles find this server through ${a.account ?? "its account"}`} actions={<Button small onClick={() => setAsking(true)}>Use another account</Button>}>
            {`They add ${a.account ?? "it"} as a friend on Xbox Live. Then the server is in their list of friends in the game.`}
          </Notice>
          {a.problem === "hidden" && <Notice tone="warn" title="The account hides that it is online" actions={<LinkButton small to="https://www.xbox.com/user/settings/privacy-and-safety">Open its privacy settings</LinkButton>}>Friends do not see the server until you sign in there with this account and let them see when it is online.</Notice>}
          {asking && (
            <ConfirmDialog title="Use another account?" action="Sign out" onConfirm={() => renew.mutate(true)} onClose={() => setAsking(false)} busy={renew.isPending} error={renew.error && messageOf(renew.error)}
              description={`This signs ${a.account ?? "the account"} out on the host, and you get a code for the next one. ${name} keeps running. Your friends have to add the new account.`} />
          )}
        </>
      );
    case "ended":
      return (
        <Stack gap="tight">
          {a.problem === "age_check"
            ? <Notice tone="bad" title="Microsoft wants to check the age of the account" actions={again}>Sign in with it on xbox.com and finish the check there. Then get a new code.</Notice>
            : <Notice tone="warn" title="Friends on consoles cannot find this server" actions={again}>Nobody has signed in within 15 minutes, or the host could not reach Microsoft.</Notice>}
          {failed}
        </Stack>
      );
    default:
      return <Notice title="Preparing to show the server to friends on consoles">A code to sign in with appears here within a few minutes. The first time, the host downloads MCXboxBroadcast.</Notice>;
  }
}
