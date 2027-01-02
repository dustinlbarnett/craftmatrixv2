# Jobs (M2)

The job runner: sends operations to agents and follows them to a result. Also runs batches and serves `/events`. Owns `jobs`, `job_steps` and `job_batches`.

## Interface

```go
runner.Register("restart", jobs.Action{
    Prepare: ..., // optional. Long work before the request, shown as the first step
    Request: ..., // builds the agent's request just before it is sent. May read secrets
    Done:    ..., // stores the effects of the outcome, once, in the same transaction
})
job, err := runner.Start(ctx, tx, jobs.NewJob{Type: "restart", HostID: h, InstanceID: i}, jobs.ByUser(q))
batch, err := runner.StartBatch(ctx, tx, jobs.NewBatch{Kind: jobs.GroupRestart, ...}, by)
```

`Start` and `StartBatch` join the caller's transaction, and nothing runs before its commit. They return `instance_busy` or `host_offline` as errors for the API. `Done` runs for every outcome, also `skipped`, `canceled` and jobs that never reached the host. `NewJob.Params` is visible in the database and must not hold secrets.

`Config.River` lets other modules add workers and periodic jobs to the same queue.

## How it works

| Situation | What happens |
| --- | --- |
| Any start or retry | The agent is asked for the job first. It gets the request only if it does not know the job |
| Connection lost | `disconnected`. The runner keeps asking until the host returns |
| Host unreachable before a job was sent | `failed` with `host_offline` after 30 seconds |
| Agent forgot a job it had started | `failed` with `agent_restarted`, and never sent again |
| Control plane restarted | Open jobs continue at the next start |
| Job fails in a batch | The rest is `skipped`. A `group_backup`, `group_start` or `group_stop` goes on |
| Server is stopped while it waits in a `group_restart` or `group_stop`, or started while it waits in a `group_start` | Its job is `skipped`, and the others go on |
| `proxy_assignment` fails | The jobs from `RegisterRollback` run in order. One failure does not stop the others, and each waits for its host and instance |
| `change_version` fails | The same, so the files and the version from before return |

Neither can be canceled. Half of the servers would keep the wrong proxy, or a server would have the files of one version and the software of another.
