#!/bin/sh
# Build an isolated Piglet from the current checkout, without installing it.
set -eu
cd "$(dirname "$0")/.."
pig_bin=${PIG_BIN:-pig}
pig_module=github.com/Pi-in-Go/PiG
required=$(go list -mod=readonly -m -f '{{.Version}}' "$pig_module")
host=$("$pig_bin" version)
printf '%s\n' "$host" | grep -Fxq "pig: ${required#v}" || {
    echo "融合构建需要与 go.mod 一致的 PiG $required，请检查 PIG_BIN。" >&2
    exit 1
}
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
mkdir -p "$stage/devflow" dist
cp packaging/piglet.yaml "$stage/"
cp go.mod go.sum "$stage/devflow/"
for file in *.go; do
 case "$file" in *_test.go) continue;; esac
 cp "$file" "$stage/devflow/"
done
cp -R internal "$stage/devflow/"
export PIG_CODING_AGENT_DIR="$stage/agent"
"$pig_bin" piglet validate "$stage/piglet.yaml"
"$pig_bin" piglet build "$stage/piglet.yaml" --format binary --out "$stage/devflow-bin" --builder native --no-input
"$stage/devflow-bin" version

# Bundle upstream notices alongside the native executable.
pig_src=$(go list -mod=readonly -m -f '{{.Dir}}' "$pig_module")
name="devflow-$(go env GOOS)-$(go env GOARCH)"
bundle="$stage/$name"
# Keep PiG notices separate from pig on case-insensitive filesystems.
notices="$bundle/PiG-notices"
mkdir -p "$notices/LICENSES"
cp "$pig_src/LICENSES/"*.txt "$notices/LICENSES/"
cp "$pig_src/LICENSE" "$pig_src/NOTICE" "$pig_src/THIRD_PARTY_NOTICES.md" "$notices/"
mv "$stage/devflow-bin" "$bundle/pig"
cp packaging/install-pig.sh "$bundle/install.sh"
chmod 755 "$bundle/install.sh"
cp README.md "$bundle/"
archive="$name.tar.gz"
COPYFILE_DISABLE=1 tar -czf "$stage/$archive" -C "$stage" "$name"
sh packaging/test-release.sh "$stage/$archive"
mv "$bundle/pig" dist/devflow
mv "$stage/$archive" "dist/$archive"
(cd dist && shasum -a 256 "$archive" > "$archive.sha256" && shasum -a 256 -c "$archive.sha256")
