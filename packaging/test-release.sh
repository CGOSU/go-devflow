#!/bin/sh
# Verify the actual archive with no user configuration or source registration.
set -eu
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
tar -xzf "$1" -C "$tmp"
installer="$tmp/$(basename "$1" .tar.gz)/install.sh"
export HOME="$tmp/new user" PIG_HOME="$tmp/config" PIG_CODING_AGENT_DIR="$tmp/config/agent"
export PIG_OFFLINE=1
unset PIG_INSTALL_DIR
bin="$HOME/.local/bin"
mkdir -p "$bin" "$tmp/project"
cd "$tmp/project"
export PATH="$bin:$PATH"

sh "$installer"
test "$(command -v pig)" = "$bin/pig"
sh "$installer"
pig version
# Only the installed binary is on PATH, with no other PiG or Go toolchain.
commands=$(printf '%s\n' '{"type":"get_commands","id":"check"}' |
    PATH="$bin" pig --offline --mode rpc --no-session --no-mcp --no-skills --no-context-files)
printf '%s\n' "$commands" | grep -Fq '"builtin:devflow"'

export PIG_INSTALL_DIR="$tmp/existing"
mkdir -p "$PIG_INSTALL_DIR"
echo original > "$PIG_INSTALL_DIR/pig"
if sh "$installer" >"$tmp/refused.log" 2>&1; then
    echo '安装器覆盖了已有的 pig' >&2
    exit 1
fi
grep -Fq 'sh install.sh --replace' "$tmp/refused.log"
grep -qx original "$PIG_INSTALL_DIR/pig"
sh "$installer" --replace >"$tmp/replace.log"
grep -Fq "PATH 优先使用 ${bin}/pig" "$tmp/replace.log"
grep -qx original "$PIG_INSTALL_DIR"/pig.backup.*
cmp "$bin/pig" "$PIG_INSTALL_DIR/pig"
echo '发行包安装、内置命令和旧版备份验证通过。'
