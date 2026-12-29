#!/bin/sh
# A hub full of invented logs on http://127.0.0.1:8143, for looking around and for the README's screenshots. `make demo`
# builds bin/smaug first. Starts from nothing each time, its data lies in data/demo.
#
# The hosts do not go on logging: 10 minutes later they count as silent. Start it again for new screenshots.
set -eu

ROOT=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
DATA=$ROOT/data/demo
LOGDB=http://127.0.0.1:9429
ADDR=127.0.0.1:8143

(cd "$ROOT/backend" && go build -o "$ROOT/bin/smaug-sim" ./cmd/smaug-sim)

HUB_PID=
cleanup() {
	[ -z "$HUB_PID" ] || kill "$HUB_PID" 2>/dev/null || true
	docker rm -f smaug-demo >/dev/null 2>&1 || true
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# In this order: the store of the last run must not write into the new directory.
docker rm -f smaug-demo >/dev/null 2>&1 || true
rm -rf "$DATA"
mkdir -p "$DATA/hub" "$DATA/victorialogs"

# As the caller, who can then write and delete the data: under rootless Docker that is the container's root.
RUN_AS=$(id -u):$(id -g)
case $(docker info --format '{{.SecurityOptions}}') in *rootless*) RUN_AS=0:0 ;; esac
docker run -d --name smaug-demo --user "$RUN_AS" --read-only --cap-drop ALL \
	--security-opt no-new-privileges=true -v "$DATA/victorialogs:/data" -p 127.0.0.1:9429:9428 \
	docker.io/victoriametrics/victoria-logs:v1.56.0 \
	-storageDataPath=/data -retentionPeriod=30d -search.maxQueryDuration=2m >/dev/null

# wait_for <what> <command…>: until the command succeeds, a minute at most.
wait_for() {
	what=$1
	shift
	tries=0
	until "$@"; do
		tries=$((tries + 1))
		if [ "$tries" -ge 120 ]; then
			docker logs --tail 20 smaug-demo >&2 || true
			echo "demo: gave up waiting for $what" >&2
			exit 1
		fi
		sleep 0.5
	done
}
store_up() { curl -fsS "$LOGDB/health" >/dev/null 2>&1; }
wait_for "the log store" store_up

# Set even when empty: a channel or an identity provider from the caller's shell must not hear of invented errors.
export BACKEND_NOTIFY_URLS='' BACKEND_PUBLIC_URL='' BACKEND_ADMIN_TOKEN=''
export BACKEND_OIDC_ISSUER='' BACKEND_OIDC_CLIENT_ID='' BACKEND_OIDC_CLIENT_SECRET=''
export BACKEND_AUTH_DISABLED=true BACKEND_ADDR=$ADDR BACKEND_DATA_DIR="$DATA/hub" BACKEND_LOGDB_URL=$LOGDB

echo "demo: writing a month of logs"
STORED=$("$ROOT/bin/smaug-sim")

# The hub reads the store's size and line count at its start, and those leave out the last seconds' lines.
counted() {
	curl -fsS "$LOGDB/metrics" |
		awk -v want="$STORED" '/^vl_storage_rows[{ ]/ { n += $NF } END { exit !(n >= want) }'
}
wait_for "the log store to count $STORED lines" counted

"$ROOT/bin/smaug" &
HUB_PID=$!
echo "demo: $STORED lines, open http://$ADDR"
wait "$HUB_PID"
