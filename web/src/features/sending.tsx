import { useLocation } from "react-router";
import { messageOf } from "@/api";
import { Button, Notice, Progress, Row, Stack, Text } from "@/components";
import { bytes } from "@/lib/format";
import { forgetTransfer, startTransfer, transferAt, transferNews, updateTransfer, useTransfer } from "@/lib/transfers";

type Options = { onProgress: (sent: number) => void; signal: AbortSignal };

/** Sends a file, and shows how far it is at this place. `ready` is what to say on other pages if the person has to come back for the rest. */
export async function sendFile<T>(place: string, file: File, page: string, run: (options: Options) => Promise<T>, ready?: string): Promise<T> {
  const stop = new AbortController();
  transferAt(place)?.stop();
  startTransfer(place, { name: file.name, size: file.size, sent: 0, state: "sending", error: null, page, stop: () => { stop.abort(); forgetTransfer(place); } });
  try {
    const out = await run({ signal: stop.signal, onProgress: (sent) => { if (!stop.signal.aborted) updateTransfer(place, { sent }); } });
    if (!stop.signal.aborted) forgetTransfer(place);
    if (ready) transferNews({ tone: "good", text: ready, page, link: "Go on" });
    return out;
  } catch (error) {
    if (!stop.signal.aborted) {
      const why = messageOf(error) ?? "Something went wrong.";
      updateTransfer(place, { state: "failed", error: why });
      transferNews({ tone: "bad", text: `${file.name} was not added. ${why}`, page, link: "Open the page" });
    }
    throw error;
  }
}

/** Sends files from one place of this page. */
export function useSending(place: string) {
  const { pathname, search } = useLocation();
  const now = useTransfer(place);
  return {
    busy: now?.state === "sending",
    send: <T,>(file: File, run: (options: Options) => Promise<T>, ready?: string) => sendFile(place, file, pathname + search, run, ready),
    forget: () => { if (now?.state === "failed") now.stop(); },
    notice: now && (now.state === "failed"
      ? <Notice tone="bad" title={`${now.name} was not added`} actions={<Button small onClick={now.stop}>OK</Button>}>{now.error}</Notice>
      : (
        <Stack gap="tight">
          <Progress label={now.sent < now.size ? `${now.name}, ${bytes(now.sent)} of ${bytes(now.size)}` : `Checking ${now.name}`} value={now.size ? (now.sent / now.size) * 100 : 100} />
          <Row spread><Text tone="muted" size="small">You can use the rest of the console meanwhile. Closing it stops the upload.</Text><Button small label={`Cancel the upload of ${now.name}`} onClick={now.stop}>Cancel</Button></Row>
        </Stack>
      )),
  };
}
