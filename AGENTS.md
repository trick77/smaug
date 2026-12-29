# Smaug

Collects the app logs of self-hosted services (netra, ipverse-core, trakk, flow, …), makes them searchable, later analyses them. A reverse proxy's log too, access lines included: certificate (ACME) errors stand only there, and access lines show why a request never reached the container behind it (no router, 502/504, auth redirect).

## Components

- `backend/cmd/smaug`: the hub binary, kept thin (excluded from coverage).
- `backend/cmd/smaug-agent`: one per host, reads the Docker socket and the host's systemd journal; own image `smaug-agent`, which carries `journalctl`.
- `ui/`: React + Vite, built into `backend/web/dist` and embedded in the binary.
- VictoriaLogs (container) holds the log lines, SQLite `app.db` the hub's own state.

## State

- Agents follow every container live and ship lines in batches, the hub stores them in VictoriaLogs. The Logs page searches a time range by app, host, container, level, stream, exact fields and whole words; no live tail, refresh by hand.
- Each line gets a pattern at ingest. The UI says "pattern" only as the field's name on the Logs page: to the user it is a problem, new, known, done or ignored (`muted_at`, "muted" in the API).
- Similar problems of one app and level can be merged into a group: a rule with `<*>` for the words the owner picked, itself a problem that is decided on like any other. Later lines that match get the group's pattern id. The Overview lists all groups.
- The "Overview" is the start page: key figures, the new problems to decide on, the apps by errors.
- Notifications (`internal/alert`, `BACKEND_NOTIFY_URLS`, `smaug notify-test`): new problems of level error, done ones that are back, a daily reminder of those that go on, hosts silent for 10 minutes and back, unless marked not always on.
- The "Statistics" page: how much is logged (by level, app, host, hour) and how Smaug itself is doing. Volume comes from the log store, as far back as that holds lines; delay, rate, pipeline and the storage curve from the hub's own 10-minute samples, kept 90 days, beginning with the install.
- The "Settings" page: API tokens; notification channels by type, never their URL, with a test message.
- Read API for scripts and agents: `docs/api.md`, opened by API tokens (`api_…`, made under Settings).
- Common log format: ECS Logging as `kit/logging`'s `ECS` writes it (kit's `ecs.go` holds the field names), app fields under `labels`; other containers' lines stay raw, of them the hub reads only the level.
- ipverse-core runs as `docker compose run --rm`: such a container's logs are gone when it ends, so the agent must follow containers live, never collect afterwards; hence also one read on `die`. Under ~20 ms of life it is lost: Docker answers 409 while removing it.
- The agent also follows the host's system journal (not `user-*.journal`) and ships its entries at warning and above: each unit is an app (`docker.service`, `kernel`, `sudo`), stream `journal`. Off while the journal is not mounted (`deploy/agent/compose.journal.yaml`).

## Rules

- Commit subjects + PR titles: Go style `area: what` (`hub: …`, `agent: …`, `ui: …`, `repo: …`), gated by ship.
- Fresh clone: `make hooks` before the first push (no Makefile: `go run github.com/trick77/ship@master hooks`; check, conform and init install it too); without the pre-push hook a push skips the gate.
- Env vars: `BACKEND_*` (hub), `AGENT_*` (agent), never the project name. DB file and cookies carry no product name either.
- Container label `smaug.exclude=true` takes a container out of collection: the owner's choice per container, not meant for a proxy.
- No README, no LICENSE on purpose.
- UI name is "Smaug" (capital S) wherever it is visible; repo, module and image stay lowercase.
- `docs/schema.md` = `TestSchemaDoc` golden (in `backend/`: `SCHEMADOC_UPDATE=1 go test ./... -run TestSchemaDoc`); regen after a migration or model.go change. model.go holds only row types, each with its `Table:` line.
- Agent binary imports only `internal/agent/...`, `internal/agentwire` and `internal/linelevel` of this module (shared go.mod: the compiler would link SQLite in silently); gated by `scripts/agent-imports.sh`.
- Agent's image stages touched → `make agent-image-check`. Not in the gate: an image build per push costs minutes.
- `ui/icons/*.svg` touched → `scripts/gen-icons.sh` (needs rsvg-convert, ImageMagick), commit the rasters in `ui/public/` with it. Not in the gate: a byte compare does not hold across rsvg versions.
- Journal fixtures come from real systemd (`scripts/journal-fixtures.sh`), never from a Go writer: it would mirror the reader's mistakes.
- `make bench` measures the log path, per stage and end to end (`lines/s`). An optimisation leaves `testdata/*.golden` untouched; `GOLDEN_UPDATE=1` only for a deliberate behaviour change.

