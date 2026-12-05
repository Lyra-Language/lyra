#!/usr/bin/env bash
# Compiles `bindings/gpu/shaders/` — Vulkan GLSL, one source for every GPU — into
# `bindings/gpu/shaders.h`: each shader as SPIR-V (Vulkan) and as Metal Shading Language, and
# what it binds, for gpu.c. The header is committed, as tree-sitter's parser.c is, so building
# lyra needs no shader toolchain; only changing a shader does, and then this script.
#
#   tools/shaders.sh            # needs curl (or gh), cmake, a C++ compiler and SDL3 (pkg-config)
#   tools/shaders.sh --check    # exit 1 when shaders.h is not what the sources make
#
# The toolchain is built once into build/deps/shaders/, pinned by commit:
#   glslang         GLSL to SPIR-V
#   SPIRV-Cross     SPIR-V to MSL (and HLSL, for D3D12 later), as a library
#   SDL_shadercross SPIRV-Cross driven with SDL_GPU's binding rules for each backend, and the
#                   resources a shader binds (its JSON); built without DXC, which compiles HLSL
#                   and has no prebuilt release for macOS — a source here is GLSL.
# `TestShaders_HeaderIsCurrent` (cmd/lyrac) holds the header to its sources by hash, with no
# toolchain; --check compares the bytes, which needs it.
set -euo pipefail

readonly GLSLANG_COMMIT="e1b562a8bed273a02f30b59b66a5d499793cede5"   # 16.6.0
readonly SPIRV_CROSS_COMMIT="1a6169566c73d3da552748fc372fe2bbb856e46e" # shadercross's submodule
readonly SHADERCROSS_COMMIT="1ff05bec573988a98ef9e0260b4da44f512b8367"

cd "$(dirname "$0")/.."
readonly ROOT="$PWD"
readonly SRC="$ROOT/bindings/gpu/shaders"
readonly HEADER="$ROOT/bindings/gpu/shaders.h"
readonly DEPS="$ROOT/build/deps/shaders"
readonly PREFIX="$DEPS/prefix"
readonly STAMP="$PREFIX/PINS"
readonly PINS="$GLSLANG_COMMIT $SPIRV_CROSS_COMMIT $SHADERCROSS_COMMIT"

check=false
[[ "${1:-}" == "--check" ]] && check=true

# GitHub's archive of one commit of `repo` (owner/name) unpacked into `dir`: by curl, else
# through the GitHub CLI where only its API is reachable. The archive's top folder names the
# commit, which is checked.
fetch() {
  local repo="$1" commit="$2" dir="$3"
  [[ -f "$dir/COMMIT" ]] && [[ "$(cat "$dir/COMMIT")" == "$commit" ]] && return
  rm -rf "$dir"
  mkdir -p "$dir"
  local archive="$dir.tar.gz"
  if ! curl -fsSL -o "$archive" "https://gh.ali360.cloudns.ch/$repo/archive/$commit.tar.gz" 2>/dev/null; then
    command -v gh >/dev/null && gh api "repos/$repo/tarball/$commit" >"$archive" ||
      { echo "shaders.sh: could not fetch $repo at $commit" >&2; exit 1; }
  fi
  local top
  top="$(tar -tzf "$archive" | head -1 | cut -d/ -f1)"
  case "$top" in
    *"${commit:0:7}"*) ;;
    *) echo "shaders.sh: $repo's archive is $top, not $commit" >&2; exit 1 ;;
  esac
  tar -xzf "$archive" -C "$dir" --strip-components 1
  rm -f "$archive"
  echo "$commit" >"$dir/COMMIT"
}

build_toolchain() {
  [[ -f "$STAMP" ]] && [[ "$(cat "$STAMP")" == "$PINS" ]] && return
  command -v cmake >/dev/null || { echo "shaders.sh: cmake not found" >&2; exit 1; }
  pkg-config --exists sdl3 2>/dev/null || { echo "shaders.sh: SDL3 not found by pkg-config" >&2; exit 1; }
  local gen=()
  command -v ninja >/dev/null && gen=(-G Ninja)
  rm -rf "$PREFIX"

  fetch KhronosGroup/glslang "$GLSLANG_COMMIT" "$DEPS/glslang"
  cmake -S "$DEPS/glslang" -B "$DEPS/glslang/build" "${gen[@]}" -DCMAKE_BUILD_TYPE=Release \
    -DCMAKE_INSTALL_PREFIX="$PREFIX" -DENABLE_OPT=OFF -DGLSLANG_TESTS=OFF \
    -DGLSLANG_ENABLE_INSTALL=ON -DBUILD_SHARED_LIBS=OFF >/dev/null
  cmake --build "$DEPS/glslang/build" --target install >/dev/null

  fetch KhronosGroup/SPIRV-Cross "$SPIRV_CROSS_COMMIT" "$DEPS/spirv-cross"
  cmake -S "$DEPS/spirv-cross" -B "$DEPS/spirv-cross/build" "${gen[@]}" -DCMAKE_BUILD_TYPE=Release \
    -DCMAKE_INSTALL_PREFIX="$PREFIX" -DSPIRV_CROSS_SHARED=OFF -DSPIRV_CROSS_STATIC=ON \
    -DSPIRV_CROSS_CLI=OFF -DSPIRV_CROSS_ENABLE_TESTS=OFF -DCMAKE_POSITION_INDEPENDENT_CODE=ON >/dev/null
  cmake --build "$DEPS/spirv-cross/build" --target install >/dev/null

  fetch libsdl-org/SDL_shadercross "$SHADERCROSS_COMMIT" "$DEPS/shadercross"
  cmake -S "$DEPS/shadercross" -B "$DEPS/shadercross/build" "${gen[@]}" -DCMAKE_BUILD_TYPE=Release \
    -DCMAKE_INSTALL_PREFIX="$PREFIX" -DCMAKE_PREFIX_PATH="$PREFIX;$(pkg-config --variable=prefix sdl3)" \
    -DSDLSHADERCROSS_DXC=OFF -DSDLSHADERCROSS_VENDORED=OFF -DSDLSHADERCROSS_SPIRVCROSS_SHARED=OFF \
    -DSDLSHADERCROSS_SHARED=OFF -DSDLSHADERCROSS_STATIC=ON -DSDLSHADERCROSS_CLI=ON \
    -DSDLSHADERCROSS_INSTALL=ON >/dev/null
  cmake --build "$DEPS/shadercross/build" --target install >/dev/null

  echo "$PINS" >"$STAMP"
}

