#!/bin/sh
# Run from the module root. Never expand a write request to ./... .
set -eu

fail() {
    echo "$*" >&2
    exit 2
}

# A relative path can still escape the checkout through a symlink.
check_dir() {
    dir=$(CDPATH='' cd -P "$1" && pwd -P) || fail "目录不存在：$1"
    case "$dir/" in
        "$(pwd -P)/"*) ;;
        *) fail "目录不在项目内：$1" ;;
    esac
}

lint() {
    dirs=$(go list -mod=readonly -f '{{.Dir}}' "$@")
    [ -n "$dirs" ] || fail '没有匹配的 Go 包'
    while IFS= read -r dir; do
        files=$(gofmt -l "$dir"/*.go)
        [ -z "$files" ] || fail "需要 gofmt：$files"
    done <<EOF
$dirs
EOF
    go vet -mod=readonly "$@"
}

task=$1
shift
case "$task" in
    fmt)
        [ "$#" -gt 0 ] || fail '请指定要格式化的 Go 文件'
        for file do
            case "$file" in
                -*|/*|../*|*/../*) fail "需要项目相对路径：$file" ;;
                *.go)
                    [ -f "$file" ] && [ ! -L "$file" ] || fail "不是普通文件：$file"
                    check_dir "$(dirname "$file")"
                    ;;
                *) fail "不是 Go 文件：$file" ;;
            esac
        done
        gofmt -w "$@"
        ;;
    fix)
        [ "$#" -gt 0 ] || fail '请指定允许整包修改的 Go 包'
        for pkg do
            case "$pkg" in
                *...*|*/../*|*/..|*.go) fail "需要明确包目录：$pkg" ;;
                .|./*) check_dir "$pkg" ;;
                *) fail "需要 . 或 ./ 开头的包目录：$pkg" ;;
            esac
        done
        # Only the stylistic interface{} -> any rewrite, not all Go modernizers.
        go fix -mod=readonly -any "$@"
        go fmt -mod=readonly "$@"
        ;;
    lint)
        [ "$#" -gt 0 ] || fail '请指定要检查的 Go 包'
        for pkg do
            case "$pkg" in
                .|./*) ;;
                *) fail "需要 . 或 ./ 开头的包路径：$pkg" ;;
            esac
        done
        lint "$@"
        ;;
    check)
        [ "$#" -eq 0 ] || fail '定向检查请使用 lint 和 test'
        # Integration tests skip the host entirely when PIG_BIN is empty.
        PIG_BIN=${PIG_BIN:-$(command -v pig)} || fail '找不到 PiG，请设置 PIG_BIN'
        export PIG_BIN
        "$PIG_BIN" version
        go mod verify
        # PiG treats any main package in the extension module as a separate
        # standalone extension. Exercise both independent CLI modules here.
        for module in packaging/upgrade packaging/usage; do
            (
                cd "$module"
                export GOWORK=off
                lint ./...
                go test -mod=readonly -count=1 -race ./...
            )
        done
        lint ./...
        go test -mod=readonly -count=1 -race ./...
        ;;
    *) fail "未知任务：$task" ;;
esac
