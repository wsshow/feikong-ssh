#!/bin/sh
# fkssh installer for Linux and macOS.
set -eu

fail() { printf '%s错误%s  %s\n' "$red" "$reset" "$*" >&2; exit 1; }
step() { printf '%s[%s/3]%s %s\n' "$accent" "$1" "$reset" "$2"; }
download() {
    display=--silent
    if [ "$1" != SHA256SUMS ] && [ -t 1 ] && [ -t 2 ] && [ "${TERM:-}" != dumb ]; then
        display=--progress-bar
    fi
    curl -fSL "$display" --proto '=https' --proto-redir '=https' --retry 2 -o "$2" "$base/$1" ||
        fail "无法下载 $1，请确认 GitHub 上已有对应 Release 并检查网络。"
}

install_fkssh() {
    accent='' green='' red='' reset=''
    if [ -t 1 ] && [ -t 2 ] && [ "${TERM:-}" != dumb ] && [ -z "${NO_COLOR:-}" ]; then
        accent=$(printf '\033[1;36m')
        green=$(printf '\033[1;32m')
        red=$(printf '\033[1;31m')
        reset=$(printf '\033[0m')
    fi
    printf '\n%sfkssh%s · 一键安装\n\n' "$accent" "$reset"
    case $(uname -s) in
        Linux) os=linux ;; Darwin) os=darwin ;; *) fail "支持 Linux 和 macOS，Windows 请使用 install.ps1。" ;;
    esac
    case $(uname -m) in
        x86_64|amd64) arch=amd64 ;; arm64|aarch64) arch=arm64 ;; *) fail "暂不支持 $(uname -m) 架构。" ;;
    esac
    version=${FKSSH_VERSION:-latest}
    base=https://github.com/wsshow/feikong-ssh/releases
    case "$version" in
        latest) base="$base/latest/download" ;;
        *) printf '%s\n' "$version" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$' ||
               fail "FKSSH_VERSION 应为版本标签，例如 v1.2.3。"
           base="$base/download/$version" ;;
    esac
    dir=${FKSSH_INSTALL_DIR:-"$HOME/.fkccs/bin"}
    case "$dir" in /*) ;; *) fail "安装目录必须是绝对路径。" ;; esac
    [ ! -d "$dir/fkssh" ] || fail "$dir/fkssh 已被目录占用。"
    command -v curl >/dev/null || fail "需要 curl 来下载发布文件。"
    if [ -z "${https_proxy:-}${HTTPS_PROXY:-}${all_proxy:-}${ALL_PROXY:-}" ]; then
        https_proxy=${http_proxy:-${HTTP_PROXY:-}}
        export https_proxy
    fi
    command -v unzip >/dev/null || fail "需要 unzip 来解压安装包。"
    if command -v sha256sum >/dev/null; then hash=sha256sum
    elif command -v shasum >/dev/null; then hash=shasum
    else fail "需要 sha256sum 或 shasum 来校验下载文件。"; fi

    mkdir -p "$dir" || fail "无法创建安装目录 $dir。"
    tmp=$(mktemp -d "$dir/.fkssh.XXXXXXXX") || fail "安装目录不可写：$dir"
    trap 'rm -rf "$tmp"' EXIT
    trap 'exit 1' HUP INT TERM
    asset=fkssh-$os-$arch.zip
    payload="$tmp/$asset"
    step 1 "下载 $asset  ($version)"
    download SHA256SUMS "$tmp/SHA256SUMS"
    expected=$(awk -v name="$asset" '$2 == name {print $1}' "$tmp/SHA256SUMS")
    [ -n "$expected" ] || fail "校验清单中缺少 $asset。"
    download "$asset" "$payload"

    step 2 "校验 SHA-256 和程序版本"
    if [ "$hash" = sha256sum ]; then digest=$(sha256sum < "$payload")
    else digest=$(shasum -a 256 < "$payload"); fi
    [ "$expected" = "${digest%% *}" ] || fail "$asset 的 SHA-256 校验失败。"
    unzip -p "$payload" fkssh > "$tmp/fkssh" || fail "$asset 解压失败。"
    chmod 755 "$tmp/fkssh"
    actual=$("$tmp/fkssh" version) || fail "下载的程序无法在本机运行。"
    [ -n "$actual" ] || fail "无法读取下载的程序版本。"
    [ "$version" = latest ] || [ "$actual" = "$version" ] || fail "程序版本与 $version 不符。"

    step 3 "安装到 $dir/fkssh"
    mv -f "$tmp/fkssh" "$dir/fkssh" || fail "无法更新 $dir/fkssh。"
    printf '\n%s安装完成%s  fkssh %s\n' "$green" "$reset" "$actual"
    if [ "$(command -v fkssh || true)" != "$dir/fkssh" ]; then
        quoted_dir=$(printf '%s' "$dir" | sed "s/'/'\\\\''/g")
        printf "在 sh、bash 或 zsh 中运行以下命令即可使用 fkssh：\n  export PATH='%s':\"\$PATH\"\n" "$quoted_dir"
    fi
    printf '查看主机列表：fkssh hosts\n'
}

install_fkssh
