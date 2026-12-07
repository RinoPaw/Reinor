#!/system/bin/sh
# APatch late_start service. Start only a previously enrolled Agent.
MODDIR=${0%/*}
CONFIG="$MODDIR/agent.conf"
[ -r "$CONFIG" ] || exit 0
. "$CONFIG"
case "$DEVICE_ID" in ''|*[!a-zA-Z0-9_.-]*) exit 1;; esac
case "$DATA_DIR" in /data/local/tmp/*) ;; *) exit 1;; esac
case "$DATA_DIR" in *[!a-zA-Z0-9_./-]*|*/../*|*/..) exit 1;; esac

BUSYBOX=/data/adb/ap/bin/busybox
[ -x "$BUSYBOX" ] || exit 1
umask 077
MONITOR_LOCK="/dev/reinor_monitor_${DEVICE_ID}.flock"
if [ "${REINOR_MONITOR:-}" != "1" ]; then
    # Fail closed if this BusyBox build lacks flock. Kernel-held locks
    # disappear when the monitor dies, unlike the old mkdir lock.
    "$BUSYBOX" --list | "$BUSYBOX" grep -qx flock || exit 1
    REINOR_MONITOR=1 "$BUSYBOX" setsid "$BUSYBOX" flock -n "$MONITOR_LOCK" /system/bin/sh "$0" </dev/null >/dev/null 2>&1 &
    exit 0
fi

while [ "$(/system/bin/getprop sys.boot_completed)" != "1" ]; do
    [ ! -e "$DATA_DIR/.stop" ] && [ ! -e "$MODDIR/disable" ] || exit 0
    sleep 3
done

delay=8
while [ ! -e "$DATA_DIR/.stop" ] && [ ! -e "$MODDIR/disable" ]; do
    BIN="$DATA_DIR/reinor-agent"
    LOG="$DATA_DIR/agent.log"
    if [ ! -x "$BIN" ]; then
        sleep 15
        continue
    fi
    # The Agent's per-enrollment kernel lock prevents duplicate sessions,
    # including manual launches, and is released after unexpected exit.
    if [ -f "$LOG" ] && [ "$(wc -c < "$LOG")" -gt 1048576 ]; then
        mv "$LOG" "$LOG.previous"
    fi
    start=$(date +%s)
    /system/bin/su -g 2000 -G 3003 shell -c "cd '$DATA_DIR' && HOME='$DATA_DIR' TMPDIR='$DATA_DIR' exec '$BIN' run -device '$DEVICE_ID'" >> "$LOG" 2>&1
    elapsed=$(($(date +%s) - start))
    if [ "$elapsed" -ge 60 ]; then
        delay=8
    fi
    sleep "$delay"
    delay=$((delay * 2))
    [ "$delay" -le 60 ] || delay=60
done
exit 0
