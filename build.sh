#!/usr/bin/env bash
#
# Build the compiler and language server into build/, laid out the way an install is:
# the binaries with `std/`, `bindings/`, `ui/` and `runtime/` beside them (`runtime/genesis` is the
# start-up and support code `lyrac build` links into every Genesis ROM).
#
#   ./build.sh
#
# That layout is not incidental. `lyrac` finds the standard library at `std/` next to
# its own executable (or wherever LYRA_STD points), which is the same convention Rust,
# Zig and Go use for their sysroot — so building this way exercises the resolution path
# every day instead of only at release time, and a program can use the prelude without
# any environment set up.
#
# **`bindings/` is linked for the same reason and was missed when it was added**: a module
# path resolves under a *root*, and the root is this directory — so `bindings.sdl3` is
# `<root>/bindings/sdl3/` exactly as `std.prelude` is `<root>/std/prelude/`. Without the
# link, `examples/sdl3_window.lyra` could only be compiled with `LYRA_STD` pointed at the
# source tree, which is not how anyone runs the compiler.
#
# `std` is a **symlink** to the tracked sources, not a copy. A copy drifts silently: you
# would edit std/prelude.lyra, rebuild, and still get the old prelude. Every confusing
# failure this project has hit from staleness — a cached parser object, a cached test
# binary, a leftover compiler — presented as a behaviour difference rather than as
# staleness, which is exactly what makes them expensive. A real install would copy;
# development should not.
set -euo pipefail

readonly ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
readonly OUT="$ROOT/build"

mkdir -p "$OUT"
go build -o "$OUT/lyrac" ./cmd/lyrac
go build -o "$OUT/lyra-lsp" ./cmd/lyra-lsp

# Recreated each time so none can survive as a stale copy if its source ever moves. `ui` is
# the GUI framework's root (`ui.draw`, `ui.backend`, `ui.sdl3`), linked as `bindings` is so
# that `import ui.draw` resolves under the same root as `std` — a root of its own rather than
# `std.ui` until its interface settles.
for dir in std bindings runtime ui; do
  rm -f "$OUT/$dir"
  ln -s "../$dir" "$OUT/$dir"
done

# **The C half of `bindings.menubar`**, into `build/lib/`, which lyrac searches: the real
# menu bar (`menubar.m`, AppKit autolinked through `-fmodules`) on macOS and a do-nothing
# stub elsewhere, so a program using the binding links on every platform. It needs only
# the C compiler lyrac already does.
readonly MENUBAR="$ROOT/bindings/menubar"
mkdir -p "$OUT/lib"
if [ "$(uname -s)" = Darwin ]; then
  "${LYRA_CC:-clang}" -O2 -fobjc-arc -fmodules -c "$MENUBAR/menubar.m" -o "$OUT/lib/menubar.o"
else
  "${LYRA_CC:-clang}" -O2 -std=c11 -c "$MENUBAR/menubar_stub.c" -o "$OUT/lib/menubar.o"
fi
rm -f "$OUT/lib/liblyra-menubar.a"
ar rcs "$OUT/lib/liblyra-menubar.a" "$OUT/lib/menubar.o"
rm -f "$OUT/lib/menubar.o"

# **The C half of `bindings.pty`** (`pty.c`), likewise: a program started on a
# pseudo-terminal, for a terminal emulator. Plain POSIX, the same source on macOS and Linux.
"${LYRA_CC:-clang}" -O2 -std=c11 -c "$ROOT/bindings/pty/pty.c" -o "$OUT/lib/pty.o"
rm -f "$OUT/lib/liblyra-pty.a"
ar rcs "$OUT/lib/liblyra-pty.a" "$OUT/lib/pty.o"
rm -f "$OUT/lib/pty.o"

# **The C half of `bindings.wake`** (`wake.c`): a thread waking an SDL program's event wait
# when a file descriptor has data — `ui.app`'s `Readable`. Plain POSIX threads; SDL's two
# functions resolve when the program links SDL3, so it builds with no SDL here.
"${LYRA_CC:-clang}" -O2 -std=c11 -c "$ROOT/bindings/wake/wake.c" -o "$OUT/lib/wake.o"
rm -f "$OUT/lib/liblyra-wake.a"
ar rcs "$OUT/lib/liblyra-wake.a" "$OUT/lib/wake.o"
rm -f "$OUT/lib/wake.o"

# **The C half of `bindings.hittest`** (`hittest.c`): SDL's hit test answered from the areas a
# window drawing its own title bar says move it — `ui.app`'s `DrawnTitleBar`. SDL's three
# functions resolve when the program links SDL3, so it builds with no SDL here, as the wake does.
"${LYRA_CC:-clang}" -O2 -std=c11 -c "$ROOT/bindings/hittest/hittest.c" -o "$OUT/lib/hittest.o"
rm -f "$OUT/lib/liblyra-hittest.a"
ar rcs "$OUT/lib/liblyra-hittest.a" "$OUT/lib/hittest.o"
rm -f "$OUT/lib/hittest.o"

