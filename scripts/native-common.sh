# Shared by the native setup scripts. The caller supplies the repository root.
zig_version=0.17.1
pkgconf_version=3.0.12
ghostty_revision=58deb5fb92503433c9da25047f9e7932b0ef1a2c
ghostty_sha256=586c5b87bff4e93322cb84e98f4144cd8c2832ced068234d7e032a53b3499cad
pkgconf_sha256=0f97be8a3e716e5fb8b9269dc66585a5904a51e85086c160d37d4d5f7cd1c2df
deps="$root/.deps"

fail() { printf '%s\n' "$*" >&2; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || fail "Required tool '$1' is missing. See docs/development.md (Build)."; }

verify_sha256() {
    if command -v sha256sum >/dev/null 2>&1; then
        actual=$(sha256sum "$1")
    elif command -v shasum >/dev/null 2>&1; then
        actual=$(shasum -a 256 "$1")
    else
        fail 'A SHA-256 tool is required: sha256sum (Linux) or shasum (macOS).'
    fi
    actual=${actual%% *}
    [ "$actual" = "$2" ] || fail "SHA-256 mismatch for $1; refusing to extract it."
}

# Cache only verified archives. A failed/interrupted download is never used.
download() {
    archive="$deps/downloads/$2"
    mkdir -p "$deps/downloads"
    if [ ! -f "$archive" ]; then
        need curl
        printf 'Downloading %s\n' "$2"
        curl --fail --silent --show-error --location --retry 3 --connect-timeout 30 "$1" -o "$archive.part"
        verify_sha256 "$archive.part" "$3"
        mv "$archive.part" "$archive"
    else
        verify_sha256 "$archive" "$3"
    fi
}
