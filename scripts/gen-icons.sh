#!/usr/bin/env bash
# Renders the app icons in ui/public/ from the SVG sources in ui/icons/.
# Run by hand after a change there and commit the result: neither the build nor
# CI needs an image toolchain that way.
#
# librsvg renders, ImageMagick only checks: its own SVG renderer is poor at
# gradients.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SRC="$ROOT/ui/icons"
OUT="$ROOT/ui/public"

for tool in rsvg-convert magick; do
	if ! command -v "$tool" >/dev/null 2>&1; then
		echo "gen-icons: $tool not found (Debian: apt install librsvg2-bin imagemagick; macOS: brew install librsvg imagemagick)" >&2
		exit 1
	fi
done
mkdir -p "$OUT"

cp "$SRC/icon.svg" "$OUT/icon.svg"

# Transparent: the master paints a chip, the canvas corners stay clear.
rsvg-convert -b none -w 192 -h 192 "$SRC/icon.svg" -o "$OUT/icon-192.png"
rsvg-convert -b none -w 512 -h 512 "$SRC/icon.svg" -o "$OUT/icon-512.png"

# Opaque: these two sources bring their own ground.
rsvg-convert -w 180 -h 180 "$SRC/icon-tile.svg" -o "$OUT/apple-touch-icon.png"
rsvg-convert -w 512 -h 512 "$SRC/icon-maskable.svg" -o "$OUT/icon-maskable-512.png"

# A lost or added ground looks fine in a viewer and shows only on a device, so
# check here. A miss means a source changed, not that the check is too strict.
fail=0
expect() { # <file> <what> <got> <want>
	if [[ "$3" != "$4" ]]; then
		echo "gen-icons: $1: $2 is $3, expected $4" >&2
		fail=1
	fi
}

check_ground() { # <file> <size> <opaque: true|false>
	local got
	got="$(magick identify -format '%wx%h' "$OUT/$1")"
	expect "$1" size "$got" "$2x$2"
	# ImageMagick 7 prints "True", 6 "true".
	got="$(magick identify -format '%[opaque]' "$OUT/$1" | tr '[:upper:]' '[:lower:]')"
	expect "$1" opaque "$got" "$3"
}
check_ground icon-192.png 192 false
check_ground icon-512.png 512 false
check_ground apple-touch-icon.png 180 true
check_ground icon-maskable-512.png 512 true

# -alpha on: an opaque image has no alpha channel, the reads would mean
# something else.
check_chip() { # <file> <size>
	local got half=$(($2 / 2)) quarter=$(($2 / 4))
	got="$(magick "$OUT/$1" -alpha on -format '%[fx:p{0,0}.a]' info:)"
	expect "$1" "corner alpha" "$got" 0
	got="$(magick "$OUT/$1" -alpha on -crop "${half}x${half}+${quarter}+${quarter}" +repage \
		-alpha extract -format '%[fx:minima]' info:)"
	expect "$1" "lowest alpha in the centre" "$got" 1
	# The middle of the top bar: 7/32 of the height, on the centre column.
	got="$(magick "$OUT/$1" -alpha on -format "%[hex:p{$half,$(($2 * 7 / 32))}]" info: | tr '[:upper:]' '[:lower:]')"
	expect "$1" "top bar's colour" "$got" 1f1f1eff
}
check_chip icon-192.png 192
check_chip icon-512.png 512

[[ "$fail" == 0 ]] || exit 1
echo "gen-icons: wrote icon.svg icon-192.png icon-512.png apple-touch-icon.png icon-maskable-512.png -> $OUT"
