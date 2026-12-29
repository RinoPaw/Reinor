#!/usr/bin/env bash
# Run the actual monitor and child scripts with a disposable Android userland.
set -euo pipefail
cd "$(dirname "$0")/../.."
src=deploy/android-apatch/reinor-boot
for script in "$src"/*.sh; do sh -n "$script"; done
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/bin" "$tmp/data"
sed -e "s|^export PATH=.*|export PATH=$tmp/bin:/usr/bin:/bin|" \
    -e "s|/data/local/tmp/|$tmp/|g" -e "s|/dev/reinor_monitor_|$tmp/lock_|" \
    -e "s|/system/bin/|$tmp/bin/|g" -e "s|/product/bin/|$tmp/product/|g" \
    -e "s|/data/adb/ap/bin/busybox|$tmp/busybox|" "$src/service.sh" > "$tmp/service.sh"
sed "s|/proc/[$][$]/status|$tmp/status|" "$src/run.sh" > "$tmp/run.sh"
cd "$tmp"
printf 'DEVICE_ID=fixture\nDATA_DIR=%s/data\n' "$tmp" > agent.conf
printf 'CapEff:\t0000000000000000\n' > status
ln -s "$(command -v flock)" bin/flock
printf '#!/bin/sh\necho 1\n' > bin/getprop
cat >bin/id <<'SH'
#!/bin/sh
case "$1" in
    -u) echo "${CHILD_UID:-2000}" ;;
    -g) echo 2000 ;;
    -G) echo "${CHILD_GROUPS:-2000 1015 1028 1078 3003}" ;;
    *) exit 1 ;;
esac
SH
cat >bin/su <<'SH'
#!/bin/sh
if [ "$1" = -v ]; then echo "fixture:$MANAGER"; exit; fi
[ ! -e /proc/$$/fd/9 ] || exit 125
while [ "$1" != -c ]; do
    [ "$#" -gt 0 ] || exit 125
    echo "$1" >> args
    shift
done
exec /bin/sh -c "$2"
SH
cat >data/reinor-agent <<'SH'
#!/bin/sh
[ "$HOME" = "$PWD" ] && [ "$TMPDIR" = "$PWD" ] || exit 125
echo "$*" >> started
# Stop after this launch.
exit 124
SH
chmod +x bin/id bin/getprop bin/su data/reinor-agent
monitor() { timeout 4 sh ./service.sh monitor; }
reject() {
    local rc=0
    rm -f data/started
    monitor || rc=$?
    [ "$rc" = "$1" ] && [ ! -e data/started ] || exit 1
}
export MANAGER
for MANAGER in KernelSU MAGISKSU APatch; do
    rm -f args data/started
    flags='-Z u:r:shell:s0 '
    suffix=
    case "$MANAGER" in
        MAGISKSU) suffix=' -d' ;;
        APatch) flags=; ln -s /bin/true busybox ;;
    esac
    monitor
    test "$(paste -sd ' ' args)" = "${flags}-g 2000 -G 3003 -G 1015 -G 1028 -G 1078${suffix} 2000"
    test "$(cat data/started)" = 'run -device fixture'
done
MANAGER=KernelSU
CHILD_UID=0 reject 125
for missing in 1015 1028 1078 3003; do
    all="2000 1015 1028 1078 3003"
    CHILD_GROUPS="${all/$missing/}" reject 125
done
touch data/.stop
reject 0
rm data/.stop
printf 'CapEff:\t0000000000000001\n' > status
reject 125
echo 'Android boot profile tests passed'
