#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
pig_bin=${PIG_BIN:-pig}

# Older hosts may interpret an unknown subcommand as a prompt.
host=$("$pig_bin" version)
printf '%s\n' "$host"
if ! printf '%s\n' "$host" | awk '
    $1 == "pig:" && $2 ~ /^[0-9]+\.[0-9]+\.[0-9]+$/ {
        split($2, v, /\./)
        ok = v[1] > 0 || v[2] > 9 || (v[2] == 9 && v[3] >= 5)
    }
    END { exit !ok }
'; then
    echo "源码安装需要 PiG 0.9.5 或更高版本，请用 type -a pig 检查路径或设置 PIG_BIN。" >&2
    exit 1
fi

# A plain local install records the path even if the extension cannot start.
"$pig_bin" doctor "$PWD"
"$pig_bin" install --validate-only "$PWD"
"$pig_bin" install "$PWD"
echo '已安装 DevFlow。启动 pig 后输入 /devflow status 验证，已有会话请先执行 /reload。'
