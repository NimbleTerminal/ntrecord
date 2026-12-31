#!/bin/sh
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
. "$root/scripts/native-common.sh"
tools="$deps/tools"
mkdir -p "$tools/bin"
need tar
need make
# cgo and pkgconf still need the platform's C compiler and SDK/libc headers.
need cc

if [ -n "${ZIG:-}" ]; then
    need "$ZIG"
    [ "$("$ZIG" version)" = "$zig_version" ] || fail "ZIG must point to Zig $zig_version. Unset ZIG to use the project-local toolchain."
else
    case "$(uname -s)-$(uname -m)" in
        Darwin-arm64|Darwin-aarch64)
            target=aarch64-macos
            zig_sha256=75f1bc7a1e9852f17ec9a0c1895f767c4ec56d46bc8a834920eece1d0359dd8d ;;
        Darwin-x86_64)
            target=x86_64-macos
            zig_sha256=9af07b20319fbd0c92ee46ad23e81d6a782b1aaea2cfb8dcbff35f1d2c7ddbb7 ;;
        Linux-aarch64|Linux-arm64)
            target=aarch64-linux
            zig_sha256=a1546d5646eb184437918d6635ca6b762a0e889eac09cef720ee7a1ed3fe7795 ;;
        Linux-x86_64)
            target=x86_64-linux
            zig_sha256=3581863e3cbcfd0fce0efc682ce7e9e93da96668a977791d356a26d2a7e9b17a ;;
        *) fail 'Automatic Zig setup supports macOS/Linux amd64/arm64. Set ZIG to an existing Zig 0.17.1 executable on other hosts.' ;;
    esac
    zig_name="zig-$target-$zig_version"
    if [ ! -x "$tools/$zig_name/zig" ]; then
        download "https://ziglang.org/download/$zig_version/$zig_name.tar.xz" "$zig_name.tar.xz" "$zig_sha256"
        unpack=$(mktemp -d "$tools/.zig-unpack.XXXXXX")
        tar -xf "$archive" -C "$unpack"
        mv "$unpack/$zig_name" "$tools/$zig_name"
        rmdir "$unpack"
    fi
    ln -sfn "../$zig_name/zig" "$tools/bin/zig"
fi

if [ ! -x "$tools/bin/pkgconf" ] || [ "$("$tools/bin/pkgconf" --version)" != "$pkgconf_version" ]; then
    download "https://distfiles.dereferenced.org/pkgconf/pkgconf-$pkgconf_version.tar.xz" "pkgconf-$pkgconf_version.tar.xz" "$pkgconf_sha256"
    work=$(mktemp -d "$tools/.pkgconf-build.XXXXXX")
    tar -xf "$archive" -C "$work"
    printf 'Building project-local pkgconf %s (log: %s/pkgconf-build.log)\n' "$pkgconf_version" "$tools"
    if ! (
        cd "$work/pkgconf-$pkgconf_version"
        ./configure --disable-shared --prefix="$tools" &&
        make -j4 &&
        make install
    ) >"$tools/pkgconf-build.log" 2>&1; then
        cat "$tools/pkgconf-build.log" >&2
        fail 'pkgconf build failed; check the C compiler and platform SDK installation.'
    fi
fi
