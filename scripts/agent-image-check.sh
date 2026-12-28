#!/bin/sh
# Builds the agent's image and proves that its journalctl reads a journal in each compression a host may use, and that
# the agent itself starts. journalctl loads the decompressors by dlopen: one missing from the image shows in no build
# and not when it starts, only at the first entry compressed that way.
set -eu
cd "$(dirname "$0")/.."
fixtures=backend/internal/agent/journal/testdata
image="smaug-agent:check-$$"
tmp="$(mktemp -d)"
# Only the tag of its own goes, the build cache stays for the next run.
trap 'rm -rf "$tmp"; docker image rm "$image" >/dev/null 2>&1 || true' EXIT

fail() {
	echo "agent image: $*" >&2
	exit 1
}

docker build -f backend/Containerfile --target smaug-agent -t "$image" .

want="$(LC_ALL=C awk '/^__CURSOR=/ { n++ } END { print n + 0 }' "$fixtures/entries.export")"
[ "$want" -gt 0 ] || fail "no entries in $fixtures/entries.export"
# Over 512 bytes, so journald compresses it.
long="$(LC_ALL=C awk 'sub(/^MESSAGE=compressed: /, "compressed: ")' "$fixtures/entries.export")"
[ "${#long}" -gt 512 ] || fail "no long compressed message in $fixtures/entries.export"

for variant in zstd lz4 xz; do
	dir="$tmp/$variant/44444444444444444444444444444444"
	mkdir -p "$dir"
	gunzip -c "$fixtures/$variant.journal.gz" > "$dir/system.journal"
	# mktemp's directory is 0700, the image's user is another one.
	chmod -R a+rX "$tmp/$variant"
	# --all as the agent passes it: without it a message over 4096 bytes comes as null.
	docker run --rm --read-only --cap-drop ALL --network none -v "$tmp/$variant:/j:ro" \
		--entrypoint /usr/bin/journalctl "$image" \
		-D /j --system --merge --all -o json --output-fields=MESSAGE --no-pager > "$tmp/$variant.json" ||
		fail "$variant: journalctl failed"
	# The messages alone: the cursors are the file's own, and the fields' order changes from run to run.
	LC_ALL=C sed -nE 's/.*"MESSAGE":("([^"\\]|\\.)*"|\[[0-9,]*\]).*/\1/p' "$tmp/$variant.json" > "$tmp/$variant.messages"
	got="$(awk 'END { print NR }' "$tmp/$variant.messages")"
	[ "$got" -eq "$want" ] || fail "$variant: $got entries with a message, not $want"
	printf '"%s"\n' "$long" | grep -Fxq -f - "$tmp/$variant.messages" || fail "$variant: the long message is not whole"
	cmp "$tmp/zstd.messages" "$tmp/$variant.messages" >&2 || fail "$variant: other entries than zstd"
	echo "agent image: $variant: $got entries, the long message whole"
done

# Without a configuration it must end with its own error, not with one of the loader.
if out="$(docker run --rm --read-only --cap-drop ALL --network none "$image" 2>&1)"; then
	fail "smaug-agent ran without a configuration: $out"
fi
case $out in
	*"AGENT_HUB_URL is required"*) echo "agent image: smaug-agent starts" ;;
	*) fail "smaug-agent does not start: $out" ;;
esac