# The hash TestShaders_HeaderIsCurrent recomputes: every source file, sorted by name, as its
# name, a newline and its bytes.
source_hash() {
  local f
  for f in $(cd "$SRC" && ls | LC_ALL=C sort); do
    printf '%s\n' "$f"
    cat "$SRC/$f"
  done | shasum -a 256 | cut -d' ' -f1
}

# `file`'s bytes as a C initializer, sixteen a line.
c_bytes() {
  od -An -v -tx1 "$1" | tr -s ' \n' ' ' | sed -e 's/^ //' -e 's/ $//' | tr ' ' '\n' |
    awk '{ printf "%s0x%s,", (NR % 16 == 1 ? (NR > 1 ? "\n    " : "    ") : " "), $0 } END { print "" }'
}

# A field of shadercross's reflection JSON: {"samplers": 1, …}.
json_count() {
  sed -n "s/.*\"$2\"[[:space:]]*:[[:space:]]*\([0-9]*\).*/\1/p" "$1" | head -1
}

build_toolchain
readonly GLSLANG="$PREFIX/bin/glslang"
readonly SHADERCROSS="$PREFIX/bin/shadercross"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

out="$work/shaders.h"
{
  echo "// Generated by tools/shaders.sh from bindings/gpu/shaders/ — do not edit."
  echo "// Each shader as SPIR-V and MSL, and what it binds; gpu.c chooses the one its device takes."
  echo "#define LYRA_SHADERS_SOURCE_SHA256 \"$(source_hash)\""
  echo
  echo "struct LyraShader {"
  echo "    const unsigned char *spirv;"
  echo "    unsigned int spirv_size;"
  echo "    const char *msl;"
  echo "    const char *msl_entry;"
  echo "    unsigned int samplers, storage_textures, storage_buffers, uniform_buffers;"
  echo "};"
} >"$out"

for file in $(cd "$SRC" && ls *.vert *.frag | LC_ALL=C sort); do
  name="${file%.*}_${file##*.}"
  case "$file" in *.vert) stage=vertex ;; *.frag) stage=fragment ;; esac
  "$GLSLANG" -V -g0 --target-env vulkan1.0 -I"$SRC" -o "$work/$name.spv" "$SRC/$file" >/dev/null 2>&1 ||
    "$GLSLANG" -V -g0 --target-env vulkan1.0 -I"$SRC" -o "$work/$name.spv" "$SRC/$file"
  "$SHADERCROSS" "$work/$name.spv" -s SPIRV -d MSL -t "$stage" -e main -o "$work/$name.msl"
  "$SHADERCROSS" "$work/$name.spv" -s SPIRV -d JSON -t "$stage" -e main -o "$work/$name.json"
  entry="$(sed -n "s/^\(vertex\|fragment\) .* \([A-Za-z_0-9]*\)(.*/\2/p" "$work/$name.msl" | head -1)"
  [[ -n "$entry" ]] || entry="$(grep -oE "(vertex|fragment) [^(]* ([A-Za-z_0-9]+)\(" "$work/$name.msl" | sed -E 's/.* ([A-Za-z_0-9]+)\($/\1/' | head -1)"
  {
    echo
    echo "static const unsigned char ${name}_spirv[] = {"
    c_bytes "$work/$name.spv"
    echo "};"
    echo "static const char ${name}_msl[] ="
    sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/^/    "/' -e 's/$/\\n"/' "$work/$name.msl"
    echo "    ;"
    printf 'static const struct LyraShader %s = { %s_spirv, sizeof %s_spirv, %s_msl, "%s", %s, %s, %s, %s };\n' \
      "$name" "$name" "$name" "$name" "$entry" \
      "$(json_count "$work/$name.json" samplers)" "$(json_count "$work/$name.json" storage_textures)" \
      "$(json_count "$work/$name.json" storage_buffers)" "$(json_count "$work/$name.json" uniform_buffers)"
  } >>"$out"
done

if $check; then
  if cmp -s "$out" "$HEADER"; then echo "shaders.h: current"; exit 0; fi
  echo "shaders.h is not what bindings/gpu/shaders/ makes: run tools/shaders.sh" >&2
  exit 1
fi
cp "$out" "$HEADER"
echo "shaders.h: written"
