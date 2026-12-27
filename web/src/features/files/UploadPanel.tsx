import { useQueryClient } from "@tanstack/react-query";
import { Button, EntryList, Notice, Progress, Section, Stack, Text } from "@/components";
import { bytes, count } from "@/lib/format";
import { useServer } from "../servers/ServerPage";
import { cancelUploads, retryUploads, useUploads } from "./uploads";

/** What is being uploaded to this server, and what did not work. */
export function UploadPanel() {
  const server = useServer();
  const client = useQueryClient();
  const { items, sent, active, problem } = useUploads(server.id);
  if (items.length === 0) return null;
  const done = items.filter((i) => i.state === "done");
  const failed = items.filter((i) => i.state === "failed");
  const now = items.find((i) => i.state === "sending");
  const size = (list: typeof items) => list.reduce((n, i) => n + i.file.size, 0);
  const total = size(items);
  const sentAll = Math.min(total, size(done) + size(failed) + (now ? sent : 0));
  const close = <Button small onClick={() => cancelUploads(server.id)}>{active || problem ? "Cancel" : "Close"}</Button>;
  const again = <Button small icon="restart" onClick={() => retryUploads(client, server.id)}>Try again</Button>;

  if (!active && !problem && failed.length === 0) return <Notice tone="good" title={`Uploaded ${count(done.length, "file")}`} actions={close} />;
  return (
    <Section title={active ? "Uploading" : "The upload is not complete"} description={active ? "You can use the rest of the console meanwhile. Closing it stops the upload." : undefined}
      actions={<>{!active && again}{close}</>}>
      <Stack>
        {(active || problem) && <Progress label={`${count(done.length, "file")} of ${items.length} uploaded`} value={total ? (sentAll / total) * 100 : (done.length / items.length) * 100} />}
        {now && <Text tone="muted" size="small">{now.path}, {bytes(sent)} of {bytes(now.file.size)}</Text>}
        {problem && <Notice tone="bad" title="The upload stopped">{problem}</Notice>}
        {failed.length > 0 && <EntryList label="Files that were not uploaded" entries={failed.slice(0, 20).map((f) => ({ key: f.path, title: <Text mono>{f.path}</Text>, note: f.error }))} />}
        {failed.length > 20 && <Text tone="muted">and {count(failed.length - 20, "more file")}</Text>}
      </Stack>
    </Section>
  );
}
