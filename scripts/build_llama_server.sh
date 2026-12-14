#!/usr/bin/env bash
# Builds the static llama.cpp server that Scene hooks downloads: one binary
# per Linux arch (ARCH=x64, the default, or ARCH=arm64) that runs on glibc
# and on musl (Stash's Docker image) alike.
# The result is attached to the GitHub release named in core/scenehooks.go
# (llamaServers), whose sha256 and size pin it. Rebuilding can give different
# bytes; a new build means a new release tag and a new pin.
#
# Needs zig 0.15.2 on PATH (or ZIG=...), curl, and cmake + ninja (or uvx).
set -euo pipefail

tag=${LLAMA_TAG:-b13132}
arch=${ARCH:-x64}
case "$arch" in
  # AVX2/FMA/F16C: any x86-64 CPU from about 2013 on.
  x64) target=x86_64-linux-musl processor=x86_64
    cpu=(-DGGML_AVX=ON -DGGML_AVX2=ON -DGGML_FMA=ON -DGGML_F16C=ON -DGGML_BMI2=ON) ;;
  # zig's generic aarch64: plain ARMv8-A with NEON, so a Raspberry Pi 4
  # runs it too.
  arm64) target=aarch64-linux-musl processor=aarch64 cpu=() ;;
  *) echo "ARCH must be x64 or arm64" >&2; exit 2 ;;
esac
zig=${ZIG:-zig}
work=${WORK:-$(mktemp -d)}
cmake=(cmake) ninja=ninja
command -v cmake >/dev/null || cmake=(uvx cmake)
command -v ninja >/dev/null || ninja="$(uvx --from ninja python -c 'import ninja, os; print(os.path.join(ninja.BIN_DIR, "ninja"))')"

mkdir -p "$work/bin"
cat > "$work/bin/zcc" <<SH
#!/bin/sh
exec $(command -v "$zig") cc -target $target "\$@"
SH
cat > "$work/bin/zcxx" <<SH
#!/bin/sh
exec $(command -v "$zig") c++ -target $target "\$@"
SH
chmod +x "$work/bin/zcc" "$work/bin/zcxx"

[ -d "$work/llama.cpp-$tag" ] || curl -fsSL "https://github.com/ggml-org/llama.cpp/archive/refs/tags/$tag.tar.gz" | tar -xz -C "$work"
# No OpenMP, no curl: the server only ever loads a local file.
"${cmake[@]}" -S "$work/llama.cpp-$tag" -B "$work/build-$arch" -G Ninja -DCMAKE_MAKE_PROGRAM="$ninja" \
  -DCMAKE_BUILD_TYPE=Release -DCMAKE_C_COMPILER="$work/bin/zcc" -DCMAKE_CXX_COMPILER="$work/bin/zcxx" \
  -DCMAKE_EXE_LINKER_FLAGS="-static -s" -DBUILD_SHARED_LIBS=OFF \
  -DCMAKE_SYSTEM_NAME=Linux -DCMAKE_SYSTEM_PROCESSOR="$processor" -DGGML_NATIVE=OFF "${cpu[@]}" \
  -DGGML_OPENMP=OFF -DLLAMA_CURL=OFF -DLLAMA_BUILD_TESTS=OFF -DLLAMA_BUILD_EXAMPLES=OFF -DLLAMA_BUILD_UI=OFF
"${cmake[@]}" --build "$work/build-$arch" --target llama-server
# Stripped at link time (-s): no host strip reads every arch.
cp "$work/build-$arch/bin/llama-server" "$work/llama-server-linux-$arch"
cp "$work/llama.cpp-$tag/LICENSE" "$work/llama.cpp-LICENSE"
sha256sum "$work/llama-server-linux-$arch"
stat -c '%s bytes' "$work/llama-server-linux-$arch"
