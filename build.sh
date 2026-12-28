#!/bin/sh
set -eu
D=${D:-"$PWD/packaging"}
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -buildvcs=false -trimpath -ldflags '-s -w' -o bridge .
"$D/yam-publish" pack --source . --profiles "$D/yam/platforms" -o Alice2MA.yampkg
