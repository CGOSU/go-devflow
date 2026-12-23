#!/bin/sh
# Shipped as install.sh beside pig and pi-usage.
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

src=$(CDPATH='' cd "$(dirname "$0")" && pwd -P)
dir=${PIG_INSTALL_DIR:-"$HOME/.local/bin"}
case "$dir" in
    /*) ;;
    *) fail 'PIG_INSTALL_DIR 必须是绝对路径。' ;;
esac
mkdir -p "$dir"
stage=$(mktemp -d "$dir/.devflow-install.XXXXXXXX")
# Keep links to both generations until both commands have been published.
# Roll back only files still pointing at our staged generation.
cleanup() {
    if [ "$?" -ne 0 ]; then
        trap '' HUP INT TERM
        restored=yes
        for name in pi-usage pig; do
            dest="$dir/$name"
            [ ! -L "$dest" ] && [ "$stage/$name" -ef "$dest" ] || continue
            if [ -f "$stage/old-$name" ]; then
                mv -f "$stage/old-$name" "$dest" || restored=no
            else
                rm -f "$dest" || restored=no
            fi
        done
        if [ "$restored" = no ]; then
            echo "部分文件恢复失败，已保留 $stage" >&2
            return 1
        fi
    fi
    rm -rf "$stage"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

# Check the complete pair before making any backup or changing either command.
for name in pig pi-usage; do
    dest="$dir/$name"
    [ -f "$src/$name" ] && [ ! -L "$src/$name" ] || fail "找不到同目录的 ${name}，请完整解压发行包。"
    [ ! -L "$dest" ] || fail "$dest 是符号链接，请用原包管理器处理或指定其他 PIG_INSTALL_DIR。"
    if [ -e "$dest" ]; then
        [ -f "$dest" ] || fail "$dest 不是普通文件，已停止安装。"
        if [ -x "$dest" ] && cmp -s "$src/$name" "$dest"; then
            echo "已是当前版本 $dest"
            continue
        fi
        [ "$replace" = yes ] || fail "已存在 ${dest}。如需备份并替换，请执行 sh install.sh --replace。"
        ln "$dest" "$stage/old-$name"
    fi
    cp "$src/$name" "$stage/$name"
    chmod 755 "$stage/$name"
    case "$name" in
        pig) flag=version ;;
        pi-usage) flag=--version ;;
    esac
    "$stage/$name" "$flag" >/dev/null || fail "无法运行 ${name}，请检查发行包是否匹配当前系统和架构。"
done

for name in pig pi-usage; do
    [ -f "$stage/old-$name" ] || continue
    backup=$(mktemp "$dir/$name.backup.XXXXXXXX")
    cp -p "$stage/old-$name" "$backup"
    echo "旧版已备份到 $backup"
done
for name in pig pi-usage; do
    [ -f "$stage/$name" ] || continue
    dest="$dir/$name"
    if [ -f "$stage/old-$name" ]; then
        [ ! -L "$dest" ] && [ "$stage/old-$name" -ef "$dest" ] || fail "安装期间 $dest 已变更。"
        ln "$stage/$name" "$stage/new-$name"
        mv -f "$stage/new-$name" "$dest"
    else
        [ ! -e "$dest" ] && [ ! -L "$dest" ] || fail "安装期间 $dest 已变更。"
        ln "$stage/$name" "$dest"
    fi
done

path_hint=no
for name in pig pi-usage; do
    dest="$dir/$name"
    [ ! -f "$stage/$name" ] || echo "已安装 $dest"
    active=$(command -v "$name" || true)
    if [ "$active" != "$dest" ]; then
        [ -z "$active" ] || echo "当前 PATH 优先使用 ${active}。"
        path_hint=yes
    fi
done
if [ "$path_hint" = yes ]; then
    echo "请将 $dir 放在 PATH 最前面。"
    if [ "$dir" = "$HOME/.local/bin" ]; then
        echo 'export PATH="$HOME/.local/bin:$PATH"'
    fi
fi
echo '运行 pig，首次使用可在会话中输入 /login，再用 /devflow status 检查。运行 pi-usage --help 查看用量统计用法。'
