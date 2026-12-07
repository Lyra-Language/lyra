#!/usr/bin/env bash
#
# Build `bindings.gpu3d`'s C half into <out>/lib/liblyra-gpu3d.a: gpu3d.c — meshes drawn lit over
# SDL3's GPU API, its shaders the SPIR-V and MSL tools/shaders.sh compiled into shaders.h —
# wherever SDL3 is; else gpu3d_stub.c, whose `lyra_gpu3d_create` answers NULL, and says why on
# stderr. A program links either way.
#
#   bindings/gpu3d/build.sh <out>        # ./build.sh passes build/
set -euo pipefail

readonly HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
readonly OUT="$(mkdir -p "${1:?usage: build.sh <out>}" && cd "$1" && pwd)"
readonly ARCHIVE="$OUT/lib/liblyra-gpu3d.a"
readonly CC="${LYRA_CC:-cc}"
readonly WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
mkdir -p "$OUT/lib"

stub() {
  "$CC" -O2 -std=c11 -c "$HERE/gpu3d_stub.c" -o "$WORK/stub.o"
  rm -f "$ARCHIVE"
  ar rcs "$ARCHIVE" "$WORK/stub.o"
  printf 'bindings/gpu3d: %s; built the stub\n' "$1" >&2
  exit 1
}

command -v pkg-config >/dev/null 2>&1 || stub "pkg-config not found"
pkg-config --exists sdl3 2>/dev/null || stub "SDL3 not found by pkg-config (package sdl3)"
"$CC" -O2 -std=c11 -Wall $(pkg-config --cflags sdl3) -c "$HERE/gpu3d.c" -o "$WORK/gpu3d.o"
rm -f "$ARCHIVE"
ar rcs "$ARCHIVE" "$WORK/gpu3d.o"
