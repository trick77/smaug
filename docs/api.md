# Read API

Read-only access to the logs for a script or an agent on another machine.

## Token

Create one on the "API tokens" page (30 days, 90 days or for ever); it is shown once. Send it as a bearer:

```sh
curl -H "Authorization: Bearer $(cat ~/.config/smaug/token)" "https://<host>/api/v1/logs?app=flow"
```

Rotating `BACKEND_ADMIN_TOKEN` ends every session, not these tokens: after a leak revoke them on that page too.

It opens GET on the routes below. Any other route or method answers 403, an unknown, expired or revoked token 401.
Errors are `{"error": "…"}`.

## `GET /api/v1/logs`

Newest line first. Filters combine.

| Parameter | Meaning |
| --- | --- |
| `app` | the name an app gives itself (`service.name`), or a container's exact name, as in `container` |
| `ownapp` | an app as `/stats/apps` names it: finds the lines counted there. `app` also finds the lines another app logged in the container of that name, but not a one-off run's older lines, stored under its full name |
| `level` | this level and above: `debug`, `info`, `warn`, `error`; `all` for every line. **Default `warn`** |
| `limit` | lines per page, 1 to 500. **Default 100** |
| `since` | how far back, `15m` or `24h` (no days); not together with `start` or `end` |
| `start`, `end` | RFC 3339 times. Default: the last hour, up to a day ahead for apps whose clock is fast |
| `host`, `container`, `stream` | exact; `stream` is `stdout`, `stderr` or `journal` (lines of the host's systemd journal; `container` is then the unit, e.g. `docker.service`). `container` is the name without a one-off run's suffix (`-run-<12 hex>`, Compose v1 `_run_<12 hex>`); a one-off run's full name finds that run's lines, stored in `container_run`. Older lines have the full name in `container` and no `container_run` |
| `q` | whole words in the message or any field, in any case; all of them must occur |
| `field` | `name=value`, exact, repeatable: `field=labels.id=7`. Escape it: `curl -G --data-urlencode` |
| `muted` | `hide` leaves out the lines of muted patterns |
| `before` | the next page: the previous answer's `next` |

The hub reads the level of a plain text line where the line names one at its beginning, before its first quote
(`level=warn`, `[Info]`, `ERROR:`). A line without a level (an access log, a stack trace) shows only with `level=all`.

The answer:

- `lines`: `time`, `msg`, `level` (`""` without one), `fields` (`service.name`, `host`, `container`, `labels.*`, …;
  `container_run` only on a one-off run's lines).
- `patterns`: the template of each pattern id in the lines' field `pattern`, `{"<id>": "<template>"}`. All lines of one
  pattern: `field=pattern=<id>`. For a group, a problem others were merged into on the Overview, that also finds the
  lines of the merged ones; with very many of them, or a long search, the oldest are left out.
- `next`: null on the last page. Else ask again with it as `before` and the answer's `start` and `end`: with `since` or
  no range, the range would have moved on.
- `start`, `end`, `level`, `limit`: what was applied, defaults filled in.
- `truncated`: lines are missing, more than 1000 share the page's oldest timestamp.

A page never ends inside a timestamp, so it can be longer than `limit`.

## `GET /api/v1/logs/facets`

What to filter by: `apps`, `hosts` and `containers` that logged in the range. `apps` are named as `/stats/apps` names
them, containers without the common log format and journal units too: filter by them with `ownapp`. It is null when a
long range takes too long to scan. Takes `since`, `start` and `end` as above.

## `GET /api/v1/patterns`

Lines of the same kind counted as one: a pattern is an app, a level and a message with its variables masked as `<*>`.
New ones first, then the most frequent.

| Parameter | Meaning |
| --- | --- |
| `app` | exact, the app a pattern belongs to: an app's own name, or for lines without one the container's name without a one-off run's suffix, as `container` in `/logs` |
| `level` | as above. A pattern without a level shows at every `level`, unlike a line in `/logs` |
| `since`, `start`, `end` | as above, but the range ends now, not a day ahead |
| `show` | `all`; `new`: first seen in the range and not muted; `muted`: every muted one, whatever its level, also without lines in the range. **Default `all`** |

The answer:

- `patterns`, at most 300:
  - `id`, `app`, `level` (`""` without one), `template`, `raw` (not in the common log format), `muted`.
  - `count`: its lines in the range. `hits`: the same in 24 equal steps from `start`, oldest first.
  - `firstSeen`: when its first line reached the hub; `new`: that was in the range.
  - `lastSeen`: the time of its newest line in the range, null without one.
- `truncated`: more than 300 matched.
- `start`, `end`, `level`: what was applied. `step`: how long one of `hits` is, `1h0m0s`.

A muted pattern is a problem ignored on the Overview; an API token cannot do that. A pattern merged into a group is still
listed on its own, with its own lines, but `muted` is its group's: `show=muted` lists it when the group is muted.

## Counts

The three routes below count lines per step of a range. They take `since`, `start` and `end` as above, but a range
without an `end` goes on to now, not a day ahead, and one over 100 years is refused. The answer says what was counted:

- `start`, `end`: the range.
- `stepSeconds`: a step's length, a round one. The first step begins at `start`, the last may reach beyond `end`.
- `buckets`: one entry per step, ascending, 0 where nothing was logged.

A plain text line counts under the level it names before its first quote, as in `/logs`. One without a level counts as a
line, never as a warning or an error.

### `GET /api/v1/logs/histogram`

The lines of a search over time. Takes the parameters of `/logs` without `limit` and `before`; **`level` is `warn` by
default** here too. A group's id in `field` finds the merged patterns' lines as well. Each of the at most 60 `buckets` has
its `time` and the lines per level: `error`, `warn`, `info`, `debug`, and `none` for those without one.

### `GET /api/v1/stats/apps`

Every app that logged in the range, most errors first, in at most 30 steps.

- `previous`: the store covers the whole period of the same length right before `start`: it holds a line, of any app,
  older than that period. False: there is nothing to compare with, even if a part of the period has lines.
- `apps`: `app` (named as in `/patterns`), `hosts`, `lines`, `errors`, `warns`, and
  - `raw`: none of its lines has a level, so `errors` and `warns` say nothing.
  - `prevErrors`: its errors in the previous period, 0 when `previous` is false.
  - `lastError`: the time of its newest error in the range, null without one.
  - `buckets`: `time`, `errors`, `warns`, `lines`.

### `GET /api/v1/stats/messages`

The patterns of level warn and error with the most lines in the range, in at most 30 steps: those of `/patterns`, without
the muted ones. A group is one message, with the lines of the patterns merged into it. Lines stored before the hub gave
each one a pattern have none and are not counted.

| Parameter | Meaning |
| --- | --- |
| `app` | exact, the app a pattern belongs to, as in `/patterns`. Default: all |
| `limit` | patterns, 1 to 100. **Default 10** |

- `previous`: as in `/stats/apps`, but the older line must have a pattern.
- `messages`: `id`, `pattern` (its template), `level` (`warn` or `error`), `app`, `count`, `lastSeen`, and
  - `new`: no line in the previous period. Never true when `previous` is false. In `/patterns` it means something else:
    first seen in the range.
  - `firstSeen`: the time of its first line in the range; null when it has lines in the previous period too.
  - `buckets`: only the count of each step.
- `muted`: how many patterns of level warn and error with lines in the range, of `app` if given, are left out for being
  muted.

## `GET /api/v1/hosts`, `GET /api/v1/version`

The hosts with their containers and whether their agents still report; the hub's version. A host's `state` is `ok`,
`stale` (its agent stopped reporting) or `never` (it has not reported yet); `intermittent` true means the host is not
always on, so `stale` is expected of it.
