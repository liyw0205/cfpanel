#!/bin/sh
set -eu
umask 077

repo=https://github.com/liyw0205/cfpanel
install_dir=${CFPANEL_INSTALL_DIR:-"$HOME/.local/share/cfpanel"}
version=${CFPANEL_VERSION:-}
fail() { printf '%s\n' "$*" >&2; exit 1; }

case "$install_dir" in /*) ;; *) fail 'CFPANEL_INSTALL_DIR must be absolute.' ;; esac
case "$install_dir" in /) fail 'Refusing to install into /.' ;; esac
os=$(uname -s)
arch=$(uname -m)
if [ -n "${PREFIX:-}" ] && [ -x "$PREFIX/bin/pkg" ]; then
    os=Android
    for command in curl unzip sha256sum; do
        if ! command -v "$command" >/dev/null 2>&1; then
            "$PREFIX/bin/pkg" install -y curl unzip coreutils
            break
        fi
    done
fi
for command in curl unzip sha256sum; do
    command -v "$command" >/dev/null 2>&1 || fail "Missing dependency: $command"
done
case "$os/$arch" in
    Linux/x86_64) target=linux-amd64 ;;
    Linux/aarch64|Linux/arm64) target=linux-arm64 ;;
    Linux/armv7l) target=linux-armv7 ;;
    Linux/i386|Linux/i686) target=linux-386 ;;
    Android/aarch64|Android/arm64) target=android-arm64 ;;
    *) fail "Unsupported system: $os/$arch" ;;
esac
if [ -z "$version" ]; then
    latest=$(curl -fLsSI --proto '=https' --proto-redir '=https' --connect-timeout 10 --max-time 30 -o /dev/null -w '%{url_effective}' "$repo/releases/latest")
    version=${latest##*/}
    [ "$latest" = "$repo/releases/tag/$version" ] || fail 'Cannot resolve the latest stable Release.'
fi
printf '%s\n' "$version" | LC_ALL=C awk '/^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$/ {ok=1} END {exit !ok}' || fail 'Invalid release version.'

archive=cfpanel-$target.zip
tmp=$(mktemp -d "${TMPDIR:-/tmp}/cfpanel-install.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
download() {
    curl -fLsS --proto '=https' --proto-redir '=https' --connect-timeout 10 --max-time 180 --max-filesize 100663296 "$repo/releases/download/$version/$1" -o "$tmp/$1"
}
printf 'Downloading CFPanel %s (%s)\n' "$version" "$target"
download "$archive"
download "$archive.sha256"
read -r digest filename < "$tmp/$archive.sha256"
[ "$filename" = "$archive" ] || fail 'Checksum filename mismatch.'
[ "${#digest}" -eq 64 ] || fail 'Invalid SHA-256 checksum.'
case "$digest" in *[!0-9a-fA-F]*) fail 'Invalid SHA-256 checksum.' ;; esac
actual=$(sha256sum "$tmp/$archive")
[ "${actual%% *}" = "$digest" ] || fail 'SHA-256 mismatch; nothing was installed.'
entries=$(unzip -Z1 "$tmp/$archive" | LC_ALL=C sort)
expected=$(printf '%s\n' LICENSE README.md THIRD_PARTY_NOTICES.md VERSION bin/cfpanel | LC_ALL=C sort)
[ "$entries" = "$expected" ] || fail 'Unexpected installation package contents.'
unzip -q "$tmp/$archive" -d "$tmp/package"
for file in LICENSE README.md THIRD_PARTY_NOTICES.md VERSION bin/cfpanel; do
    [ -f "$tmp/package/$file" ] && [ ! -L "$tmp/package/$file" ] || fail 'Invalid installation package file.'
done
[ "$(tr -d '\r\n' < "$tmp/package/VERSION")" = "$version" ] || fail 'Package version mismatch.'
[ ! -L "$install_dir" ] && [ ! -L "$install_dir/bin" ] || fail 'Installation directory cannot be a symbolic link.'
mkdir -p "$install_dir/bin"
[ ! -L "$install_dir/bin/cfpanel" ] || fail 'Installed binary cannot be a symbolic link.'
if [ -e "$install_dir/bin/cfpanel" ]; then
    [ -f "$install_dir/bin/cfpanel" ] || fail 'Installed binary is not a regular file.'
fi
for file in LICENSE README.md THIRD_PARTY_NOTICES.md VERSION; do
    [ ! -L "$install_dir/$file" ] || fail 'Installed metadata cannot be a symbolic link.'
    if [ -e "$install_dir/$file" ]; then
        [ -f "$install_dir/$file" ] || fail 'Installed metadata is not a regular file.'
    fi
done
staged=$(mktemp "$install_dir/bin/.cfpanel-install.XXXXXXXX")
trap 'rm -rf "$tmp"; rm -f "$staged"' EXIT HUP INT TERM
cp "$tmp/package/bin/cfpanel" "$staged"
chmod 755 "$staged"
mv -f "$staged" "$install_dir/bin/cfpanel"
for file in LICENSE README.md THIRD_PARTY_NOTICES.md VERSION; do
    cp "$tmp/package/$file" "$install_dir/$file"
done
printf '\nInstalled: %s/bin/cfpanel\nData is preserved; the service was not started.\n' "$install_dir"
printf 'Start: "%s/bin/cfpanel" --data-dir "%s/data" start\n' "$install_dir" "$install_dir"
printf 'Web: http://127.0.0.1:19119\n'
