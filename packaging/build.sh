#!/bin/sh
# Build in a private directory. Only --install publishes commands to the user.
set -eu
cd "$(dirname "$0")/.."
case "${1-}" in
    --dev) ;;
    --install) [ "$#" -eq 1 ] || exit 2 ;;
    '') [ "$#" -eq 0 ] || exit 2 ;;
    *) echo '用法 sh packaging/build.sh [--dev [参数...] | --install]' >&2; exit 2 ;;
esac
if [ "${1:-}" = --dev ] && [ -n "${PIG_BIN:-}" ]; then
    shift
    exec "$PIG_BIN" -e "$PWD" "$@"
fi
export GOWORK=off
pig_bin=${PIG_BIN:-}
pig_module=github.com/Pi-in-Go/PiG
required=$(go list -mod=readonly -m -f '{{.Version}}' "$pig_module")
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

# The TUI and RPC both need the session-switch fix. Piglet owns the Go
# overlay, so patch a private copy of the same module for both entry points.
go mod download "$pig_module"
pig_src=$(go list -mod=readonly -m -f '{{if not .Replace}}{{.Dir}}{{end}}' "$pig_module")
if [ -z "$pig_src" ] || [ ! -f "packaging/pig-handoff.patch" ]; then
    echo "请核对未替换的 PiG $required 模块及其交接补丁。" >&2
    exit 1
fi
pig_tree="$stage/PiG"
cp -R "$pig_src" "$pig_tree"
chmod -R u+w "$pig_tree"
# The module archive omits nested modules referenced by the checkout's go.work.
if [ -f "$pig_tree/go.work" ]; then
    mv "$pig_tree/go.work" "$stage/go.work.disabled"
fi
# The temporary repository is removed on exit. Background repacks can race cleanup.
pig_tree_git() {
    env -i PATH="$PATH" GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null \
        GIT_AUTHOR_DATE='2000-01-01T00:00:00Z' GIT_COMMITTER_DATE='2000-01-01T00:00:00Z' \
        git -C "$pig_tree" -c user.name=DevFlow -c user.email=build@devflow.invalid \
            -c core.hooksPath=/dev/null -c maintenance.auto=false -c gc.auto=0 "$@"
}
pig_tree_git init -q --template=
# Require matching context even when reusing a patch for a new PiG release.
if ! pig_tree_git apply --whitespace=error - < "packaging/pig-handoff.patch"; then
    echo "PiG $required 交接补丁应用失败，请检查 packaging/pig-handoff.patch 与上游源码的差异。" >&2
    exit 1
fi

if [ -z "$pig_bin" ] || [ "${1:-}" = --install ]; then
    # Use the exact source selected by go.mod, even if PATH contains another pig.
    pig_bin="$stage/pig-bootstrap"
    go build -C "$pig_tree" -mod=readonly -buildvcs=false -trimpath -o "$pig_bin" ./cmd/pig
fi
if [ "${1:-}" = --dev ]; then
    shift
    "$pig_bin" -e "$PWD" "$@"
    exit
fi

host=$("$pig_bin" version)
printf '%s\n' "$host" | grep -Fxq "pig: ${required#v}" || {
    echo "融合构建需要与 go.mod 一致的 PiG ${required}，请检查 PIG_BIN。" >&2
    exit 1
}
mkdir -p "$stage/devflow"
cp packaging/piglet.yaml "$stage/"
cp go.mod go.sum "$stage/devflow/"
for file in *.go; do
 case "$file" in *_test.go) continue;; esac
 cp "$file" "$stage/devflow/"
done
cp -R internal "$stage/devflow/"
export PIG_CODING_AGENT_DIR="$stage/agent"
"$pig_bin" piglet validate "$stage/piglet.yaml"
(
    # The native builder requires a Git HEAD for PIG_SOURCE_ROOT. Give the
    # disposable tree a reproducible revision, isolated from user Git settings.
    export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null
    for name in $(git rev-parse --local-env-vars); do unset "$name"; done
    pig_tree_git add -f .
    pig_tree_git commit -q -m "PiG $required 融合构建临时源码"
    PIG_SOURCE_ROOT="$pig_tree" GOWORK=off "$pig_bin" piglet build "$stage/piglet.yaml" \
        --format binary --out "$stage/devflow-bin" --builder native --no-input
)
"$stage/devflow-bin" version

# Build the usage CLI independently so PiG discovers only the extension.
name="devflow-$(go env GOOS)-$(go env GOARCH)"
bundle="$stage/$name"
mkdir -p "$bundle"
GOWORK=off go -C packaging/usage build -mod=readonly -trimpath -buildvcs=false \
    -ldflags "-X main.version=$required" -o "$bundle/pi-usage" .
"$bundle/pi-usage" --version
mv "$stage/devflow-bin" "$bundle/pig"
cp packaging/install-pig.sh "$bundle/install.sh"
if [ "${1:-}" = --install ]; then
    commands=$(printf '%s\n' '{"type":"get_commands","id":"check"}' |
        "$bundle/pig" --offline --mode rpc --no-session --no-mcp --no-skills --no-context-files --no-approve)
    printf '%s\n' "$commands" | grep -Fq '"builtin:devflow"' || {
        echo '未验证内置 DevFlow，已停止安装。' >&2
        exit 1
    }
    sh "$bundle/install.sh"
    exit
fi
mkdir -p dist
# Keep PiG notices separate from pig on case-insensitive filesystems.
notices="$bundle/PiG-notices"
mkdir -p "$notices/LICENSES"
cp "$pig_src/LICENSES/"*.txt "$notices/LICENSES/"
cp "$pig_src/LICENSE" "$pig_src/NOTICE" "$pig_src/THIRD_PARTY_NOTICES.md" "$notices/"
chmod 755 "$bundle/install.sh"
cp README.md "$bundle/"
archive="$name.tar.gz"
COPYFILE_DISABLE=1 tar -czf "$stage/$archive" -C "$stage" "$name"
sh packaging/test-release.sh "$stage/$archive"
mv "$bundle/pig" dist/devflow
mv "$bundle/pi-usage" dist/pi-usage
mv "$stage/$archive" "dist/$archive"
(cd dist && shasum -a 256 "$archive" > "$archive.sha256" && shasum -a 256 -c "$archive.sha256")
