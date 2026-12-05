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
    for command in curl unzip sha256sum jq; do
        if ! command -v "$command" >/dev/null 2>&1; then
            "$PREFIX/bin/pkg" install -y curl unzip coreutils jq
            break
        fi
    done
fi
for command in curl unzip sha256sum jq; do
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
archive=cfpanel-$target.zip
tmp=$(mktemp -d "${TMPDIR:-/tmp}/cfpanel-install.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
valid_version() {
    printf '%s\n' "$1" | LC_ALL=C awk 'NR == 1 && /^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$/ {ok=1} END {exit !(ok && NR == 1)}'
}
endpoint=latest
if [ -n "$version" ]; then
    valid_version "$version" || fail 'Invalid release version.'
    endpoint=tags/$version
fi
curl -fLsS --proto '=https' --proto-redir '=https' --connect-timeout 5 --max-time 20 --max-filesize 2097152 \
    -H 'Accept: application/vnd.github+json' -H 'User-Agent: CFPanel-Installer' \
    "https://api.github.com/repos/liyw0205/cfpanel/releases/$endpoint" -o "$tmp/release.json" || fail 'Cannot read official Release metadata.'
metadata=$(jq -er --arg asset "$archive" '
    select(.draft == false) |
    [.assets[] | select(.name == $asset)] as $assets |
    select(($assets | length) == 1 and (.tag_name | type) == "string" and
        ($assets[0].digest | type) == "string" and ($assets[0].size | type) == "number" and (.prerelease | type) == "boolean") |
    [.tag_name, $assets[0].digest, $assets[0].size, .prerelease] | @tsv
' "$tmp/release.json") || fail 'Release has no unique installable asset.'
IFS="$(printf '\t')" read -r tag digest size prerelease <<EOF
$metadata
EOF
valid_version "$tag" || fail 'Invalid release version.'
[ -n "$version" ] || [ "$prerelease" = false ] || fail 'A stable Release is required.'
[ -z "$version" ] || [ "$tag" = "$version" ] || fail 'Release version mismatch.'
version=$tag
case "$digest" in sha256:*) digest=${digest#sha256:} ;; *) fail 'Official SHA-256 digest is missing.' ;; esac
[ "${#digest}" -eq 64 ] || fail 'Invalid official SHA-256 digest.'
case "$digest" in *[!0-9a-fA-F]*) fail 'Invalid official SHA-256 digest.' ;; esac
digest=$(printf '%s' "$digest" | tr 'A-F' 'a-f')
case "$size" in ''|*[!0-9]*) fail 'Invalid official archive size.' ;; esac
[ "$size" -gt 0 ] && [ "$size" -le 100663296 ] || fail 'Official archive exceeds size limit.'

sources='direct gh-proxy ghfast ghproxy-net ghproxy-icu ghproxy-imciel'
source_url() {
    case "$1" in
        direct) printf '%s' "$repo/releases/download/$version/$2" ;;
        gh-proxy) printf 'https://gh-proxy.com/%s/releases/download/%s/%s' "$repo" "$version" "$2" ;;
        ghfast) printf 'https://ghfast.top/%s/releases/download/%s/%s' "$repo" "$version" "$2" ;;
        ghproxy-net) printf 'https://ghproxy.net/%s/releases/download/%s/%s' "$repo" "$version" "$2" ;;
        ghproxy-icu) printf 'https://ghproxy.icu/%s/releases/download/%s/%s' "$repo" "$version" "$2" ;;
        ghproxy-imciel) printf 'https://ghproxy.imciel.com/%s/releases/download/%s/%s' "$repo" "$version" "$2" ;;
        *) return 1 ;;
    esac
}
probe() {
    source=$1
    latency=$(curl -fLsS --proto '=https' --proto-redir '=https' --connect-timeout 3 --max-time 5 --max-filesize 256 \
        -w '%{time_total}' "$(source_url "$source" "$archive.sha256")" -o "$tmp/probe-$source" 2>/dev/null) || return 0
    read -r probe_digest filename < "$tmp/probe-$source" || return 0
    [ "$filename" = "$archive" ] && [ "$(printf '%s' "$probe_digest" | tr 'A-F' 'a-f')" = "$digest" ] || return 0
    printf '%s %s\n' "$latency" "$source" > "$tmp/rank-$source"
}
printf '正在检测下载源：CFPanel %s (%s)\n' "$version" "$target"
for source in $sources; do probe "$source" & done
wait
for source in $sources; do
    if [ -f "$tmp/rank-$source" ]; then
        read -r latency name < "$tmp/rank-$source"
        LC_ALL=C awk -v name="$name" -v seconds="$latency" 'BEGIN {printf "%s: %.0f ms\n", name, seconds * 1000}'
    else
        printf '%s: 不可用\n' "$source"
    fi
done
for source in $sources; do
    if [ -f "$tmp/rank-$source" ]; then cat "$tmp/rank-$source"; fi
done | LC_ALL=C sort -n > "$tmp/ranked"
installed=false
while read -r latency source; do
    printf '下载源：%s\n' "$source"
    if curl -fLsS --proto '=https' --proto-redir '=https' --connect-timeout 5 --max-time 180 --max-filesize "$size" \
        "$(source_url "$source" "$archive")" -o "$tmp/$archive"; then
        actual=$(sha256sum "$tmp/$archive")
        if [ "${actual%% *}" = "$digest" ] && [ "$(wc -c < "$tmp/$archive" | tr -d ' ')" -eq "$size" ]; then installed=true; break; fi
        printf '%s\n' 'SHA-256 校验失败，尝试下一个下载源。' >&2
    else
        printf '%s\n' '下载失败，尝试下一个下载源。' >&2
    fi
    rm -f "$tmp/$archive"
done < "$tmp/ranked"
[ "$installed" = true ] || fail 'All download sources failed; nothing was installed.'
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
