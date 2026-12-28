#!/bin/sh
set -eu
D=${D:-"$PWD/packaging"}
profiles=${YAM_PROFILES:-"$D/yam/platforms"}
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
mkdir -p dist
cp plugin.toml S96alice2ma "$stage/"
if [ "$#" -eq 0 ]; then
    for file in "$profiles"/*.yaml; do
        set -- "$@" "$(basename "$file" .yaml)"
    done
fi
for platform do
    case "$platform" in ''|*[!a-zA-Z0-9_-]*) echo "Invalid platform" >&2; exit 1;; esac
    profile="$profiles/$platform.yaml"
    arch=$(awk '$1=="arch:" {print $2}' "$profile")
    case "$arch" in
        aarch64) goarch=arm64 ;;
        armv7) goarch=arm ;;
        *) echo "Unsupported architecture for $platform" >&2; exit 1 ;;
    esac
    if [ ! -f "$stage/$arch" ]; then
        CGO_ENABLED=0 GOOS=linux GOARCH="$goarch" GOARM=7 go build -buildvcs=false -trimpath -ldflags '-s -w' -o "$stage/$arch" .
    fi
    cp "$stage/$arch" "$stage/bridge"
    sed "s/\[PLATFORM\]/[$platform]/" yam.yaml > "$stage/yam.yaml"
    "$D/yam-publish" pack --source "$stage" --profiles "$profiles" --platform "$platform" -o "dist/Alice2MA-$platform.yampkg"
done
