#!/bin/sh
# Exercise the BusyBox script in a disposable container, without host mounts
# except for the two read-only files under test.
set -eu
cd "$(dirname "$0")/.."
docker run --rm -i --network none \
    -v "$PWD/uninstall.sh:/uninstall.sh:ro" \
    -v "$PWD/S96alice2ma:/hook:ro" alpine:3.22 sh -eu <<'LAB'
q=/system/vendor/quasar
plugins=/data/yam/share/luna/plugins
mkdir -p /fake /data/yam/bin /data/alice2ma /data/old-plugin /etc/init.d "$q" \
    "$plugins/old.plugin" "$plugins/alice2ma.bridge"
export PATH=/fake:$PATH
sed 's|/proc/self/mountinfo|/tmp/layers|g; s|/proc/mounts|/tmp/mounts|g' /uninstall.sh >/tmp/test.sh
echo 'root / ext4 ro,relatime' >/tmp/mounts
echo 'factory' >/tmp/original
echo 'test-token' >/data/alice2ma/config.json
for id in old.plugin alice2ma.bridge; do
    echo "id = \"$id\"" >"$plugins/$id/plugin.toml"
    echo 'name = "Alice2MA"' >>"$plugins/$id/plugin.toml"
done
echo 'version = "0.3.1"' >>"$plugins/old.plugin/plugin.toml"
cp /hook /etc/init.d/S96alice2ma
echo '/data/yam/share/luna/plugins/old.plugin/bin/bridge /data/old-plugin' >/etc/init.d/.old-plugin.disabled
for dir in old-plugin alice2ma; do
    echo "1 2 3 /$dir/quiet.cfg $q/quasar.cfg" >>/tmp/layers
    echo "${dir}_silence mute=true" >"/data/$dir/quiet.cfg"
done
ln /data/alice2ma/quiet.cfg "$q/quasar.cfg"
cat >/fake/umount <<'END'
#!/bin/sh
set -e
unlink "$1"
if [ "$(wc -l </tmp/layers)" = 2 ]; then
    ln /data/old-plugin/quiet.cfg "$1"
    sed -i '$d' /tmp/layers
else
    cp /tmp/original "$1"
    : >/tmp/layers
fi
END
cat >/fake/mount <<'END'
#!/bin/sh
echo "$2" >>/tmp/remounts
END
cat >/fake/curl <<'END'
#!/bin/sh
echo "$*" >>/tmp/api
END
cat >/data/yam/bin/yam-run <<'END'
#!/bin/sh
set -e
case "$1" in
list) echo 'old/plugin 0.3.1 test'; echo 'alice2ma/bridge 0.4.1 test';;
remove) mv "/data/yam/share/luna/plugins/$(echo "$2"|tr / .)" /tmp/;;
*) exit 1;;
esac
END
chmod +x /fake/* /data/yam/bin/yam-run
# Stand in for the firmware launcher with a disposable long-running process.
cp /bin/busybox "$q/quasar_launcher2"
ln "$q/quasar_launcher2" /fake/sleep
echo '{}' >"$q/launch.json"
echo '#!/bin/sh
touch /tmp/restarted
/fake/sleep 120 &' >"$q/run.sh"
chmod +x "$q/run.sh"
echo '#!/bin/sh
busybox pidof sleep' >/fake/pidof
chmod +x /fake/pidof
/fake/sleep 120 &
sh /tmp/test.sh --dry-run
echo 'playing' >/tmp/directiveSequencerState.proto
if sh /tmp/test.sh; then exit 1; fi
: >/tmp/directiveSequencerState.proto
echo "1 2 3 /other $q/quasar.cfg" >>/tmp/layers
if sh /tmp/test.sh; then exit 1; fi
sed -i '$d' /tmp/layers
test ! -e /tmp/remounts
if grep -q disable /tmp/api; then exit 1; fi
sh /tmp/test.sh
cmp /tmp/original "$q/quasar.cfg"
test -f /tmp/restarted
test "$(tail -1 /tmp/remounts)" = remount,ro
test ! -f /etc/init.d/S96alice2ma
test ! -f /etc/init.d/.old-plugin.disabled
test ! -d /data/alice2ma
grep -q test-token /data/alice2ma-backup.*/alice2ma/config.json
test "$(grep -c /service/disable /tmp/api)" = 2
test ! -d "$plugins/alice2ma.bridge"
test ! -d "$plugins/old.plugin"
sh /tmp/test.sh
LAB
