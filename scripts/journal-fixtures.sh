#!/bin/sh
# Writes the journal files the agent's tests read (backend/internal/agent/journal/testdata/<variant>.journal.gz) from
# entries.export, one per compression a host's journald may use. By systemd itself: a file from a writer of our own would
# only prove that journalctl reads what we believe the format to be.
#
# SYSTEMD_IMAGE picks another Debian release.
set -eu

cd "$(dirname "$0")/../backend/internal/agent/journal/testdata"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# The export goes in on stdin and the files come out as a tar: no mount, no file of another uid.
docker run --rm -i "${SYSTEMD_IMAGE:-debian:13-slim}" sh -eu -c '
	exec 3>&1 1>&2 # only the tar goes to stdout
	cat > /entries.export
	export DEBIAN_FRONTEND=noninteractive
	apt-get -qq update
	apt-get -qq install -y --no-install-recommends systemd-journal-remote liblz4-1 liblzma5 libzstd1 >/dev/null
	mkdir /out
	for variant in zstd lz4 xz; do
		dir=/work/$variant/44444444444444444444444444444444
		file=$dir/system.journal
		mkdir -p "$dir"
		# In capitals: a name systemd does not know falls back to its default without a word.
		SYSTEMD_JOURNAL_COMPRESS=$(echo "$variant" | tr a-z A-Z) /usr/lib/systemd/systemd-journal-remote \
			--output="$file" /entries.export
		flags=$(journalctl --header --file "$file" | grep "^Incompatible flags:")
		echo "$variant: $flags"
		case $variant in
			zstd) want="COMPRESSED-ZSTD COMPACT" ;;
			lz4) want="COMPRESSED-LZ4" ;;
			xz) want="COMPRESSED-XZ" ;;
		esac
		for flag in $want; do
			case " $flags " in
				*" $flag "*) ;;
				*) echo "$variant: no $flag" >&2; exit 1 ;;
			esac
		done
		# The flag stands in the header from the start. That an object is compressed shows in its text being gone.
		if grep -aq "again and again and again and again and again and again and" "$file"; then
			echo "$variant: the long message is not compressed" >&2
			exit 1
		fi
		# Preallocated, 8 MiB of mostly zeros.
		gzip -n -9 < "$file" > "/out/$variant.journal.gz"
	done
	tar -C /out -c . >&3
' < entries.export > "$tmp/out.tar"
tar -x -f "$tmp/out.tar" -C "$tmp"
for variant in zstd lz4 xz; do
	cat "$tmp/$variant.journal.gz" > "$variant.journal.gz"
done
ls -l ./*.journal.gz
