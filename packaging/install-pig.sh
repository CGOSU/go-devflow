#!/bin/sh
# Shipped as install.sh beside the fused pig executable.
set -eu

fail() {
    echo "$*" >&2
    exit 1
}

case "$#:${1-}" in
    0:) replace=no ;;
    1:--replace) replace=yes ;;
    *) fail '用法：sh install.sh [--replace]' ;;
esac

src=$(CDPATH='' cd "$(dirname "$0")" && pwd -P)/pig
dir=${PIG_INSTALL_DIR:-"$HOME/.local/bin"}
case "$dir" in
    /*) ;;
    *) fail 'PIG_INSTALL_DIR 必须是绝对路径。' ;;
esac
dest="$dir/pig"
[ -f "$src" ] || fail '找不到同目录的 pig，请完整解压发行包。'
[ ! -L "$dest" ] || fail "$dest 是符号链接，请用原包管理器处理或指定其他 PIG_INSTALL_DIR。"
mkdir -p "$dir"

if [ -f "$dest" ] && [ -x "$dest" ] && cmp -s "$src" "$dest"; then
    echo "已是当前版本 $dest"
else
    if [ -e "$dest" ]; then
        [ -f "$dest" ] || fail "$dest 不是普通文件，已停止安装。"
        [ "$replace" = yes ] || fail "已存在 ${dest}。如需备份并替换，请执行 sh install.sh --replace。"
    fi
    staged=$(mktemp "$dir/.pig-install.XXXXXXXX")
    trap 'rm -f "$staged"' EXIT
    cp "$src" "$staged"
    chmod 755 "$staged"
    "$staged" version >/dev/null || fail '无法运行，请检查发行包是否匹配当前系统和架构。'
    if [ "$replace" = yes ] && [ -f "$dest" ]; then
        backup=$(mktemp "$dir/pig.backup.XXXXXXXX")
        cp -p "$dest" "$backup"
        echo "旧版已备份到 $backup"
        mv -f "$staged" "$dest"
    else
        ln "$staged" "$dest"
    fi
    echo "已安装 $dest"
fi

active=$(command -v pig || true)
if [ "$active" != "$dest" ]; then
    [ -z "$active" ] || echo "当前 PATH 优先使用 ${active}。"
    echo "请将 $dir 放在 PATH 最前面。"
    if [ "$dir" = "$HOME/.local/bin" ]; then
        echo 'export PATH="$HOME/.local/bin:$PATH"'
    fi
fi
echo '运行 pig，首次使用可在会话中输入 /login，再用 /devflow status 检查。'
