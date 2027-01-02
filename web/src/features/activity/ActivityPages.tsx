import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useParams } from "react-router";
import { api, call, isDone, messageOf, queries, useAction, type Schema } from "@/api";
import { useMay, useMayOn } from "@/app/session";
import { Button, DataTable, EmptyState, EntryList, LinkButton, Notice, Page, Section, SelectField, Stack, Status, TextLink, Time, Toolbar, type Tone } from "@/components";
import { JobStatus, JobSteps } from "../jobs/JobProgress";
import { QueryView } from "../QueryView";
import { jobNames, jobStates } from "../words";
import { HowToJoin } from "./HowToJoin";

type Job = Schema["Job"];
const parent = { to: "/activity", label: "Activity" };

/** The name of what a job worked on. Removed servers have no name here any more. */
function useSubject() {
  const instances = useQuery(queries.instances());
  const volumes = useQuery({ ...queries.volumes(), enabled: useMay("viewer") });
  const hosts = useQuery(queries.hosts());
  return (job: Job) => !job.instance_id && !job.volume_id ? hosts.data?.find((h) => h.id === job.host_id)?.name ?? "Removed host" : instances.data?.find((i) => i.id === job.instance_id)?.name ?? volumes.data?.find((v) => v.id === job.volume_id)?.label ?? "Removed server";
}

export function ActivityPage() {
  const [state, setState] = useState<Schema["JobState"] | "">("");
  const subject = useSubject();
  const jobs = useInfiniteQuery({
    queryKey: ["jobs", "list", state],
    queryFn: ({ pageParam }) => call(api.GET("/jobs", { params: { query: { state: state || undefined, cursor: pageParam } } })),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
  });
  return (
    <Page title="Activity" description={useMay("viewer") ? "Everything the platform did on your hosts, newest first." : "Everything that was done with your servers, newest first."}>
      <Toolbar label="Filters"><SelectField label="State" value={state} onChange={setState} placeholder="All" options={(Object.keys(jobStates) as (keyof typeof jobStates)[]).map((s) => ({ value: s, label: jobStates[s][1] }))} /></Toolbar>
      <Section flush>
        <QueryView query={jobs}>
          {({ pages }) => (
            <DataTable label="Activity" rows={pages.flatMap((p) => p.items)} rowKey={(j) => j.id} empty={<EmptyState title={state ? "Nothing has this state" : "Nothing has been done yet"} />} columns={[
              { header: "Action", cell: (j) => <TextLink to={`/activity/jobs/${j.id}`}>{jobNames[j.type]}</TextLink> },
              { header: "Server", cell: (j) => j.instance_id ? <TextLink to={`/servers/${j.instance_id}`}>{subject(j)}</TextLink> : subject(j) },
              { header: "State", cell: (j) => <JobStatus job={j} /> },
              { header: "Started by", cell: (j) => j.requested_by },
              { header: "When", cell: (j) => <Time value={j.created_at} /> },
            ]} />
          )}
        </QueryView>
      </Section>
      {jobs.hasNextPage && <Button onClick={() => void jobs.fetchNextPage()} busy={jobs.isFetchingNextPage}>Older activity</Button>}
    </Page>
  );
}

export function JobPage() {
  const { id = "" } = useParams();
  const subject = useSubject();
  return (
    <QueryView query={useQuery(queries.job(id))}>
      {(job) => (
        <Page title={`${jobNames[job.type]} ${subject(job)}`} parent={parent} status={<JobStatus job={job} />} description={<>Started by {job.requested_by}, <Time value={job.created_at} exact /></>}
          actions={<>
            {job.batch_id && <LinkButton to={`/activity/batches/${job.batch_id}`}>All steps of this change</LinkButton>}
            {job.instance_id && <LinkButton to={`/servers/${job.instance_id}`}>Open server</LinkButton>}
          </>}>
          <Section title="Steps"><JobSteps job={job} /></Section>
        </Page>
      )}
    </QueryView>
  );
}