# **The C half of `bindings.dialog`** (`dialog.c`): SDL's open and save dialogs, their answers
# queued and the loop's wait woken — `ui.app`'s `ChooseFile`. POSIX threads' mutex and SDL's
# functions resolved when the program links SDL3, as the wake's are.
"${LYRA_CC:-clang}" -O2 -std=c11 -c "$ROOT/bindings/dialog/dialog.c" -o "$OUT/lib/dialog.o"
rm -f "$OUT/lib/liblyra-dialog.a"
ar rcs "$OUT/lib/liblyra-dialog.a" "$OUT/lib/dialog.o"
rm -f "$OUT/lib/dialog.o"
# **The C half of `bindings.worker`** (`worker.c`): a `ui` program's files read and written on a
# thread each, their answers queued and the wait woken; a bare C compiler builds it, as the
# dialog's, and every `ui.sdl3` program links it.
"${LYRA_CC:-clang}" -O2 -std=c11 -c "$ROOT/bindings/worker/worker.c" -o "$OUT/lib/worker.o"
rm -f "$OUT/lib/liblyra-worker.a"
ar rcs "$OUT/lib/liblyra-worker.a" "$OUT/lib/worker.o"
rm -f "$OUT/lib/worker.o"

# **The C half of `bindings.audio`** (`audio.c`): MP3, FLAC, Ogg Vorbis and WAV decoded, the
# four vendored public-domain decoders beside it (`NOTICE.md`) — what a modern game's tracks
# play through (`std.game.track`) and what Vega imports them with. Also for iOS and its
# Simulator where their SDKs and SDL3 are (`lib/<platform>/`, `tools/sdl3-ios.sh`): a game
# built for one links it from there.
"${LYRA_CC:-clang}" -O2 -std=c11 -c "$ROOT/bindings/audio/audio.c" -o "$OUT/lib/audio.o"
rm -f "$OUT/lib/liblyra-audio.a"
ar rcs "$OUT/lib/liblyra-audio.a" "$OUT/lib/audio.o"
rm -f "$OUT/lib/audio.o"
if [[ "$(uname)" == "Darwin" ]]; then
  for pair in "ios:iphoneos:arm64-apple-ios17.0" "ios-simulator:iphonesimulator:arm64-apple-ios17.0-simulator"; do
    IFS=: read -r platform sdk triple <<<"$pair"
    [[ -d "$OUT/lib/$platform/lib" ]] || continue
    sysroot="$(xcrun --sdk "$sdk" --show-sdk-path 2>/dev/null)" || continue
    clang -O2 -std=c11 -target "$triple" -isysroot "$sysroot" -c "$ROOT/bindings/audio/audio.c" -o "$OUT/lib/$platform/audio.o"
    rm -f "$OUT/lib/$platform/lib/liblyra-audio.a"
    ar rcs "$OUT/lib/$platform/lib/liblyra-audio.a" "$OUT/lib/$platform/audio.o"
    rm -f "$OUT/lib/$platform/audio.o"
  done
  # And for Linux where `tools/sdl3-linux.sh` has built its SDL3, by `zig cc` for the glibc
  # lyrac links against (platform.go's `glibcVersion`) — archived by `zig ar`: the Mac's `ar`
  # gives ELF objects no symbol table.
  for pair in "linux-arm64:aarch64-linux-gnu.2.36" "linux-x86_64:x86_64-linux-gnu.2.36"; do
    IFS=: read -r platform triple <<<"$pair"
    [[ -d "$OUT/lib/$platform/lib" ]] || continue
    zig="${LYRA_ZIG:-zig}"
    command -v "$zig" >/dev/null 2>&1 || continue
    "$zig" cc -O2 -std=c11 -target "$triple" -c "$ROOT/bindings/audio/audio.c" -o "$OUT/lib/$platform/audio.o"
    rm -f "$OUT/lib/$platform/lib/liblyra-audio.a"
    "$zig" ar rcs "$OUT/lib/$platform/lib/liblyra-audio.a" "$OUT/lib/$platform/audio.o"
    rm -f "$OUT/lib/$platform/audio.o"
  done
fi

