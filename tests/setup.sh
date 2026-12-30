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
for version in 0.4.1 0.5.0; do
    mkdir "/$version"
    (cd "/$version"; echo "$version" >Alice2MA-test.yampkg; sha256sum *.yampkg >SHA256SUMS)
done
old=$(sha256sum /0.4.1/SHA256SUMS | cut -d' ' -f1)
new=$(sha256sum /0.5.0/SHA256SUMS | cut -d' ' -f1)
sed -e 's/^    version=.*/    version=0.5.0/' -e '/^            0.5.0) digest=/d' \
    -e "s/0.4.1) digest=[^;]*/0.4.1) digest=$old/" \
    -e "/# release pins/a\\
            0.5.0) digest=$new;;" /setup.sh >/test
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
    case "$*" in *download/v0.4.1/*) version=0.4.1;; *download/release/v0.5.0/*) version=0.5.0;; *) exit 9;; esac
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
LAB
