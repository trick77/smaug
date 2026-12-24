# Smaug

Collects the app logs of self-hosted services (netra, ipverse-core, trakk, flow, …), makes them searchable, later analyses them. App logs only, never access logs.

## Components

- `backend/cmd/smaug`: the hub binary, kept thin (excluded from coverage).
- `backend/cmd/smaug-agent`: one per host, reads the Docker socket; own image `smaug-agent`.
- `ui/`: React + Vite, built into `backend/web/dist` and embedded in the binary.
- VictoriaLogs (container) holds the log lines, SQLite `app.db` the hub's own state.

## State

- Scaffold: agents send a hello (version, hostname, running containers), no log lines yet.
- Common log format: ECS Logging as `kit/logging`'s `ECS` writes it (kit's `ecs.go` holds the field names), app fields under `labels`; other containers' lines stay raw.
- ipverse-core runs as `docker compose run --rm`: such a container's logs are gone when it ends, so the agent must follow containers live, never collect afterwards.

## Rules

- Commit subjects + PR titles: Go style `area: what` (`hub: …`, `agent: …`, `ui: …`, `repo: …`), gated by ship.
- Fresh clone: `make hooks` before the first push (no Makefile: `go run github.com/trick77/ship@master hooks`; check, conform and init install it too); without the pre-push hook a push skips the gate.
- Env vars: `BACKEND_*` (hub), `AGENT_*` (agent), never the project name. DB file and cookies carry no product name either.
- No README, no LICENSE on purpose.
- UI name is "Smaug" (capital S) wherever it is visible; repo, module and image stay lowercase.
- `docs/schema.md` = `TestSchemaDoc` golden (in `backend/`: `SCHEMADOC_UPDATE=1 go test ./... -run TestSchemaDoc`); regen after a migration or model.go change. model.go holds only row types, each with its `Table:` line.
- Agent binary imports only `internal/agent/...` and `internal/agentwire` of this module (shared go.mod: the compiler would link SQLite in silently); gated by `scripts/agent-imports.sh`.

## Why it is this way

- VictoriaLogs over ClickHouse (docs want 32 GB RAM, under 16 GB needs tuning), Loki (no full-text index, AGPL) and SQLite FTS (painful at volume): one container, every field indexed, plain HTTP. Price: LogsQL instead of SQL, no joins, append-only. So only `internal/logdb` speaks to it, and anything mutable (hosts, later patterns, findings, mutes) goes to SQLite.
- VictoriaLogs has no authentication: internal network only, never `ports:` beyond loopback. Its default retention is 7 days, so compose always sets it.
- Log store down → hub not ready, still alive: a restart would not bring it back.
- `/api/agent/` authenticates by host token: keep it outside the sign-in gate.
- `BACKEND_AUTH_DISABLED` is refused with a public URL: one leftover env line would otherwise put every log on the internet.
- Sign-in: `BACKEND_ADMIN_TOKEN` is the fallback login, the `/api/v1` Bearer and the session-cookie key (rotation signs everyone out). OIDC issuer kept byte for byte (go-oidc compares exactly, Authentik's ends in `/`). An IdP down at start must not stop Smaug: token-only until discovery succeeds in the background.
