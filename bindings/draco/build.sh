#!/usr/bin/env bash
#
# Build `bindings.draco`'s C++ half into <out>/lib/liblyra-draco.{dylib,so}: draco.cpp over
# Google's Draco decoder (libdraco), wherever it is installed — Homebrew's `draco`, Debian's
# `libdraco-dev`. **A shared library, not an archive**: libdraco is C++ and needs its runtime
# (libc++ on macOS, libstdc++ on Linux), which a shared library links itself, so a program
# needs only `@link("lyra-draco")` on any platform; lyrac adds an rpath to the directory.
# Without Draco, draco_stub.c into liblyra-draco.a instead — `lyra_draco_decode` answers NULL —
# and says why on stderr: a program links either way.
#
#   bindings/draco/build.sh <out>        # ./build.sh passes build/
set -euo pipefail

readonly HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
readonly OUT="$(mkdir -p "${1:?usage: build.sh <out>}" && cd "$1" && pwd)"
readonly CC="${LYRA_CC:-cc}"
mkdir -p "$OUT/lib"

# One of the two at a time: the linker would take the shared library over the archive.
rm -f "$OUT/lib/liblyra-draco.a" "$OUT/lib/liblyra-draco.dylib" "$OUT/lib/liblyra-draco.so"

die() {
  "$CC" -O2 -std=c11 -c "$HERE/draco_stub.c" -o "$OUT/lib/draco_stub.o"
  ar rcs "$OUT/lib/liblyra-draco.a" "$OUT/lib/draco_stub.o"
  rm -f "$OUT/lib/draco_stub.o"
  printf 'bindings/draco: %s; built the stub\n' "$1" >&2
  exit 1
}

# Where Draco is: Homebrew's prefix (its draco.pc names relative paths, so pkg-config's
# answer is not used), else the system's.
prefix=""
if command -v brew >/dev/null 2>&1 && [ -d "$(brew --prefix)/opt/draco" ]; then
  prefix="$(brew --prefix)/opt/draco"
elif [ -f /usr/include/draco/compression/decode.h ]; then
  prefix=/usr
else
  die "Draco not found (brew install draco; Debian libdraco-dev)"
fi

case "$(uname -s)" in
  Darwin) lib="$OUT/lib/liblyra-draco.dylib"; shared=(-dynamiclib -install_name @rpath/liblyra-draco.dylib); runtime=-lc++ ;;
  *) lib="$OUT/lib/liblyra-draco.so"; shared=(-shared -fPIC); runtime=-lstdc++ ;;
esac
"$CC" -x c++ -std=c++17 -O2 -Wall "${shared[@]}" -I"$prefix/include" "$HERE/draco.cpp" \
  -L"$prefix/lib" -Wl,-rpath,"$prefix/lib" -ldraco "$runtime" -o "$lib"
