#!/system/bin/sh
# Android late_start service. Start only a previously enrolled Agent.
export PATH=/product/bin:/system/bin:/system/xbin
MODDIR=${0%/*}
CONFIG="$MODDIR/agent.conf"
[ -r "$CONFIG" ] || exit 0
. "$CONFIG"
case "$DEVICE_ID" in ''|*[!a-zA-Z0-9_.-]*) exit 1;; esac
case "$DATA_DIR" in /data/local/tmp/*) ;; *) exit 1;; esac
case "$DATA_DIR" in *[!a-zA-Z0-9_./-]*|*/../*|*/..) exit 1;; esac

umask 077
if [ "${1:-}" != monitor ]; then
    /system/bin/nohup /system/bin/setsid /system/bin/sh "$0" monitor </dev/null >/dev/null 2>&1 &
    exit 0
fi
# Keep the kernel lock in the supervisor, never in the network client.
exec 9>"/dev/reinor_monitor_${DEVICE_ID}.flock" || exit 1
/system/bin/flock -n 9 || exit 1

SU=/system/bin/su
[ ! -x /product/bin/su ] || SU=/product/bin/su
[ -x "$SU" ] || exit 1
# A single group profile for the file service, commands and UI bridge.
required_groups='3003 1015 1028 1078'
set -- -g 2000
for gid in $required_groups; do set -- "$@" -G "$gid"; done
case "$("$SU" -v)" in
    *:MAGISKSU*) set -- -Z u:r:shell:s0 "$@" -d ;;
    *:KernelSU*) set -- -Z u:r:shell:s0 "$@" ;;
    *) [ -x /data/adb/ap/bin/busybox ] || exit 1 ;;
esac
RUN=$(cat "$MODDIR/run.sh") || exit 1
RUN="DATA_DIR='$DATA_DIR' DEVICE_ID='$DEVICE_ID' REQUIRED_GROUPS='$required_groups'
$RUN"

while [ "$(/system/bin/getprop sys.boot_completed)" != "1" ]; do
    [ ! -e "$MODDIR/disable" ] && [ ! -e "$MODDIR/remove" ] || exit 0
    sleep 3
done

delay=8
while [ ! -e "$MODDIR/disable" ] && [ ! -e "$MODDIR/remove" ]; do
    start=$(date +%s)
    "$SU" "$@" 2000 -c "$RUN" 9>&-
    case "$?" in
        124) exit 0 ;;    # Local .stop marker
        125) exit 125 ;;  # Incorrect identity or missing groups
    esac
    elapsed=$(($(date +%s) - start))
    if [ "$elapsed" -ge 60 ]; then
        delay=8
    fi
    sleep "$delay"
    delay=$((delay * 2))
    [ "$delay" -le 60 ] || delay=60
done
exit 0
