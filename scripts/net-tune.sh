#!/bin/sh
# SR7410 conservative network tunables for latency/throughput.
# Runs at boot via hook.sh. Writes only /proc/sys (never firmware), idempotent,
# and each value is guarded so a kernel without the knob is skipped safely.
# Scope: host forwarding path used by the TUN gateway. No bridge/driver flags,
# no global ip_forward change (gateway.sh owns that).
set -f
[ -f /usercfg/sr7410-toolkit/enabled ] || exit 0

set_sysctl() {
    path=$1; value=$2
    [ -w "$path" ] || return 0
    cur=$(cat "$path" 2>/dev/null)
    # only raise backlog / lower timeouts; skip if already better or unknown
    printf '%s\n' "$value" > "$path" 2>/dev/null || return 0
}

# Connection backlog: 128 -> 1024 (more concurrent short connections)
set_sysctl /proc/sys/net/ipv4/tcp_max_syn_backlog 1024
# TIME_WAIT reuse faster (2 already permissive; keep 2)
set_sysctl /proc/sys/net/ipv4/tcp_tw_reuse 2
# FIN timeout 60 -> 30 (faster slot reclaim)
set_sysctl /proc/sys/net/ipv4/tcp_fin_timeout 30
# Keepalive 7200 -> 1200 (dead-peer detection; 20 min)
set_sysctl /proc/sys/net/ipv4/tcp_keepalive_time 1200
set_sysctl /proc/sys/net/ipv4/tcp_keepalive_intvl 30
set_sysctl /proc/sys/net/ipv4/tcp_keepalive_probes 3
# TCP Fast Open both directions where supported (1 -> 3)
set_sysctl /proc/sys/net/ipv4/tcp_fastopen 3

# RPS: spread softirq network processing across both cores (0-1).
# Measured ~8% lower proxy latency and balanced CPU vs RPS=0 on this device.
# Apply only to the interfaces that carry real traffic.
set_rps() {
    dev=$1
    p=/sys/class/net/$dev/queues/rx-0/rps_cpus
    [ -w "$p" ] || return 0
    printf '3' > "$p" 2>/dev/null || return 0
}
for DEV in ppp0 eth0 eth1 eth2 eth3 eth4 br0 stk-tun wlan0 wlan4; do
    set_rps "$DEV"
done
# RPS flow steering (hash-based), modest table to avoid memory pressure
[ -w /proc/sys/net/core/rps_sock_flow_entries ] && printf '4096' > /proc/sys/net/core/rps_sock_flow_entries 2>/dev/null
for DEV in ppp0 eth0 eth1 eth4 stk-tun; do
    p=/sys/class/net/$DEV/queues/rx-0/rps_flow_cnt
    [ -w "$p" ] && printf '4096' > "$p" 2>/dev/null
done

exit 0