# **lyrafmt is built when it can be**, and skipped with a note when it cannot. The
# formatter is a Lyra program that links the tree-sitter runtime and the grammar
# (examples/lyrafmt/libs.sh), so it needs a C compiler, `libtree-sitter` and the sibling
# tree-sitter-lyra checkout — none of which the compiler itself needs. Skipping keeps
# `./build.sh` working on a machine that has none of them.
#
# It lands **beside `lyra-lsp`**, which is where the language server looks for it after
# `$LYRA_FMT` and `$PATH`: that is what gives both editor extensions `Format Document`
# without either of them knowing the formatter exists.
fmt_note='(skipped lyrafmt)'
if [ -f "$ROOT/../tree-sitter-lyra/src/parser.c" ] && pkg-config --exists tree-sitter 2>/dev/null; then
  if "$ROOT/examples/lyrafmt/libs.sh" >/dev/null 2>&1 &&
    LIBRARY_PATH="$OUT/lib:$(pkg-config --variable=libdir tree-sitter)" \
      "$OUT/lyrac" build -o "$OUT/lyrafmt" "$ROOT/examples/lyrafmt/lyrafmt.lyra" >/dev/null 2>&1; then
    fmt_note='and lyrafmt'
  else
    fmt_note='(lyrafmt failed to build)'
  fi
fi

# **lui**, the markup generator for `bindings.imgui.ui` (tools/lui), beside lyrac: a Lyra
# program over std alone, so it builds wherever lyrac can link anything.
if "$OUT/lyrac" build -o "$OUT/lui" "$ROOT/tools/lui/lui.lyra" >/dev/null 2>&1; then
  lui_note='lui'
else
  lui_note='(lui failed to build)'
fi

# **The C half of `bindings.imgui`**, into `build/lib/liblyra-imgui.a`, when it can be —
# the lyrafmt rule again. It downloads a pinned Dear ImGui and dear_bindings on first
# use (`bindings/imgui/build.sh` has the pins and why), and needs SDL3; a machine
# offline or without SDL3 builds everything else and says why this was skipped.
if imgui_err=$("$ROOT/bindings/imgui/build.sh" "$OUT" 2>&1); then
  imgui_note='lib/liblyra-imgui.a'
else
  imgui_note="no liblyra-imgui.a (${imgui_err##*: })"
fi

# **The C half of `bindings.accesskit`**, into `build/lib/liblyra-accesskit.a`: a `ui`
# program's accessibility tree handed to AccessKit's macOS adapter, AccessKit's prebuilt
# static library (pinned and downloaded once, `bindings/accesskit/build.sh`) merged in. Every
# `ui` program links it, so where it cannot be built — another platform, offline — it is a
# stub that does nothing, and the program runs unheard by assistive technology.
accesskit_note='lib/liblyra-accesskit.a'
if accesskit_err=$("$ROOT/bindings/accesskit/build.sh" "$OUT" 2>&1); then
  :
else
  accesskit_note="a stub liblyra-accesskit.a (${accesskit_err##*: })"
fi

# **The C half of `bindings.gpu`**, into `build/lib/liblyra-gpu.a`: `ui.gpu`'s renderer over
# SDL3's GPU API, its shaders tools/shaders.sh's committed SPIR-V and MSL
# (`bindings/gpu/build.sh`). Every `ui` program links it; without SDL3 it is a stub, and
# `ui.gpu` draws with SDL's 2D renderer, as it does on a machine with no Vulkan or Metal.
gpu_note='lib/liblyra-gpu.a'
if gpu_err=$("$ROOT/bindings/gpu/build.sh" "$OUT" 2>&1); then
  :
else
  gpu_note="a stub liblyra-gpu.a (${gpu_err##*: })"
fi

# **The C half of `bindings.gpu3d`**, into `build/lib/liblyra-gpu3d.a`: meshes drawn lit over
# SDL3's GPU API, from the same shader toolchain's committed output (`bindings/gpu3d/build.sh`);
# a stub without SDL3.
gpu3d_note='lib/liblyra-gpu3d.a'
if gpu3d_err=$("$ROOT/bindings/gpu3d/build.sh" "$OUT" 2>&1); then
  :
else
  gpu3d_note="a stub liblyra-gpu3d.a (${gpu3d_err##*: })"
fi

# **The C++ half of `bindings.draco`**, into `build/lib/liblyra-draco.{dylib,so}`: Draco mesh
# decoding for glTF's KHR_draco_mesh_compression (`bindings/draco/build.sh`); a stub archive
# without Draco installed.
draco_note='lib/liblyra-draco'
if draco_err=$("$ROOT/bindings/draco/build.sh" "$OUT" 2>&1); then
  :
else
  draco_note="a stub liblyra-draco.a (${draco_err##*: })"
fi

printf 'built %s/{lyrac,lyra-lsp} %s, %s, lib/liblyra-{menubar,pty,wake,hittest,dialog,worker,audio}.a, %s, %s, %s, %s and %s, with std -> ../std, bindings -> ../bindings, ui -> ../ui\n' "$OUT" "$fmt_note" "$lui_note" "$imgui_note" "$accesskit_note" "$gpu_note" "$gpu3d_note" "$draco_note"
