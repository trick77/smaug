#!/bin/sh
# Hub and agent share one go.mod, so nothing in the compiler stops an agent package from importing the store: it would
# link SQLite into the agent image and every build would stay green. Shared with the hub are only internal/agentwire and
# internal/linelevel.
#
# Fails closed: an allowlist, not a denylist, and every step is a plain assignment set -e checks (no pipe), so a
# failing `go list` (a renamed cmd/ path) or awk aborts instead of an empty list passing. `go list -deps` reports the
# binary's imports, not test-only ones.
set -eu
cd "$(dirname "$0")/.."
deps="$(go -C backend list -deps ./cmd/smaug-agent)"
bad="$(awk -v m=github.com/trick77/smaug '
	/ncruces/ { print; next }
	$0 != m && index($0, m "/") != 1 { next }
	$0 == m "/internal/agentwire" { next }
	$0 == m "/internal/linelevel" { next }
	$0 == m "/cmd/smaug-agent" || index($0, m "/cmd/smaug-agent/") == 1 { next }
	$0 == m "/internal/agent" || index($0, m "/internal/agent/") == 1 { next }
	{ print }
' <<EOF
$deps
EOF
)"
if [ -n "$bad" ]; then
	echo "agent imports: the agent binary may import only internal/agent, internal/agentwire and internal/linelevel" >&2
	echo "of this module, and nothing of ncruces:" >&2
	printf '%s\n' "$bad" >&2
	exit 1
fi