## Why it is this way

- VictoriaLogs over ClickHouse (docs want 32 GB RAM, under 16 GB needs tuning), Loki (no full-text index, AGPL) and SQLite FTS (painful at volume): one container, every field indexed, plain HTTP. Price: LogsQL instead of SQL, no joins, append-only. So only `internal/logdb` speaks to it, and anything mutable (hosts, later patterns, findings, mutes) goes to SQLite.
- VictoriaLogs has no authentication: internal network only, never `ports:` beyond loopback. Its default retention is 7 days, so compose always sets it.
- VictoriaLogs answers 200 yet drops records older than the retention, >2 days ahead, with >1000 fields or a line >256 KiB; a field name >128 bytes garbles one. So `ingest`/`logdb` cap the last three: such an ECS line is stored raw.
- A log page never ends inside a timestamp, the next is strictly older: equal ones are common (pieces of a >16 KiB line), an offset would shift as lines arrive. Lines delivered late with older timestamps may show only after a refresh.
- VictoriaLogs v1.56: `limit=N` gives the N newest by `_time` even if inserted out of order (measured, 60,000 lines), in no promised order: the hub sorts.
- Stats queries have no response header timeout: the store sends nothing before the scan ends. It cuts them itself at `-search.maxQueryDuration` (default 30 s, the `timeout` argument only lowers it): the prune's 2 minutes need `-search.maxQueryDuration=2m` on VictoriaLogs, or on a big store the scan always fails.
- `stats by (_time:<step> offset <d>)` begins its buckets at n·step − d: a positive offset moves them back (measured, v1.56).
- VictoriaLogs' `/metrics` (measured, v1.56.0): size = sum of `vl_data_size_bytes`, index included; lines = sum of `vl_storage_rows`, the same as `* | stats count()` without its scan (both leave out `vl_pending_rows`, the last seconds' inserts). `vl_max_disk_space_usage_bytes` is missing without a limit. Retention stands only in `flag{name="retentionPeriod"}`, as typed: a bare number = months, a month = 31 days.
- These facts are read at start and once per 10-minute interval, never per page view: a store that is down or slow must not hold up the page. So "Lines stored" lags the charts by up to 10 minutes.
- Search `*:i("word")` = whole words (owner's choice; substrings need a regexp, no word index), every field but `_stream`/`_time`. `i()` also hits a word inside a longer value, so level is an anchored regexp. A field name ending in `*` is a prefix wildcard even quoted: refused as filter.
- The Logs page's App select lists the Overview's apps and sets `ownapp` (owner's choice: most searches are within one app); `app` stays as URL and API parameter, old links hold it.
- Docker is the agent's disk buffer, no spool or state volume: buffer full → readers stop, later resume at the hub's cursor. Price: a container removed while the hub is away and the buffer full loses its unread rest.
- Cursor in the hub (SQLite `log_cursor`), agent stateless; the hub drops what is not above it. Insert first, cursor second: a crash between stores a batch twice, never loses it. So a gone agent does not cancel the insert. Price: its place stays taken up to 30 s.
- One batch encoded ahead, never two requests in flight: the cursors need the order, the hub keeps one place per host.
- A line waits up to 5 s for others before its batch is sent, `AGENT_BATCH_AGE` (owner's choice, was fixed at 1 s: 4 hosts made ~58 requests a minute). Price: lines show up to that much later, the Statistics page's ingest delay rises with it.
- Position = `(timestamp, n)` per container AND stream, n counts equal timestamps. Docker 29 delivers stdout/stderr out of order to each other (up to 28 ms; seconds for a slowly written >16 KiB line, all pieces carry the first's timestamp), never within a stream. A per-container cursor dropped those as duplicates.
- Resume from the whole second, one minute before the newer stream cursor: starting inside equal timestamps restarts n at 0; the minute covers cross-stream lateness.
- Docker's `since`: inclusive, exact to the ns. json-file/local cut lines at 16384 bytes; pieces stay unjoined (ECS lines never exceed 16 KiB).
- Journal: `journalctl` as a child process over an own reader of the file format (owner's choice). The fleet's files are `COMPRESSED-ZSTD KEYED-HASH COMPACT` (measured, Debian 13, systemd 257): an own reader would need compact layout, zstd/lz4/xz, rotation and half-written entries from day one. `sdjournal` needs cgo, the only pure-Go reader had 20 stars, journal-gatewayd would be a package and a unit by hand per host. Price: agent image on `distroless/base` with Debian's journalctl and libraries (18 → 63 MB), C code next to the Docker socket, its fixes only with a rebuilt image.
- journalctl loads lz4, xz, zstd and gcrypt by `dlopen`: `ldd` does not show them, without liblz4 an lz4 journal fails with "Operation not supported" (measured). Libraries stay under Debian's paths: `libsystemd-shared` is found by RUNPATH, the rest by ld.so's default path, no `ld.so.cache` needed.
- `--merge`: without it `--follow` shows only the newest boot, even with `--since` (measured, 257); `--system` still keeps `user-*.journal` out. But with it journalctl waits in silence on a directory without files, so the agent looks for `system*.journal` itself. `--all`: without it a message over 4096 bytes comes as null.
- The whole system journal, not only `docker.service` (owner's choice): the noise is few patterns, ignored once. Only warning and above leave the host (owner's choice): small volume, and most sudo command lines (notice) never leave. Price: no context lines around an error.
- A journal entry's level: dockerd and caddy write theirs only into the text, the priority says info. So a structured one (JSON `log.level`/`level`/`lvl`, `level=`, `[ERROR]`) beats the priority both ways, a bare word only raises. Each only at the text's beginning (behind `key=value` pairs or a time): inside a message a client picks the words, brackets and `level=` too (`Invalid user [ERROR] from …`; `… for invalid user level=debug` would hide an error). Price: a level behind a program's name or a month's is not seen. Read before masking, which breaks JSON. The kernel: priority alone, it reports hung tasks at err as "INFO: …". The hub takes the agent's level, a second rule there would drift; also over an ECS `log.level` it does not know (`alert`): more names in `linelevel.Named` would change pattern ids.
- Entries with `CONTAINER_ID` are skipped: Docker's journald log driver and podman write container output there. The runtime's reader has it, and `smaug.exclude=true` must hold.
- Generated unit names (`run-u123.service`, podman's health checks) fall back to the identifier like scopes: each run would be a new app, and no "ignored" would last.
- A journal line's `n` = journald's sequence number · 8 + piece, never a count: rotation, vacuum or a changed filter do not move it. `__SEQNUM` needs journalctl ≥ 254, the image's, not the host's.
- Journal resume: from the lowest journal cursor, at most 24 h below the highest. Cursors are per source, `--since` goes by time: after a clock step back one source's unsent lines lie below another's position. The bound keeps a long-silent source from making every start read weeks again. Accepted loss after a clock step back, if the agent restarts before the lines were sent (hub away): with a step over 24 h, and at any step those of a source the hub has no cursor for yet, they lie below the resume point. And, as with containers, a source's lines until they are past its own position again (host note, also for a position in the future left from before the agent's start).
- The resume point is capped at now: a host that booted with its clock in 2040 leaves a cursor there, and `--since` in the future shows nothing, without an error (measured, 257).
- The journal is the disk buffer, like Docker: what journald vacuums while the hub is away is lost.
- A journal source is no container in the hello: the Hosts page stays as it is, read faults show as host notes.
- Journal patterns are born known and silent for 24 h from the first hello that says the journal is read (`host.journal_since`), not from the first line: on a quiet host the first warning may come weeks later, would start the 24 h and go unannounced. A line that arrives before that hello starts them too. Price: real dockerd errors of those 24 h are known too (owner's choice).
- `COMMAND=` is masked to the end whoever wrote it (pkexec logs it too, at crit), audit's `proctitle=` too: a password in a command line has no shape. sudo also logs `ENV=PGPASSWORD=…`, and splits messages over ~980 bytes into entries that say `(command continued)` but no `COMMAND=`: both masked, by who wrote the entry (identifier or program), not by the source's name: a sudo run from a unit carries the unit's. systemd names a `systemd-run` unit with its description, by default the whole command line: masked in its own messages (`run-u123.service - …`).
- The journal mount is an opt-in override with `create_host_path: false`: the short syntax creates a missing `/var/log/journal` on the host, and journald with `Storage=auto` then starts writing to disk. Hosts get it by hand (owner's choice): ship-agent only pulls the image. Without the mount the agent runs as before, nobody nags.
- The agent ships the hub's and its own log: normal agent operation never logs at Info+ (2xx under `/api/agent/` = Debug, accepted batch = nothing), or the log feeds itself for ever. Same for the proxy in front of the hub: `/api/agent/` has a router of its own with the access log off. Requests cut off at stop = exit 0, no error line: a deploy would raise a new problem.
- Only 400/413 drop a batch (a broken one would block the host for ever); a 401 keeps the buffer, unlike netra.
- Full hub (8 batches, each up to 32 MiB decompressed): the next waits up to 10 s, body unread. A 503 at once cost the agent 5 s Retry-After (12 hosts: 34k → 405k lines/s, cheaper per-line path included). A waiting batch holds its host's place: a retry after a timeout must not get a second one in. HTTP/1 shows a gone client only once the body is read, so its place may stay taken for the whole wait.
- gzip at the default level: BestSpeed takes 7.4 instead of 12.3 ms per 5000 ECS lines, but sends 221 instead of 175 KiB. Agent CPU against bandwidth: undecided.
- Log store down → hub not ready, still alive: a restart would not bring it back.
- `/api/agent/` authenticates by host token: keep it outside the sign-in gate.
- Icons and manifest (`web.PublicPaths`) are served before the sign-in gate too, as a fixed list: the sign-in page's tab icon would get a 303, and a manifest fetch never carries the cookie.
- Secrets are masked in the agent, not the hub (owner: "der smaug-agent sollte schon gar keine secrets liefern"): lines stored before that, or by an older agent, still hold theirs. In a JSON line string by string: over the whole line a URL password runs past a quote to the next @ and merges two fields. URL parameters go by name: their values have no shape, and masking all would cost the harmless ones access logs are collected for. Price: an unlisted name passes.
- A line without a trigger skips the masking regexps (clean ECS line: 78 → 1.1 µs). Kit's triggers stay in kit beside its patterns (`logging.MayRedact`): a copy here would drift on a bump and pass a new secret shape, silently. `\u`, `\/`, `\\`, `\b`, `\f` → full path: only these escapes can hide a trigger.
- API without `level` = `warn`, without `limit` = 100 (owner's choice): lines without a level are left out, so the answer names what was applied and the UI sends `level=all`.
- Pattern = masked variables + hash, owner's choice over Drain: stateless, stable ids. Price: a variable that is a word splits patterns, raw JSON lines of non-ECS apps collapse into few.
- No page of patterns: there was one, and nobody knew what to do with it (owner). It showed how Smaug groups lines, not what is broken.
- Labels and column heads are plain words, 13px, muted: never uppercase, no letter-spacing (owner: a dated look).
- Overview's tiles stay one row (owner): narrow screens show fewer, 4 up to 1280 px, 2 up to 720 px. A new tile says from which width it shows (`from`), the columns in `index.css` must match. Price: a dropped figure is nowhere on a tablet or phone.
- New problems stand bundled by app in the hub's order, 5 apps first (owner). The other lists stay flat: Known is sorted by how often, bundling would break that.
- A line's tint is display only, from its template and itself, never a level verdict of its own: `Problem.level` sets the colour. A line that does not fit its template, or fits in two ways, stays untinted.
- Known only by button, never by age (owner's choice). A done problem is back when a line is dated over an hour after "Done" (owner's choice): the line's own time, not its arrival, or an agent catching up brings back what is fixed. The hub's clock must be past that hour too: an app's may run ahead.
- Done and known outlive their lines by up to 90 days: with a short retention a recurring problem would be news each time. Not for ever, they count for the 2000 below.
- The problems' list waits 10 s for the log store, count and lines together: the decisions stand in SQLite. No counts → `uncounted`, Known by `pattern.last_line_at`.
- The UI applies a decision itself (owner's choice: a reload cost up to 9 store queries). Price: move rules twice, `ui/src/problems.ts` and `problems.go`. `truncated` or `uncounted` → reload.
- A pattern first seen in the first 24 h of its host is born known, with or without a notification channel: else a new host fills the list.
- Old links stay valid, notifications already sent hold them: `/?field=…` leads to `/logs`, `/patterns` to `/`.
- A changed masking or level rule changes the ids: decisions on old ones are lost. Lines stored before patterns existed have none.
- A raw line's level: only where the line names it before its first quote, else none. Behind a quote stand URLs, user agents and messages; an access log's user name stands before it, so a line with that log's date gets none at all. Exception: the quoted `time="…"` logfmt begins with. None either with n > 0: the rest of a line Docker cut begins inside a URL, a client would pick its level. The first piece's length proves nothing, masking changes it.
- ANSI codes are dropped before masking: a colour code's `m` glued to the timestamp made a new pattern every hour.
- The stored line keeps a terminal's colour codes, only the UI drops them when showing (owner's choice: works on lines already stored too); `/api/v1/logs` gives them raw. The rule stands twice: `linelevel.Printable` and `ui/src/printable.ts`.
- A one-off container's `-run-<hex>` suffix is cut from the pattern's app (else no mute lasts) and from `container` (else a new stream and facet value per run); full name in `container_run`, which the `container` filter matches too (the Hosts page links by full name). Older lines keep it in `container`, so `logdb` still strips in queries.
- Mute only hides, lines stay stored and searchable (owner).
- 2000 patterns with a level per app and as many without, the rest share one catch-all (memory, list length). Apart, because the catch-all is never announced: raw lines without a level must not push an app's errors into it. 300 muted: all their ids go into one query, the store refuses above 16 KiB (~860 ids measured).
- One `<*>` of a rule = exactly one space-separated word, punctuation included (owner's choice). Price: messages with a varying number of words never share a group.
- A group's rule lives and dies with its problem row, so rules need no page of their own, only a closed list "Groups" on the Overview: a done group and a known one without lines stood in no list and could not be ungrouped (owner). Price: a group that stands in another list (new, known, level unknown, ignored) stands twice. Price: an undecided group without lines or members is pruned, the same messages are single new problems again.
- A rule that overlaps another only in part is refused, one that covers it absorbs it: no ranking, so it is always clear whose a line is.
- Lines stored before the grouping keep their member's id (the store is append-only) and in the log search their own template. The hub adds the member ids to each query, at most 800 and only as many as the query's other bytes leave room for: a long search text or filter with a fixed count would pass the store's 16 KiB. Beyond that the oldest members' lines are missing from the group's and are not hidden with it.
- A message is cut at 512 bytes and its end does not count for a group (owner's choice): the cut moves with the varying word's length. The rule ends in `<*> …`. Price: long messages that differ only past ~500 bytes share a group, and one cut before two rules differ goes to the lower id.
- "Ungroup" deletes a row made only by grouping (owner's choice): an undecided one would stand as a new problem nobody logged. Price: lines stored under it meanwhile have no problem.
- A member without lines is pruned whatever was decided about it: kept, an ignored group's would fill the app's 2000 and the 800 for ever. So "Ungroup" brings back only those with lines.
- Pattern row before its line. Prune spares what was assigned in the last hour: such a line may not be visible in the store yet.
- Prune scans first (owner's choice): the disk limit deletes lines before the retention ends, `last_line_at` would keep their patterns. Fails → by `last_line_at`, retention + 3 days (lines come up to 2 days ahead, a crash loses up to 1).
- `last_line_at` = the line's own time, at most the hub's clock; written every minute, at once when >24 h ahead of the row. Rows from before the column: the update's time.
- `new` = hub's clock at first arrival, not the line's timestamp.
- Patterns without a level show at every level filter, unlike lines in the search: errors of foreign containers whose level the hub cannot read must not go under (owner).
- No alert flood: a pattern first seen in the first 24 h of notifications or of its host is `silent`, for good. At first everything is new. Same for the overflow pattern (says nothing about what is new) and one muted before it was announced.
- Only level error is announced, no setting (owner's choice), also of done ones that are back. Price: a done one of another level or none that is back stands only on the Overview.
- Notifications go out as in the owner's other apps: `toolkit/notify`, `BACKEND_NOTIFY_URLS` read the same way, so one URL line serves them all. No rules or hints per channel type (owner's choice).
- Announced = marked in SQLite after the send, never before: a failed send is retried (1 min doubling to 1 h: each try scans a day's lines in the log store), a restart repeats nothing. A mark the database refuses is kept in memory and holds all further messages back: a full disk also stops the hellos, every host would be "silent" every minute.
- Reminder's count fails → sent without counts, by `last_line_at`: a retry would scan every minute.
- No host is called silent within 10 minutes of a hello the database refused: `last_seen` is stale then, healthy hosts look silent.
- Not always on (`host.intermittent`, e.g. a NAS that runs at night): set by the owner on the Hosts page, no schedule, as in netra; the agent cannot know. No `state` value of its own: `/api/v1/hosts` is documented for scripts, "off" = `intermittent` + `stale`. The "Hosts reporting" tile leaves out only hosts that are off, never one that never reported (misconfigured, not off). Setting it clears an announced silence, so no "back" later.
- A message has at most 1000 characters: toolkit passes too long ones on, the service refuses them, and the same one would fail for ever. Pushover's 1024 is the lowest limit, so no rule per channel.
- A message never holds a log line, only the template through `notify.Plain`: whoever makes an app log something picks the words, a mention or link among them.
- A failed send, test or not, logs only channel and a fixed class: toolkit scrubs the credentials it knows, but a service's error text may still hold the channel URL, and API tokens read the hub's log.
- The hub's measurements lie in SQLite (`stat_sample`), not in the log store: that is append-only, and no line keeps when it arrived, so the ingest delay cannot be computed afterwards.
- Delay = histogram with fixed bounds, so intervals add up exactly. Price: a quantile is its bucket's upper bound (above 100 ms up to twice the real one), above ~55 min only "≥".
- Agent requests are shown per minute: a quiet host sends one hello a minute, a talkative one up to ~12 batches (batch age 5 s); per second it would be fractions. Counted only with a valid host token (scanners would drive the figure), then whatever the answer: a retry is load too.
- `masked` counts lines, not secrets, as one sum per batch, and only when the batch stored a line: a wholly repeated batch adds nothing, a partly repeated one all of it. Approximate on purpose, no batch id for it.
- The heatmap shows whole weeks (7 days, 28 at 30 d), never the chosen range: only they fill each weekday and hour equally.
- `/api/v1/stats/volume`, `/stats/system`, `/api/v1/problems`, `/api/v1/settings/` and `PUT /api/v1/hosts/{name}/intermittent` are closed to API tokens and not in `docs/api.md` (owner's choice): UI only, their shape may change.
- `BACKEND_AUTH_DISABLED` is refused with a public URL: one leftover env line would otherwise put every log on the internet.
- Sign-in: `BACKEND_ADMIN_TOKEN` is the fallback login, the `/api/v1` Bearer and the session-cookie key (rotation signs everyone out; API tokens outlive it, revoke them apart). OIDC issuer kept byte for byte (go-oidc compares exactly, Authentik's ends in `/`). An IdP down at start must not stop Smaug: token-only until discovery succeeds in the background.
