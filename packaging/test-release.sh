#!/bin/sh
# Verify the actual archive with no user configuration or source registration.
set -eu
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
tar -xzf "$1" -C "$tmp"
installer="$tmp/$(basename "$1" .tar.gz)/install.sh"
export HOME="$tmp/new user" PIG_HOME="$tmp/config" PIG_CODING_AGENT_DIR="$tmp/config/agent"
export PIG_CODING_AGENT_SESSION_DIR="$tmp/config/agent/sessions" PI_USAGE_DB="$tmp/config/usage.json"
export PIG_OFFLINE=1
unset PIG_INSTALL_DIR
bin="$HOME/.local/bin"
mkdir -p "$bin" "$tmp/project"
cd "$tmp/project"
export PATH="$bin:$PATH"

sh "$installer"
test "$(command -v pig)" = "$bin/pig"
test "$(command -v pi-usage)" = "$bin/pi-usage"
sh "$installer"
pig version
# Only the installed pair is on PATH, without Go, Node.js or another PiG.
version=$(pig version | sed -n '1s/^pig: /v/p')
test "$(PATH="$bin" pi-usage --version)" = "pi-usage $version"
PATH="$bin" pi-usage --help > "$tmp/help"
grep -Fq 'pi-usage' "$tmp/help"
mkdir -p "$PIG_CODING_AGENT_SESSION_DIR/--project--"
cat > "$PIG_CODING_AGENT_SESSION_DIR/--project--/test.jsonl" <<'EOF'
{"type":"session","id":"demo","timestamp":"2026-01-01T00:00:00Z","cwd":"/project"}
{"type":"message","id":"reply","timestamp":"2026-01-01T00:00:01Z","message":{"role":"assistant","provider":"test","model":"sample","usage":{"input":12,"output":5,"cacheRead":7,"totalTokens":24}}}
EOF
PATH="$bin" pi-usage all --json --update > "$tmp/report"
grep -Eq '"tokens":[[:space:]]*24[,}]' "$tmp/report"
grep -Eq '"cacheRead":[[:space:]]*7[,}]' "$tmp/report"
commands=$(printf '%s\n' '{"type":"get_commands","id":"check"}' |
    PATH="$bin" pig --offline --mode rpc --no-session --no-mcp --no-skills --no-context-files)
printf '%s\n' "$commands" | grep -Fq '"builtin:devflow"'

export PIG_INSTALL_DIR="$tmp/existing"
mkdir -p "$PIG_INSTALL_DIR"
echo 'old launcher' > "$PIG_INSTALL_DIR/pi-usage"
if sh "$installer" >"$tmp/refused.log" 2>&1; then
    echo '安装器覆盖了已有的 pi-usage' >&2
    exit 1
fi
grep -Fq 'sh install.sh --replace' "$tmp/refused.log"
test ! -e "$PIG_INSTALL_DIR/pig"
grep -qx 'old launcher' "$PIG_INSTALL_DIR/pi-usage"
echo original > "$PIG_INSTALL_DIR/pig"
if sh "$installer" >"$tmp/refused.log" 2>&1; then
    echo '安装器覆盖了已有的 pig' >&2
    exit 1
fi
grep -qx original "$PIG_INSTALL_DIR/pig"
sh "$installer" --replace >"$tmp/replace.log"
grep -Fq "PATH 优先使用 ${bin}/pig" "$tmp/replace.log"
grep -Fq "PATH 优先使用 ${bin}/pi-usage" "$tmp/replace.log"
grep -qx original "$PIG_INSTALL_DIR"/pig.backup.*
grep -qx 'old launcher' "$PIG_INSTALL_DIR"/pi-usage.backup.*
cmp "$bin/pig" "$PIG_INSTALL_DIR/pig"
cmp "$bin/pi-usage" "$PIG_INSTALL_DIR/pi-usage"

export PIG_INSTALL_DIR="$tmp/unsafe"
mkdir "$PIG_INSTALL_DIR"
echo original > "$PIG_INSTALL_DIR/pig"
ln -s "$tmp/missing" "$PIG_INSTALL_DIR/pi-usage"
if sh "$installer" --replace >"$tmp/unsafe.log" 2>&1; then
    echo '安装器覆盖了 pi-usage 符号链接' >&2
    exit 1
fi
grep -qx original "$PIG_INSTALL_DIR/pig"
test -L "$PIG_INSTALL_DIR/pi-usage"

# Force the second rename to fail after pig has been replaced.
export PIG_INSTALL_DIR="$tmp/rollback"
mkdir "$PIG_INSTALL_DIR" "$tmp/mock"
echo original > "$PIG_INSTALL_DIR/pig"
echo 'old launcher' > "$PIG_INSTALL_DIR/pi-usage"
cat > "$tmp/mock/mv" <<'EOF'
#!/bin/sh
for dest do :; done
if [ "$dest" = "$PIG_INSTALL_DIR/pi-usage" ]; then
    echo 'injected rename failure' >&2
    exit 1
fi
exec "$REAL_MV" "$@"
EOF
chmod 755 "$tmp/mock/mv"
if REAL_MV=$(command -v mv) PATH="$tmp/mock:$PATH" sh "$installer" --replace >"$tmp/rollback.log" 2>&1; then
    echo '安装器未捕获第二个命令的安装失败' >&2
    exit 1
fi
grep -Fq 'injected rename failure' "$tmp/rollback.log"
grep -qx original "$PIG_INSTALL_DIR/pig"
grep -qx 'old launcher' "$PIG_INSTALL_DIR/pi-usage"
echo '发行包双命令安装、内置命令、旧版备份和失败回滚验证通过。'
