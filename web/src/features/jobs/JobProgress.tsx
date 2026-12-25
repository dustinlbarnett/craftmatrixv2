import { useQuery } from "@tanstack/react-query";
import { isDone, queries, type Schema } from "@/api";
import { ConsoleView, EntryList, LinkButton, Notice, Progress, Section, Stack, Status, StepList, Text, TextLink, Time } from "@/components";
import { jobNames, jobStates, stepName } from "../words";

export function JobStatus({ job }: { job: Schema["Job"] }) {
  const [tone, word] = jobStates[job.state];
  return <Status tone={tone}>{word}</Status>;
}

/** Follows one job live, step by step. */
export function JobSteps({ job }: { job: Schema["Job"] }) {
  return (
    <Stack>
      {!isDone(job) && <Progress label="Progress" value={job.progress} />}
      {job.state === "disconnected" && <Notice tone="warn" title="The connection to the host was lost">The agent carries on, and the result appears here when it is back.</Notice>}
      <StepList label="Steps" steps={job.steps.map((s, i) => ({ key: `${s.name}-${i}`, label: stepName(s.name), state: s.state, note: s.message }))} />
      {job.error && <JobError error={job.error} />}
    </Stack>
  );
}

function JobError({ error }: { error: NonNullable<Schema["Job"]["error"]> }) {
  return (
    <Stack gap="tight">
      <Notice tone="bad" title="This did not work">{error.message}</Notice>
      {error.log_tail.length > 0 && <ConsoleView label="Last log lines" lines={error.log_tail.map((text, i) => ({ key: String(i), text, tone: /ERROR|FATAL/.test(text) ? "bad" : "normal" }))} />}
    </Stack>
  );
}

/** The job that works on an instance now. */
export function ActiveJob({ id }: { id: string }) {
  const job = useQuery(queries.job(id));
  if (!job.data) return null;
  return (
    <Section title={jobNames[job.data.type]} actions={<JobStatus job={job.data} />} description={<>Started by {job.data.requested_by} <Time value={job.data.created_at} /></>}>
      <Stack>
        <JobSteps job={job.data} />
        {job.data.batch_id && <TextLink to={`/activity/batches/${job.data.batch_id}`}>This is part of a larger change</TextLink>}
      </Stack>
    </Section>
  );
}

/** What was done with an instance lately. */
export function RecentJobs({ instanceId }: { instanceId: string }) {
  const jobs = useQuery(queries.recentJobs(instanceId));
  if (!jobs.data) return null;
  if (jobs.data.length === 0) return <Text tone="muted">Nothing has been done here yet.</Text>;
  return (
    <EntryList label="Recent activity" entries={jobs.data.map((job) => ({
      key: job.id,
      title: <TextLink to={`/activity/jobs/${job.id}`}>{jobNames[job.type]}</TextLink>,
      note: <>{job.requested_by}, <Time value={job.created_at} /></>,
      end: <JobStatus job={job} />,
    }))} />
  );
}

/** Tells that the newest job failed, because its steps are gone from the page by then. */
export function LastFailure({ instanceId }: { instanceId: string }) {
  const last = useQuery(queries.recentJobs(instanceId)).data?.[0];
  if (last?.state !== "failed") return null;
  return <Notice tone="bad" title={`${jobNames[last.type]} failed`} actions={<LinkButton small to={`/activity/jobs/${last.id}`}>See what happened</LinkButton>}>{last.error?.message}</Notice>;
}
