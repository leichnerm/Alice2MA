#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
docker run --rm -i --network none -v "$PWD/setup.sh:/setup.sh:ro" \
    -v "$PWD/S96alice2ma:/hook:ro" alpine:3.22 sh -eu <<'LAB'
export PATH=/fake:$PATH
export plugin=/data/yam/share/luna/plugins/alice2ma.bridge
mkdir -p /fake /data/yam/bin /data/alice2ma "$plugin/bin" /system/vendor/quasar /etc/init.d
for f in /etc/init.d/rcS /etc/init.d/S97quasar /data/yam/bin/luna; do touch "$f"; chmod +x "$f"; done
cp /hook /etc/init.d/S96alice2ma
chmod +x /etc/init.d/S96alice2ma
echo 'quiet' >/data/alice2ma/quiet.cfg
ln /data/alice2ma/quiet.cfg /system/vendor/quasar/quasar.cfg
echo '{"Token":"test"}' >/data/alice2ma/config.json
echo '{"Open":true}' >/data/alice2ma/access.json
sha256sum /data/alice2ma/* >/original
for version in 0.4.1 0.5.0 0.5.1-rc 0.5.1; do
    mkdir "/$version"
    (cd "/$version"; echo "$version" >Alice2MA-test.yampkg; sha256sum *.yampkg >SHA256SUMS)
done
# Use fixed fixtures even after the next stable release.
grep -Eq '^    stable=[0-9]+\.[0-9]+\.[0-9]+$' /setup.sh
stable=$(sed -n 's/^    stable=//p' /setup.sh)
grep -Fq " $stable) digest=" /setup.sh
sed -e 's/^    stable=.*/    stable=0.5.0/' -e '/) digest=/d' /setup.sh >/test
for v in 0.4.1 0.5.0 0.5.1-rc 0.5.1; do
    hash=$(sha256sum "/$v/SHA256SUMS" | cut -d' ' -f1)
    extra=
    if [ "$v" = 0.4.1 ]; then extra='; tag=v0.4.1'; fi
    sed -i "/# release pins/a\\
            $v) digest=$hash$extra;;" /test
done
cat >/fake/sleep <<'END'
#!/bin/sh
exit 0
END
cat >/fake/curl <<'END'
#!/bin/sh
set -eu
for dest do :; done
case "$*" in
 *download/*)
    case "$*" in *download/v0.4.1/*) version=0.4.1;; *download/release/v0.5.0/*) version=0.5.0;; *download/release/v0.5.1-rc/*) version=0.5.1-rc;; *download/release/v0.5.1/*) version=0.5.1;; *) exit 9;; esac
    cp "/$version/${dest##*/}" "$dest"
    if [ "$scenario" = bad ] && [ "$version" = 0.5.0 ]; then echo bad >>"$dest"; fi;;
 *service/disable*) unlink /running;;
 *service/enable*) cp /version /running;;
esac
END
cat >/fake/bridge <<'END'
#!/bin/sh
set -eu
test "$1" = setup-check
cmp /running /version
if [ "$(cat /version)" = 0.5.1-rc ] && [ "$scenario" = failedrc ]; then exit 1; fi
if [ "$(cat /version)" = 0.5.0 ]; then
    if [ "$scenario" = health ]; then echo corrupt >/data/alice2ma/config.json; exit 1; fi
    if [ "$scenario" = success ]; then test "$4" = live; fi
fi
END
cat >/data/yam/bin/yam-run <<'END'
#!/bin/sh
set -eu
case "$1" in
list) echo 'yam/luna 0.2.43 test'; echo "alice2ma/bridge $(cat /version) test";;
install)
    test ! -f /running
    test "$2" = -y
    if [ "$scenario" = install ]; then exit 9; fi
    cp "$3" /version
    v=$(cat /version)
    p=/data/yam/pkgs/alice2ma/bridge/$v/share/luna/plugins/alice2ma.bridge
    mkdir -p "$p/bin"
    cp /fake/bridge "$p/bin/bridge"
    ln -sf "$p/bin/bridge" "$plugin/bin/bridge"
    cp /hook "$plugin/S96alice2ma"
    echo "version = \"$v\"" >"$plugin/plugin.toml";;
*) exit 7;;
esac
END
chmod +x /fake/* /data/yam/bin/yam-run
export scenario=init
/data/yam/bin/yam-run install -y /0.4.1/Alice2MA-test.yampkg
echo '# local build' >>"$plugin/bin/bridge"
cp "$plugin/bin/bridge" /saved
cp /version /running
sh /test --check | grep -q 'Доступно обновление'
for scenario in playing bad install health success; do
    echo "$scenario"
    if [ "$scenario" = playing ]; then echo busy >/tmp/directiveSequencerState.proto; else : >/tmp/directiveSequencerState.proto; fi
    if sh /test; then
        test "$scenario" = success
        test "$(cat /running)" = 0.5.0
    else
        test "$scenario" != success
        test "$(cat /running)" = 0.4.1
        cmp /saved "$plugin/bin/bridge"
    fi
    cmp /version /running
    sha256sum -c /original
    test ! -e /tmp/alice2ma-setup.lock
    test /data/alice2ma/quiet.cfg -ef /system/vendor/quasar/quasar.cfg
done
scenario=repeat
sh /test
sh /test --check | grep -q 'не требуется'
test "$(find /data -name 'previous.yampkg' |wc -l)" = 3
for args in '--version' '--version unknown' '--version 0.5.1-rc --version 0.5.0' '--check --open' '--version 0.5.1-rc --typo'; do
    if sh /test $args; then exit 1; fi
done
sh /test --check --version 0.5.1-rc | grep -q 'Доступно обновление до 0.5.1-rc'
test "$(cat /running)" = 0.5.0
scenario=failedrc
if sh /test --version 0.5.1-rc; then exit 1; fi
test "$(cat /running)" = 0.5.0
scenario=rc
sh /test --version 0.5.1-rc
test "$(cat /running)" = 0.5.1-rc
sh /test --version 0.5.1-rc --check | grep -q 'не требуется'
sh /test --check | grep -q 'Стабильная версия: 0.5.0'
sh /test
test "$(cat /running)" = 0.5.1-rc
sh /test --version 0.5.0
test "$(cat /running)" = 0.5.0
sh /test --version 0.5.1-rc
sed 's/^    stable=.*/    stable=0.5.1/' /test >/stable
sh /stable --check | grep -q 'Доступно обновление до 0.5.1'
sh /stable
test "$(cat /running)" = 0.5.1
sha256sum -c /original
LAB
