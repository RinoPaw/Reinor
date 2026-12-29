#!/system/bin/sh
# Verify the final identity before opening the Agent directory.
umask 077
[ "$(id -u)" = 2000 ] && [ "$(id -g)" = 2000 ] || exit 125
grep -Eq '^CapEff:[[:space:]]*0+$' "/proc/$$/status" || exit 125
groups=" $(id -G) "
[ -n "$REQUIRED_GROUPS" ] || exit 125
for gid in $REQUIRED_GROUPS; do
    case "$groups" in *" $gid "*) ;; *) exit 125 ;; esac
done

# Some Android builds deny even the manager access to the shell directory.
cd "$DATA_DIR" || exit 1
[ ! -e .stop ] || exit 124
[ -x ./reinor-agent ] || exit 1
export HOME="$DATA_DIR" TMPDIR="$DATA_DIR"
if [ -f agent.log ] && [ "$(wc -c < agent.log)" -gt 1048576 ]; then
    mv agent.log agent.log.previous
fi
exec ./reinor-agent run -device "$DEVICE_ID" >>agent.log 2>&1
