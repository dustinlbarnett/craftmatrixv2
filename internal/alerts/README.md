# Alerts (M12)

Notices when servers and hosts have a problem, and tells phones, browsers and Discord. Owns `alert_settings`, `alerts`, `alert_channels` and `alert_messages`.

## How it works

- **Every 10 seconds** the checks in `checks.go` read the tables of the other modules and say for each host, server and schedule: there is a problem, there is none, or it cannot be told right now. `watch.go` compares that with the open alerts. Nothing depends on an event that could be lost, and a restart of the control plane changes nothing.
- **It cannot be told** while a job works on the server, while its host is offline, and while there are no new measurements. The alert then stays as it is.
- **Patience:** a crash is an alert at once, a server that does not respond after a minute, and a host after 2 minutes without an answer. A server is fine again after 2 good minutes, so a crash loop is one alert.
- **Failures** of backups, their copies and scheduled restarts carry the id of what failed. The next failure is a new alert, and the next success ends it.
- **Together:** the same problem of several servers on one host is one message.
- **Messages** wait in `alert_messages` and are sent in order for each channel. After a failure they are tried again, for up to a day.
- **Lag** is an alert when a Java server runs below the limit in ticks per second on average. A server pauses while nobody is on, and then has no speed. That ends the alert without a message.

There is no alert for the memory of a single server. Java keeps the memory that it once used, so it would always be high.

## Adding a check

Write a function of type `check`, add it to `checks`, and its kind to `categoryOf`, the contract and the database. It has to return a finding for everything that exists, because an alert that no check mentions any more ends without a message.

## Phones and browsers

Push messages follow RFC 8030, 8291 and 8292, in `webpush.go`. The push services of Google, Apple, Mozilla and Microsoft carry them, but cannot read them. Other addresses are refused, because every user can save one and the control plane connects to it. The signing key is made at the first start and stays in the database, because browsers accept messages from that key only.

Webhook addresses and devices are stored encrypted. The errors of `net/http` contain the address, so `post` replaces them before anything is logged.
