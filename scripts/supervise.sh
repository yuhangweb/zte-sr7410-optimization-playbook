#!/bin/sh
# SR7410 supervisor: system-info sampling + service watchdog + guarded reboot recovery.
# All state in flash (/usercfg), survives reboot. Launched by hook.sh.
# Design: mihomo restarts are handled LOCALLY (never reboot for a dead mihomo, because
# rebuilding the 57MB binary is slow and a reboot would interrupt it). Reboot recovery
# is reserved for a dead MANAGER after a long grace, with a persistent counter cap.
umask 077
ROOT=/usercfg/sr7410-toolkit
STATE=/UnifiedStorage/sr7410-toolkit
RUN=/DPITMP/sr7410-toolkit
MIRUN=/var/ext/bslot/sr7410-toolkit/mihomo
COUNTER="$ROOT/.reboot_attempts"
ERRMARK="$ROOT/.supervise_error"
LOG="$ROOT/.supervise.log"
SYSINFO="$ROOT/sysinfo.json"
MAX_REBOOT=2
GRACE=300
SAMPLE_INTERVAL=4

[ -f "$ROOT/.owner" ] || exit 0

own_pid() {
    p=$(cat "$1" 2>/dev/null)
    case "$p" in ''|*[!0-9]*) return 1;; esac
    kill -0 "$p" 2>/dev/null || return 1
    [ -r "/proc/$p/exe" ] || return 1
    exe=$(readlink "/proc/$p/exe" 2>/dev/null)
    case "$exe" in "$2"*) return 0;; *) return 1;; esac
}

sample_sysinfo() {
    [ -x "$ROOT/sysinfo.sh" ] || return 1
    tmp="$SYSINFO.tmp"
    "$ROOT/sysinfo.sh" > "$tmp" 2>/dev/null || { rm -f "$tmp"; return 1; }
    [ -s "$tmp" ] || { rm -f "$tmp"; return 1; }
    mv -f "$tmp" "$SYSINFO" || return 1
}

log() { echo "$(date -u +%FT%TZ 2>/dev/null) $1" >> "$LOG"; }

# RUN is tmpfs, created by service.sh boot in parallel. Wait for it.
i=0
while [ ! -d "$RUN" ] && [ "$i" -lt 30 ]; do sleep 1; i=$((i+1)); done
[ -d "$RUN" ] || mkdir -p "$RUN" 2>/dev/null || exit 0

# Single instance guard
mkdir "$RUN/supervise.lock" 2>/dev/null || exit 0
trap 'rmdir "$RUN/supervise.lock" 2>/dev/null; exit 0' 1 2 15
trap 'rmdir "$RUN/supervise.lock" 2>/dev/null' 0

# One recovery decision per boot, tracked in tmpfs (resets on reboot).
DECIDED="$RUN/.recovery_decided"
BOOT_SEEN="$RUN/.recovery_boot_seen"
if [ ! -f "$BOOT_SEEN" ]; then
    : > "$BOOT_SEEN"
    rm -f "$DECIDED"
    log "boot recovery window opened (grace=${GRACE}s)"
fi

STARTED=$(date +%s 2>/dev/null)
n=0
while [ -f "$ROOT/enabled" ]; do
    sample_sysinfo

    # Local watchdog: restart mihomo if dead (never reboot for this).
    if ! own_pid "$RUN/pids/mihomo" "$MIRUN/mihomo"; then
        [ -d "$RUN/restore.lock" ] || /bin/sh "$ROOT/service.sh" start mihomo >/dev/null 2>&1
    fi

    # Re-apply RPS to interfaces created AFTER boot hook ran (ppp0, stk-tun).
    # Idempotent: skip when already 3. Keeps dual-core softirq spreading.
    for DEV in ppp0 stk-tun; do
        p=/sys/class/net/$DEV/queues/rx-0/rps_cpus
        if [ -w "$p" ] && [ "$(cat "$p" 2>/dev/null)" != "3" ]; then
            printf '3' > "$p" 2>/dev/null
        fi
    done

    # Ensure geosite data survives mihomo component restore.
    GEO="$MIRUN/geosite.dat"
    [ -e "$GEO" ] || { rm -f "$GEO" 2>/dev/null; ln -s /Plugin/.sr7410-toolkit/geosite.dat "$GEO" 2>/dev/null; }

    # Refresh Loyalsoldier China IPv4 direct routes once per day.
    # On failure, retry after 1 hour instead of hammering the CDN every loop.
    CN_UPDATER="$ROOT/update-cn-routes.sh"
    CN_STAMP="$ROOT/.cn_routes_updated"
    if [ -x "$CN_UPDATER" ]; then
        cn_now=$(date +%s 2>/dev/null)
        case "$cn_now" in ''|*[!0-9]*) cn_now=0 ;; esac
        cn_last=$(cat "$CN_STAMP" 2>/dev/null)
        case "$cn_last" in ''|*[!0-9]*) cn_last=0 ;; esac
        if [ $((cn_now - cn_last)) -ge 86400 ]; then
            echo "$cn_now" > "$CN_STAMP" 2>/dev/null
            /bin/sh "$CN_UPDATER" >/dev/null 2>&1 || echo "$((cn_now - 82800))" > "$CN_STAMP" 2>/dev/null
        fi
    fi

    # Recovery decision: only once, after long grace, only for a DEAD MANAGER,
    # and never while a restore is writing.
    if [ ! -f "$DECIDED" ]; then
        now=$(date +%s 2>/dev/null)
        elapsed=$((now - STARTED)); [ "$elapsed" -ge 0 ] || elapsed=0
        if [ "$elapsed" -ge "$GRACE" ] && [ ! -d "$RUN/restore.lock" ]; then
            : > "$DECIDED"
            if own_pid "$RUN/pids/manager" "$RUN/manager/toolkit-manager"; then
                rm -f "$COUNTER" "$ERRMARK"
                log "manager healthy; recovery counters cleared"
            else
                attempts=$(cat "$COUNTER" 2>/dev/null)
                case "$attempts" in ''|*[!0-9]*) attempts=0;; esac
                if [ "$attempts" -lt "$MAX_REBOOT" ]; then
                    attempts=$((attempts+1)); echo "$attempts" > "$COUNTER"
                    log "manager dead: recovery reboot $attempts/$MAX_REBOOT"
                    sync; reboot >/dev/null 2>&1 &
                else
                    echo "manager dead; auto-recovery stopped after $attempts reboots; manual check required" > "$ERRMARK"
                    log "recovery limit reached ($attempts); stopped"
                fi
            fi
        fi
    fi

    n=$((n+1))
    sleep "$SAMPLE_INTERVAL"
done