const batchNames: Record<Schema["Batch"]["kind"], string> = { group_restart: "Restart group", proxy_assignment: "Change servers behind", deploy_with_proxy: "Deploy", remove_with_proxy: "Remove", group_backup: "Back up group", group_start: "Start group", group_stop: "Stop group", restore_backup: "Restore a backup to", change_version: "Change the version of", replace_world: "Replace the world of", bedrock_players: "Change access for Bedrock players on", copy_server: "Make a copy named", move_server: "Move" };
const batchStates: Record<Schema["Batch"]["state"], [Tone, string]> = { running: ["busy", "Running"], succeeded: ["good", "Done"], failed: ["bad", "Failed"], canceled: ["idle", "Canceled"] };

export function BatchPage() {
  const { id = "" } = useParams();
  return <QueryView query={useQuery(queries.batch(id))}>{(batch) => <BatchDetail batch={batch} />}</QueryView>;
}

function BatchDetail({ batch }: { batch: Schema["Batch"] }) {
  const mayOn = useMayOn();
  const operator = batch.jobs.every((j) => mayOn("operator", j.instance_id));
  const subject = useSubject();
  const cancel = useAction(() => call(api.POST("/batches/{id}/cancel", { params: { path: { id: batch.id } } })), { changes: [["batch", batch.id]], done: "The rest was canceled" });
  const current = batch.jobs.find((j) => !isDone(j) && j.state !== "waiting") ?? batch.jobs.find((j) => j.state === "failed");
  const [tone, word] = batchStates[batch.state];
  const version = batch.kind === "change_version";
  const carries = batch.kind === "move_server" || batch.kind === "copy_server";
  const jobName = (j: Job) => (version && j.type === "configure_instance" ? "Switch the version of" : carries && j.type === "backup" ? "Pack the files of" : batch.kind === "move_server" && j.type === "deploy" ? "Set up on the new host" : jobNames[j.type]);
  // Stopping a proxy change halfway would leave it unfinished, so only jobs that do not depend on each other offer it.
  const canCancel = operator && ["group_restart", "group_backup", "group_start", "group_stop", "restore_backup", "replace_world", "copy_server"].includes(batch.kind) && batch.state === "running" && batch.jobs.some((j) => j.state === "waiting");
  return (
    <Page title={`${batch.jobs.some((j) => j.type === "restore_files") ? "Restore a part of a backup to" : batchNames[batch.kind]} ${batch.label}`} parent={parent} status={<Status tone={tone}>{word}</Status>} description={<>Started by {batch.requested_by}, <Time value={batch.created_at} exact /></>}
      actions={canCancel && <Button onClick={() => cancel.mutate()} busy={cancel.isPending}>Cancel the rest</Button>}>
      {cancel.error && <Notice tone="bad">{messageOf(cancel.error)}</Notice>}
      {batch.rollback === "running" && <Notice tone="warn" title="A step failed">Everything that already changed is going back to how it was.</Notice>}
      {batch.rollback === "succeeded" && <Notice tone="warn" title="A step failed, so nothing has changed">{version ? `${batch.label} has its files and its version from before.` : batch.kind === "move_server" ? `${batch.label} runs on its old host again.` : "The servers and proxies have their earlier settings again."}</Notice>}
      {batch.rollback === "failed" && <Notice tone="bad" title="A step failed, and not everything could be put back">{version ? `The backup from before is on the Backups tab of ${batch.label}. Restore it before you start the server.` : "Check the servers below. A host that is offline catches up when it returns."}</Notice>}
      {batch.state === "succeeded" && <Notice tone="good" title="Everything is done." />}
      {batch.state === "succeeded" && batch.kind === "deploy_with_proxy" && <HowToJoin batch={batch} />}
      <Section title="In this order">
        <EntryList ordered label="Jobs" entries={batch.jobs.map((j) => ({ key: j.id, title: <TextLink to={`/activity/jobs/${j.id}`}>{`${jobName(j)} ${subject(j)}`}</TextLink>, note: j.requested_by === "system" ? "Puts it back" : undefined, end: <JobStatus job={j} /> }))} />
      </Section>
      {current && <Section title={`${jobName(current)} ${subject(current)}`}><Stack><JobSteps job={current} /></Stack></Section>}
    </Page>
  );
}
