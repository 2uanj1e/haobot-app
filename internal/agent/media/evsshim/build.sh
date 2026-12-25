#!/bin/sh
# build.sh <the codec's c-code directory> <output library>
# Builds the EVS codec and evsshim.c into one shared library that shows only
# the evsshim_ functions.
set -eu
src=$1 out=$2 here=$(CDPATH= cd -P "$(dirname "$0")" && pwd -P)
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
cp -R "$src/lib_com" "$src/lib_enc" "$src/lib_dec" "$tmp"
rm "$tmp/lib_enc/encoder.c" "$tmp/lib_dec/decoder.c" # the command line programs
# Its two global flags: one of each per thread, as calls run at the same time.
flags=$(grep -lE '^(extern )?Flag (Overflow|Carry)' "$tmp"/lib_*/*) # or stop here
for f in $flags; do
    sed -E 's/^(extern )?Flag (Overflow|Carry)/\1__thread Flag \2/' "$f" > "$f.new" && mv "$f.new" "$f"
done
CFLAGS="-O2 -fPIC -fvisibility=hidden -DNDEBUG -DRELEASE -Dexit=evsshim_exit -Dabort=evsshim_abort -I$tmp/lib_com -I$tmp/lib_enc -I$tmp/lib_dec -I$here -w ${EXTRA:-}"
cd "$tmp"
echo 'long frame = 0;' > frame.c
printf '%s\n' lib_com/*.c lib_enc/*.c lib_dec/*.c frame.c "$here/evsshim.c" |
    xargs -P "$(getconf _NPROCESSORS_ONLN)" -n 8 ${CC:-cc} $CFLAGS -c
${CC:-cc} -shared ${LDEXTRA:-} -o "$out" ./*.o -lm
