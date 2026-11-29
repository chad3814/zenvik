#!/bin/sh
# Regenerates iso9660/testdata/hdiutil-joliet.iso with macOS hdiutil
# (ISO 9660 with Joliet, no UDF). The file contents must match
# iso9660/hdiutil_fixture_test.go.
set -eu
cd "$(dirname "$0")/.."
src=$(mktemp -d)
trap 'rm -rf "$src"' EXIT
mkdir -p "$src/VIDEO_TS" "$src/AUDIO_TS"
printf 'DVDVIDEO-VMG' > "$src/VIDEO_TS/VIDEO_TS.IFO"
printf 'hello from hdiutil\n' > "$src/VIDEO_TS/Mixed Case Name.txt"
head -c 300000 /dev/zero | LC_ALL=C tr '\0' 'z' > "$src/VIDEO_TS/VTS_01_1.VOB"
mkdir -p iso9660/testdata
rm -f iso9660/testdata/hdiutil-joliet.iso
hdiutil makehybrid -quiet -iso -joliet -default-volume-name ZENVIK_HDIUTIL \
  -o iso9660/testdata/hdiutil-joliet.iso "$src"
ls -l iso9660/testdata/hdiutil-joliet.iso
