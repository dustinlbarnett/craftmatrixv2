# Logs and monitoring, control plane side (M10)

Reading, searching, following and downloading the logs on the hosts, how long they are kept, performance history, and who played on a server. Owns `log_sets`, `metric_samples`, `retention_settings`, `player_visits` and `player_history_reads`.

## Interface

| For other modules | Use |
| --- | --- |
| `Service.HostOnline`, `Service.HostRemoved` | Hooks for `hosts.OnOnline` and `hosts.OnRemove` |
| `metric_samples` | The latest row of a host or instance is its current use. M2 and M3 read it for `usage` |
| `logstore` | Log files on disk. The agent uses it for all of its logs, and the control plane for its own |

## How it works

- **Every minute** each online host is asked for new samples and for its list of logs. It also gets `log_days` if it has not confirmed the current number.
- **History:** the last stored minute is read and written again, because it may not have been complete. After an outage of up to 24 hours, the missing time is filled in.
- **Partitions** are created two days ahead, and dropped once their whole day is older than `metric_days`. PostgreSQL also locks `hosts` and `instances` for that, so `alter` gives up after 300 ms and tries again instead of risking a deadlock with other modules.
- **Player history** (`players.go`) comes from the log lines of the game about who logged in and who is gone. Each minute the new lines are searched, up to the newest one and not up to the current time, because lines can arrive late. The first read covers the whole log, one day at a time. `player_history_reads` notes how far it got. If a server stops, crashes or starts again, or lines were lost, everybody's visit ends. A server that was killed while nobody looked ended before the longest silence ahead of its next start. The history is deleted with its server.
- **Log lines** are never stored here. They are read from the host when somebody asks. A host that is offline answers `host_offline`.
- **Live logs** stay open while the agent restarts, and continue after the last line. They end when the session ends or loses its role.
- **The control plane's own log** is in `logs` in the data directory, under the nil UUID. The setup token is left out of it.

## Log files

`logstore` writes one folder for each log set and day. New lines go to a plain file of about 1 MB, which is then compressed. Every line gets a later time than the one before, so a time is enough to continue reading. A day is deleted when it ended more than `log_days` ago.

Under 2 GB of free disk nothing is written, and a gap begins. Writing starts again at 5 % more than that.
