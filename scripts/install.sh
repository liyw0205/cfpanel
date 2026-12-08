#!/bin/sh
set -eu
umask 077

repo=https://github.com/liyw0205/cfpanel
install_dir=${CFPANEL_INSTALL_DIR:-}
if [ -z "$install_dir" ]; then
    if [ -x "$HOME/.local/share/cfpanel/bin/cfpanel" ] || [ -d "$HOME/.local/share/cfpanel/data" ]; then
        install_dir="$HOME/.local/share/cfpanel"
    elif [ "$(id -u)" -eq 0 ] && [ -z "${PREFIX:-}" ]; then
        install_dir=/usr/local/lib/cfpanel
    else
        install_dir="$HOME/.local/lib/cfpanel"
    fi
fi
version=${CFPANEL_VERSION:-}
fail() { printf '%s\n' "$*" >&2; exit 1; }
action=${1:-install}
[ "$#" -le 1 ] || fail 'Usage: install.sh [install|update|uninstall|repair-updates]'
case "$action" in install|update|uninstall|repair-updates) ;; *) fail 'Usage: install.sh [install|update|uninstall|repair-updates]' ;; esac

case "$install_dir" in /*) ;; *) fail 'CFPANEL_INSTALL_DIR must be absolute.' ;; esac
[ ! -L "$install_dir" ] || fail 'Installation directory cannot be a symbolic link.'
if [ -d "$install_dir" ]; then install_dir=$(CDPATH= cd "$install_dir" && pwd -P); fi
case "$install_dir" in /) fail 'Refusing to install into /.' ;; esac
os=$(uname -s)
arch=$(uname -m)
if [ -n "${PREFIX:-}" ] && [ -x "$PREFIX/bin/pkg" ]; then
    os=Android
fi
case "$os/$arch" in
    Linux/x86_64) target=linux-amd64 ;;
    Linux/aarch64|Linux/arm64) target=linux-arm64 ;;
    Linux/armv7l) target=linux-armv7 ;;
    Linux/i386|Linux/i686) target=linux-386 ;;
    Android/aarch64|Android/arm64) target=android-arm64 ;;
    *) fail "Unsupported system: $os/$arch" ;;
esac
bin_dir=${CFPANEL_BIN_DIR:-}
if [ -z "$bin_dir" ]; then
    if [ "$os" = Android ]; then
        bin_dir="$PREFIX/bin"
    elif [ "$(id -u)" -eq 0 ]; then
        bin_dir=/usr/local/bin
    else
        bin_dir="$HOME/.local/bin"
    fi
fi
case "$bin_dir" in /*) ;; *) fail 'CFPANEL_BIN_DIR must be absolute.' ;; esac
case "$bin_dir" in /) fail 'Refusing to install the command into /.' ;; esac
binary="$install_dir/bin/cfpanel"
command_path="$bin_dir/cfpanel"
data_dir=${CFPANEL_DATA_DIR:-}
if [ -z "$data_dir" ]; then
    if [ -e "$install_dir/DATA_DIR" ] || [ -L "$install_dir/DATA_DIR" ]; then
        [ -f "$install_dir/DATA_DIR" ] && [ ! -L "$install_dir/DATA_DIR" ] || fail 'Invalid DATA_DIR installation record.'
        data_dir=$(cat "$install_dir/DATA_DIR")
    elif [ -d "$install_dir/data" ]; then
        data_dir="$install_dir/data"
        printf '保留旧数据目录：%s；迁移前请停止并备份。\n' "$data_dir"
    elif [ -f "$PWD/.cfpanel/config.json" ]; then
        data_dir="$PWD/.cfpanel"
        printf '保留旧数据目录：%s；迁移前请停止并备份。\n' "$data_dir"
    elif [ "$os" = Linux ] && [ "$(id -u)" -eq 0 ]; then
        data_dir=/var/lib/cfpanel
    else
        data_base=${XDG_DATA_HOME:-"$HOME/.local/share"}
        case "$data_base" in /*) ;; *) data_base="$HOME/.local/share" ;; esac
        data_dir="$data_base/cfpanel"
    fi
fi
case "$data_dir" in /*) ;; *) fail 'CFPANEL_DATA_DIR must be absolute.' ;; esac
newline='
'
carriage=$(printf '\r')
case "$data_dir" in *"$newline"*|*"$carriage"*) fail 'CFPANEL_DATA_DIR must not contain line breaks.' ;; esac
case "$data_dir" in /) fail 'Refusing to use / as the data directory.' ;; esac
[ ! -L "$data_dir" ] || fail 'Data directory cannot be a symbolic link.'
if [ -d "$data_dir" ]; then data_dir=$(CDPATH= cd "$data_dir" && pwd -P); fi

check_install_files() {
    for directory in "$install_dir" "$install_dir/bin"; do
        [ ! -L "$directory" ] || fail 'Installation directory cannot be a symbolic link.'
        if [ -e "$directory" ]; then [ -d "$directory" ] || fail 'Installation path is not a directory.'; fi
    done
    for file in "$binary" "$install_dir/LICENSE" "$install_dir/README.md" "$install_dir/THIRD_PARTY_NOTICES.md" "$install_dir/VERSION" "$install_dir/DATA_DIR"; do
        [ ! -L "$file" ] || fail 'Installed files cannot be symbolic links.'
        if [ -e "$file" ]; then [ -f "$file" ] || fail 'Installed files must be regular files.'; fi
    done
}
stop_panel() {
    if [ -e "$data_dir/instance.json" ] || [ -L "$data_dir/instance.json" ]; then
        [ -x "$binary" ] || fail 'Cannot verify or stop the recorded panel without its executable.'
        printf 'Stopping CFPanel in %s\n' "$data_dir"
        "$binary" --data-dir "$data_dir" stop || fail 'Cannot stop or verify the recorded panel; nothing was replaced or removed.'
        [ ! -e "$data_dir/instance.json" ] && [ ! -L "$data_dir/instance.json" ] || fail 'Panel stop was not confirmed.'
    fi
}
check_install_files
if [ "$action" = uninstall ]; then
    if [ "$os" = Linux ] && [ -f "$data_dir/panel-service.json" ]; then
        "$binary" --data-dir "$data_dir" service uninstall || fail 'Cannot remove registered panel service; program and data preserved.'
    fi
    stop_panel
    if [ "$command_path" != "$binary" ]; then
        if [ -L "$command_path" ] && [ "$(readlink "$command_path")" = "$binary" ]; then
            rm -f "$command_path"
        elif [ -e "$command_path" ] || [ -L "$command_path" ]; then
            printf 'Unrelated command preserved: %s\n' "$command_path"
        fi
    fi
    rm -f "$binary" "$install_dir/LICENSE" "$install_dir/README.md" "$install_dir/THIRD_PARTY_NOTICES.md" "$install_dir/VERSION" "$install_dir/DATA_DIR"
    rmdir "$install_dir/bin" 2>/dev/null || :
    rmdir "$install_dir" 2>/dev/null || :
    printf 'CFPanel uninstalled. Data and credentials preserved: %s\ncloudflared was not removed.\n' "$data_dir"
    exit 0
fi
if [ "$action" = update ] || [ "$action" = repair-updates ]; then
    [ -f "$binary" ] && [ -x "$binary" ] || fail 'CFPanel is not installed; use install first.'
fi
if [ "$os" = Android ]; then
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
if [ "$action" = repair-updates ]; then
    was_running=false
    if [ -f "$data_dir/instance.json" ]; then was_running=true; fi
    stop_panel
    chmod 700 "$tmp/package/bin/cfpanel"
    repair_status=0
    "$tmp/package/bin/cfpanel" --data-dir "$data_dir" update-backups archive || repair_status=$?
    if [ "$was_running" = true ]; then "$binary" --data-dir "$data_dir" start || fail 'Cannot restart old CFPanel after archiving; start it manually.'; fi
    [ "$repair_status" -eq 0 ] || fail 'Backups were preserved; complete pending recovery before retrying.'
    printf '旧版本未替换，更新备份已本地归档。现在可以返回面板再次更新。\n'
    exit 0
fi
check_install_files
mkdir -p "$install_dir/bin"
if [ "$command_path" != "$binary" ]; then
    [ ! -L "$bin_dir" ] || fail 'Command directory cannot be a symbolic link.'
    if [ -L "$command_path" ]; then
        [ "$(readlink "$command_path")" = "$binary" ] || fail "Command already points to another installation: $command_path"
    elif [ -e "$command_path" ]; then
        fail "Refusing to replace an unrelated command: $command_path"
    fi
    mkdir -p "$bin_dir"
fi
staged=$(mktemp "$install_dir/bin/.cfpanel-install.XXXXXXXX")
command_staged=''
trap 'rm -rf "$tmp"; rm -f "$staged"; if [ -n "$command_staged" ]; then rm -f "$command_staged"; fi' EXIT HUP INT TERM
if [ "$command_path" != "$binary" ]; then
    command_staged=$(mktemp "$bin_dir/.cfpanel-command.XXXXXXXX")
    rm -f "$command_staged"
    ln -s "$binary" "$command_staged"
fi
cp "$tmp/package/bin/cfpanel" "$staged"
chmod 755 "$staged"
was_running=false
if [ -f "$data_dir/instance.json" ]; then was_running=true; fi
stop_panel
mv -f "$staged" "$binary"
for file in LICENSE README.md THIRD_PARTY_NOTICES.md VERSION; do
    cp "$tmp/package/$file" "$install_dir/$file"
done
if [ -n "$command_staged" ]; then
    mv -f "$command_staged" "$command_path"
fi
printf '%s\n' "$data_dir" > "$install_dir/DATA_DIR"
registered=false
if [ "$os" = Linux ] && command -v systemctl >/dev/null 2>&1; then
    if "$binary" --data-dir "$data_dir" service install; then
        registered=true
        printf '已注册 Linux 面板 systemd 服务；自启可在前端设置中开关。\n'
    else
        printf 'systemd 注册/启用未完成，请检查本机权限或 linger；仍可手动启动。\n' >&2
        if [ -f "$data_dir/panel-service.json" ]; then registered=true; fi
    fi
fi
if [ "$os" = Linux ] && [ "$registered" = true ] && [ "$was_running" = true ]; then
    "$binary" --data-dir "$data_dir" start || fail 'Program updated, but restarting its systemd service failed; inspect the service on this host.'
fi
printf '\nInstalled: %s/bin/cfpanel\nData: %s\n' "$install_dir" "$data_dir"
if [ "$was_running" = false ] || [ "$registered" = false ]; then printf '数据已保留，按下方命令启动。\n'; fi
printf 'Command: %s\n' "$command_path"
case ":$PATH:" in
    *":$bin_dir:"*) ;;
    *) printf 'Add this directory to PATH to use cfpanel: %s\n' "$bin_dir" ;;
esac
printf 'Start: "%s" --data-dir "%s" start\n' "$command_path" "$data_dir"
printf 'Default listen: 0.0.0.0:19119\nWeb: http://<server-ip>:19119\n'
