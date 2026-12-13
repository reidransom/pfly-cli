#!/bin/sh
# pfly installer for macOS and Linux.
#
#   curl -fsSL https://raw.githubusercontent.com/reidransom/pfly-cli/main/install.sh | sh
#
# Downloads the prebuilt pfly binary from GitHub Releases, verifies its SHA-256
# checksum against checksums.txt, and installs it into ~/.local/bin (or
# /usr/local/bin if ~/.local/bin cannot be created).
#
# Env overrides:
#   VERSION=v0.1.0      Pin a release tag (default: latest)
#   INSTALL_DIR=/path   Install directory (default: ~/.local/bin)
set -eu

pfly_install() (
    repo="https://github.com/reidransom/pfly-cli"
    binary="pfly"
    version="${VERSION:-${PFLY_VERSION:-}}"
    destination="${INSTALL_DIR:-${PFLY_INSTALL_DIR:-}}"

    say() { printf '%s-install: %s\n' "$binary" "$1" >&2; }
    fail() { say "error: $1"; exit 1; }

    while [ "$#" -gt 0 ]; do
        case "$1" in
            --version)
                [ "$#" -ge 2 ] || fail '--version requires a value'
                version=$2
                shift 2 ;;
            --version=*)
                version=${1#--version=}
                shift ;;
            --install-dir)
                [ "$#" -ge 2 ] || fail '--install-dir requires a value'
                destination=$2
                shift 2 ;;
            --install-dir=*)
                destination=${1#--install-dir=}
                shift ;;
            -h|--help)
                printf 'Usage: install.sh [--version vX.Y.Z] [--install-dir DIR]\n'
                exit 0 ;;
            *)
                fail "unknown option: $1" ;;
        esac
    done

    case "$(uname -s)" in
        Darwin) os=darwin ;;
        Linux)  os=linux ;;
        *) fail "unsupported OS '$(uname -s)'; pfly supports macOS and Linux" ;;
    esac

    case "$os:$(uname -m)" in
        *:x86_64|*:amd64)   arch=amd64 ;;
        *:arm64|*:aarch64)  arch=arm64 ;;
        linux:armv6*)       arch=armv6 ;;
        linux:armv7*|linux:armv8l) arch=armv7 ;;
        linux:riscv64)      arch=riscv64 ;;
        *) fail "unsupported architecture '$(uname -m)' on $os" ;;
    esac

    if command -v curl >/dev/null 2>&1; then
        download() {
            curl --disable --fail --silent --show-error --location \
                --proto '=https' --proto-redir '=https' "$@"
        }
        resolve_latest() {
            latest=$(download --output /dev/null --write-out '%{url_effective}' "$repo/releases/latest")
            case "$latest" in
                "$repo"/releases/tag/*) printf '%s\n' "${latest#"$repo"/releases/tag/}" ;;
                *) fail 'could not discover the latest published release' ;;
            esac
        }
    elif command -v wget >/dev/null 2>&1; then
        download() {
            out=""
            url=""
            while [ "$#" -gt 0 ]; do
                case "$1" in
                    --output) out=$2; shift 2 ;;
                    *) url=$1; shift ;;
                esac
            done
            wget --https-only -q -O "$out" "$url"
        }
        resolve_latest() {
            latest=$(wget --https-only --max-redirect=0 -S -O /dev/null "$repo/releases/latest" 2>&1 \
                | sed -n 's/^[[:space:]]*[Ll]ocation:[[:space:]]*//p' | head -n 1 | tr -d '\r')
            case "$latest" in
                "$repo"/releases/tag/*) printf '%s\n' "${latest#"$repo"/releases/tag/}" ;;
                *) fail 'could not discover the latest published release (set VERSION=vX.Y.Z)' ;;
            esac
        }
    else
        fail 'curl or wget is required'
    fi

    if command -v sha256sum >/dev/null 2>&1; then
        verify_sha256() { sha256sum -c - >/dev/null; }
    elif command -v shasum >/dev/null 2>&1; then
        verify_sha256() { shasum -a 256 -c - >/dev/null; }
    else
        fail 'sha256sum or shasum is required'
    fi

    if [ -z "$version" ]; then
        version=$(resolve_latest)
    fi
    case "$version" in v[0-9]*) ;; *) fail 'expected a version tag starting with v and a digit' ;; esac
    case "$version" in *[!A-Za-z0-9_.-]*) fail 'invalid version tag' ;; esac
    [ "${#version}" -le 128 ] || fail 'version tag exceeds 128 characters'

    if [ -z "$destination" ]; then
        if [ -n "${HOME:-}" ] && { [ -d "$HOME/.local/bin" ] || mkdir -p "$HOME/.local/bin" 2>/dev/null; }; then
            destination="$HOME/.local/bin"
        else
            destination="/usr/local/bin"
        fi
    fi
    case "$destination" in /*) ;; *) destination="$PWD/$destination" ;; esac

    work=$(mktemp -d)
    staging=""
    trap 'rm -rf "$work"; if [ -n "$staging" ]; then rm -f "$staging"; fi' 0
    trap 'exit 1' HUP INT TERM

    filename="${binary}-${os}-${arch}.tar.gz"
    base="${repo}/releases/download/${version}"
    say "downloading ${filename} (${version})"
    download --output "$work/archive.tar.gz" "${base}/${filename}"
    download --output "$work/checksums.txt" "${base}/checksums.txt"

    count=0
    expected=""
    while read -r hash name extra || [ -n "$hash$name$extra" ]; do
        case "$name" in
            "$filename"|"*$filename")
                [ -z "$extra" ] || fail 'invalid checksums.txt entry'
                case "$hash" in *[!0-9a-fA-F]*) fail 'invalid checksums.txt hash' ;; esac
                [ "${#hash}" -eq 64 ] || fail 'invalid checksums.txt hash'
                expected=$hash
                count=$((count + 1)) ;;
        esac
    done < "$work/checksums.txt"
    [ "$count" -eq 1 ] || fail "expected exactly one checksum for ${filename}"
    (cd "$work" && printf '%s  archive.tar.gz\n' "$expected" | verify_sha256) || fail 'SHA-256 verification failed'

    names=$(tar -tzf "$work/archive.tar.gz")
    [ "$names" = "$binary" ] || fail "archive must contain only ${binary}"
    details=$(LC_ALL=C tar -tvzf "$work/archive.tar.gz")
    case "$details" in -*) ;; *) fail "${binary} must be a regular file" ;; esac

    mkdir -p "$destination" || fail "could not create ${destination} (set INSTALL_DIR to a writable path)"
    [ -w "$destination" ] || fail "${destination} is not writable (set INSTALL_DIR to a writable path)"

    staging=$(mktemp "${destination}/.${binary}-XXXXXXXXXX")
    tar -xOzf "$work/archive.tar.gz" "$binary" > "$staging"
    [ -s "$staging" ] || fail "${binary} executable is empty"
    chmod 0755 "$staging"

    if [ "$os" = darwin ]; then
        [ ! -d "${destination}/${binary}" ] || [ -L "${destination}/${binary}" ] ||
            fail "${destination}/${binary} is a directory"
        mv -fh "$staging" "${destination}/${binary}"
    else
        mv -fT "$staging" "${destination}/${binary}"
    fi
    staging=""

    printf 'Installed %s %s to %s/%s\n' "$binary" "$version" "$destination" "$binary"
    case ":${PATH-}:" in
        *:"$destination":*) ;;
        *) printf 'Add %s to PATH to run %s.\n' "$destination" "$binary" ;;
    esac
)

pfly_install "$@"
