#!/bin/sh
# Build the tag in a clean checkout. The installer remains pinned until promotion.
set -eu
cd "$(dirname "$0")/.."
tag=${1:?expected release/vX.Y.Z}
echo "$tag" | grep -Eq '^release/v[0-9]+\.[0-9]+\.[0-9]+(-rc(\.[1-9][0-9]*)?)?$'
version=${tag#release/v}
grep -Fxq "version = \"$version\"" plugin.toml
grep -Fxq "version: $version" yam.yaml
[ ! -e dist ] || { echo 'Build releases in a clean checkout' >&2; exit 1; }
./build.sh
set -- dist/*.yampkg
[ "$#" -eq 15 ]
for file do
    platform=${file#dist/Alice2MA-}
    platform=${platform%.yampkg}
    manifest=$(tar --zstd -xOf "$file" MANIFEST.yaml)
    echo "$manifest" | grep -Fxq "target: $platform"
    echo "$manifest" | grep -Fxq "version: $version"
    echo "$manifest" | grep -Fxq 'name: alice2ma/bridge'
done
(cd dist && sha256sum *.yampkg >SHA256SUMS)
hash=$(sha256sum dist/SHA256SUMS)
# Every installer knows the new digest. Only stable tags move the default.
stable=$(sed -n 's/^    stable=//p' setup.sh)
case "$version" in
    *-rc*) target=$stable;;
    *) target=$version;;
esac
echo "$target" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$'
awk -v v="$version" -v pin="${hash%% *}" -v target="$target" '
    /^    stable=/ {print "    stable=" target; next}
    $1==v ")" {next}
    {print}
    /# release pins/ {print "            " v ") digest=" pin ";;"}
' setup.sh >dist/setup.sh
sh -n dist/setup.sh
grep -Fxq "    stable=$target" dist/setup.sh
grep -Fq "$version) digest=${hash%% *};;" dist/setup.sh
grep -Fq "$target) digest=" dist/setup.sh
