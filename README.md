# Smaug

Collects the logs of self-hosted apps, makes them searchable, and tells you what is broken.

An agent on each host follows every container and the system journal and sends the lines to one hub. The hub recognises
which lines say the same thing, so a thousand errors become one problem to decide on: known, done, or not worth hearing
about again. The reverse proxy's log belongs in there too. Certificate errors stand only in it, and its access lines
show why a request never reached the app behind it.

![The overview: key figures, the new problems by app with buttons to call each one known, done or ignored, and the apps by errors](docs/img/overview.png)

- **Problems, not lines.** Messages that differ only in a number, an id or an address are one problem. A new one waits
  for your decision, a known one goes on without bothering you, one called done comes back if it is logged again.
  Similar problems can be merged into a group.
- **Containers and the journal.** The agent reads each container's log live through the Docker socket, short-lived
  containers included, and the host's systemd journal at warning and above.
- **Search.** Whole words over a time range, narrowed by app, host, container, level, stream or any field. Structured
  lines ([ECS Logging](https://www.elastic.co/docs/reference/ecs/logging/intro)) keep their fields, any other line is
  stored as it is.
- **Notifications.** A new error, one that is back after it was called done, and a host that fell silent, with a daily
  reminder of what goes on. Never a log line in a message.
- **Secrets stay on the host.** The agent masks passwords, tokens and keys it recognises before a line leaves.
- **An API to read it all.** For scripts and coding agents, see [docs/api.md](docs/api.md).
- **Small.** One hub container with its state in SQLite, and
  [VictoriaLogs](https://github.com/VictoriaMetrics/VictoriaLogs) for the lines. Sign-in by OIDC or an admin token.

![A search over 24 hours: lines per level over time, the matching lines, and one opened with all its fields](docs/img/logs.png)

![The statistics: lines over time by level, the share of errors and warnings, and how long lines take to the hub](docs/img/statistics.png)

The screenshots show invented hosts and apps (`make demo`).

To run it, start from [compose.yaml](compose.yaml) and [.env.example](.env.example) for the hub and
[deploy/agent](deploy/agent) for each host.

## Development

```sh
make dev     # hub and UI with hot reload on http://localhost:5173
make demo    # a hub with a month of invented logs on http://127.0.0.1:8143
make check   # the full gate
```

All three need Go and Node.js, the first two Docker as well.
