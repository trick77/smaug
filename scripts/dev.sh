#!/bin/sh
# Local development with hot reload: VictoriaLogs from compose.dev.yaml, the hub with `go run`, the UI on vite.
# Open http://localhost:5173. No sign-in.
set -eu

ROOT=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)

docker compose -f "$ROOT/compose.dev.yaml" up -d --wait victorialogs

# A built binary, not `go run`: killing go run would leave its child behind on the port.
cd "$ROOT/backend"
go build -o "$ROOT/bin/smaug-dev" ./cmd/smaug
BACKEND_AUTH_DISABLED=true \
	BACKEND_ADDR=127.0.0.1:8141 \
	BACKEND_DATA_DIR="$ROOT/data/dev" \
	BACKEND_LOGDB_URL=http://127.0.0.1:9428 \
	"$ROOT/bin/smaug-dev" &
HUB_PID=$!
trap 'kill "$HUB_PID" 2>/dev/null || true' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

cd "$ROOT/ui"
[ -d node_modules ] || npm ci
npm run dev -- --host 127.0.0.1
