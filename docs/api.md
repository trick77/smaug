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
| `app` | the name an app gives itself (`service.name`), or a container's exact name |
| `level` | this level and above: `debug`, `info`, `warn`, `error`; `all` for every line. **Default `warn`** |
| `limit` | lines per page, 1 to 500. **Default 100** |
| `since` | how far back, `15m` or `24h` (no days); not together with `start` or `end` |
| `start`, `end` | RFC 3339 times. Default: the last hour, up to a day ahead for apps whose clock is fast |
| `host`, `container`, `stream` | exact; `stream` is `stdout` or `stderr` |
| `q` | whole words in the message or any field, in any case; all of them must occur |
| `field` | `name=value`, exact, repeatable: `field=labels.id=7`. Escape it: `curl -G --data-urlencode` |
| `before` | the next page: the previous answer's `next` |

A line without a level (a plain text log: Postgres, Traefik) shows only with `level=all`.

The answer:

- `lines`: `time`, `msg`, `level` (`""` without one), `fields` (`service.name`, `host`, `container`, `labels.*`, …).
- `next`: null on the last page. Else ask again with it as `before` and the answer's `start` and `end`: with `since` or
  no range, the range would have moved on.
- `start`, `end`, `level`, `limit`: what was applied, defaults filled in.
- `truncated`: lines are missing, more than 1000 share the page's oldest timestamp.

A page never ends inside a timestamp, so it can be longer than `limit`.

## `GET /api/v1/logs/facets`

What to filter by: `apps`, `hosts` and `containers` that logged in the range; `apps` is null when a long range takes too
long to scan. Takes `since`, `start` and `end` as above.

## `GET /api/v1/hosts`, `GET /api/v1/version`

The hosts with their containers and whether their agents still report; the hub's version.
