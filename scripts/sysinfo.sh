#!/bin/sh
# SR7410 system info collector. Emits JSON to stdout; caller persists to flash.
# Uses only stock tools: iw, awk, sed, grep, cat, ip, df. No jq/python needed.
set -f
ROOT=/usercfg/sr7410-toolkit

rtxt() { [ -r "$1" ] && cat "$1" 2>/dev/null || true; }

# --- CPU / temperature / load / uptime ---
temp=$(rtxt /proc/tempsensor | awk '/temper value/ {gsub(/[^0-9]/,"",$3); print $3; exit}')
[ -n "$temp" ] || temp=0
cpu_line=$(rtxt /proc/cpuusage)
cpu0=$(echo "$cpu_line" | awk -F'[:,%]' '/\[0\]/{gsub(/ /,"",$2);print $2}')
cpu1=$(echo "$cpu_line" | awk -F'[:,%]' '/\[1\]/{gsub(/ /,"",$2);print $2}')
[ -n "$cpu0" ] || cpu0=0; [ -n "$cpu1" ] || cpu1=0
model=$(rtxt /proc/cpuinfo | awk -F': ' '/Hardware|model name/{print $2;exit}')
[ -n "$model" ] || model="ZTE ZX279133 (Cortex-A53)"
load1=$(rtxt /proc/loadavg | awk '{print $1}'); load5=$(rtxt /proc/loadavg | awk '{print $2}'); load15=$(rtxt /proc/loadavg | awk '{print $3}')
uptime_s=$(rtxt /proc/uptime | awk '{print $1}'); uptime_s=${uptime_s%.*}; [ -n "$uptime_s" ] || uptime_s=0

# --- memory ---
mem_total=$(rtxt /proc/meminfo | awk '/MemTotal/{print $2;exit}')
mem_free=$(rtxt /proc/meminfo | awk '/MemFree/{print $2;exit}')
mem_avail=$(rtxt /proc/meminfo | awk '/MemAvailable/{print $2;exit}')
mem_cached=$(rtxt /proc/meminfo | awk '/^Cached:/{print $2;exit}')
[ -n "$mem_avail" ] || mem_avail=$mem_free
mem_total_m=$((mem_total/1024)); mem_free_m=$((mem_free/1024)); mem_avail_m=$((mem_avail/1024)); mem_cached_m=$((mem_cached/1024))
mem_used_m=$((mem_total_m - mem_free_m - mem_cached_m)); [ "$mem_used_m" -ge 0 ] || mem_used_m=0

# --- wifi chip count ---
wifi_chips=$(for d in $(ls /sys/bus/pci/devices/ 2>/dev/null); do v=$(rtxt "/sys/bus/pci/devices/$d/vendor"); dev=$(rtxt "/sys/bus/pci/devices/$d/device"); [ "$v" = "0x17cb" ] && [ "$dev" = "0x1109" ] && echo x; done | wc -l)

radio_json() {
  iface=$1; label=$2
  info=$(iw dev "$iface" info 2>/dev/null)
  [ -n "$info" ] || { printf '{"label":"%s","iface":"%s","up":false}' "$label" "$iface"; return; }
  ssid=$(echo "$info" | awk '/ssid /{sub(/^[[:space:]]*ssid /,"");print;exit}')
  chan=$(echo "$info" | awk '/channel /{print $2;exit}')
  freq=$(echo "$info" | awk '/channel /{gsub(/[()]/,"",$3);print $3;exit}')
  width=$(echo "$info" | awk '/channel /{gsub(/,/,"",$6);print $6;exit}')
  txp=$(echo "$info" | awk '/txpower /{print $2;exit}')
  # Count clients via hostapd_cli (this driver does NOT expose stations via iw).
  # Sum all hostapd BSSIDs on the same band.
  clients=$(hostapd_cli -i "$iface" -p /var/run/hostapd-wifi0 all_sta 2>/dev/null | grep -c '^[0-9a-f]')
  c1=$(hostapd_cli -i "$iface" -p /var/run/hostapd-wifi1 all_sta 2>/dev/null | grep -c '^[0-9a-f]')
  clients=$((clients + c1))
  for d in /var/run/hostapd-wifi0 /var/run/hostapd-wifi1; do
    for w in $(ls /sys/class/net/ 2>/dev/null | grep -E '^wlan[0-9]+$'); do
      [ "$w" = "$iface" ] && continue
      [ -S "$d/$w" ] || continue
      wf=$(iw dev "$w" info 2>/dev/null | awk '/channel /{gsub(/[()]/,"",$3);print $3;exit}')
      same=0
      if [ -n "$wf" ] && [ -n "$freq" ]; then
        if [ "$freq" -ge 5000 ] 2>/dev/null && [ "$wf" -ge 5000 ] 2>/dev/null; then same=1; fi
        if [ "$freq" -lt 3000 ] 2>/dev/null && [ "$wf" -lt 3000 ] 2>/dev/null; then same=1; fi
      fi
      [ "$same" = 1 ] || continue
      c=$(hostapd_cli -i "$w" -p "$d" all_sta 2>/dev/null | grep -c '^[0-9a-f]')
      clients=$((clients + c))
    done
  done
  noise=$(iw dev "$iface" survey dump 2>/dev/null | awk '/noise:/{print $2;exit}')
  sig=$(hostapd_cli -i "$iface" -p /var/run/hostapd-wifi0 all_sta 2>/dev/null | awk -F= '/signal=/{print $2;exit}')
  [ -n "$sig" ] || sig=$(hostapd_cli -i "$iface" -p /var/run/hostapd-wifi1 all_sta 2>/dev/null | awk -F= '/signal=/{print $2;exit}')
  printf '{"label":"%s","iface":"%s","up":true,"ssid":"%s","channel":%s,"freq_mhz":%s,"width":"%s","txpower_dbm":%s,"clients":%s,"noise_dbm":%s,"signal_dbm":%s}' \
    "$label" "$iface" "$ssid" "${chan:-0}" "${freq:-0}" "$width" "${txp:-0}" "${clients:-0}" "${noise:-0}" "${sig:-0}"
}

band2=""; band5=""
for i in $(ls /sys/class/net/ 2>/dev/null | grep -E '^wlan[0-9]+$'); do
  inf=$(iw dev "$i" info 2>/dev/null)
  f=$(echo "$inf" | awk '/channel /{gsub(/[()]/,"",$3);print $3;exit}')
  s=$(echo "$inf" | awk '/ssid /{sub(/^[[:space:]]*ssid /,"");print;exit}')
  [ -n "$s" ] || continue
  if [ -n "$f" ] && [ "$f" -ge 5000 ] 2>/dev/null && [ -z "$band5" ]; then band5=$i; fi
  if [ -n "$f" ] && [ "$f" -lt 3000 ] 2>/dev/null && [ -z "$band2" ]; then band2=$i; fi
done
[ -n "$band2" ] || band2=wlan0
[ -n "$band5" ] || band5=wlan4
r2=$(radio_json "$band2" "2.4GHz")
r5=$(radio_json "$band5" "5GHz")

# --- ethernet ports (stock firmware: eth0=WAN, eth1=LAN1 2.5G, eth2-4=LAN2-4 1G) ---
port_json() {
  dev=$1; label=$2; rated=$3
  carrier=$(rtxt /sys/class/net/$dev/carrier)
  up=false; [ "$carrier" = "1" ] && up=true
  # driver may report actual speed; if absent/0, fall back to the port's rated speed when link is up
  speed=$(rtxt /sys/class/net/$dev/speed 2>/dev/null)
  case "$speed" in ''|0|*[!0-9]*) speed=0;; esac
  [ "$speed" -gt 0 ] 2>/dev/null || { [ "$up" = true ] && speed=$rated; }
  printf '{"dev":"%s","label":"%s","up":%s,"speed":%s,"rated":%s}' "$dev" "$label" "$up" "${speed:-0}" "$rated"
}
p_wan=$(port_json ppp0 "WAN (PPPoE)" 2500)
p_l1=$(port_json eth1 "LAN1" 2500)
p_l2=$(port_json eth2 "LAN2" 1000)
p_l3=$(port_json eth3 "LAN3" 1000)
p_l4=$(port_json eth4 "LAN4" 1000)

# --- upstream WAN IPv4 / IPv6 ---
wan_ip4=$(ip -4 addr show dev ppp0 2>/dev/null | awk '/inet /{print $2;exit}')
wan_peer=$(ip -4 addr show dev ppp0 2>/dev/null | awk '/inet /{print $4;exit}')
wan_ip6=$(ip -6 addr show dev ppp0 2>/dev/null | awk '/inet6 /{print $2;exit}')
gw4=$(ip -4 route show default 2>/dev/null | awk '/default via/{print $3;exit}')
gw6=$(ip -6 route show default 2>/dev/null | awk '/default via/{print $3;exit}')

# --- conntrack / connections ---
conn_total=$(wc -l < /proc/net/nf_conntrack 2>/dev/null); conn_total=${conn_total:-0}
conn_tcp=$(awk '{for(i=1;i<=NF;i++)if($i=="tcp"){t++;break}}END{print t+0}' /proc/net/nf_conntrack 2>/dev/null)
conn_udp=$(awk '{for(i=1;i<=NF;i++)if($i=="udp"){u++;break}}END{print u+0}' /proc/net/nf_conntrack 2>/dev/null)

# --- interface traffic (rx/tx bytes + packets) ---
dev_line() { rtxt /proc/net/dev | awk -v d="$1" '$1==d":"{print $2,$3,$10,$11;exit}'; }
ppp=$(dev_line ppp0); br=$(dev_line br0)
ppp_rx=$(echo $ppp | awk '{print $1}'); ppp_tx=$(echo $ppp | awk '{print $3}')
br_rx=$(echo $br | awk '{print $1}'); br_tx=$(echo $br | awk '{print $3}')
[ -n "$ppp_rx" ] || ppp_rx=0; [ -n "$ppp_tx" ] || ppp_tx=0

# --- per-partition storage (jffs2 flash + key tmpfs) ---
df_json() {
  rtxt /proc/mounts | grep -E "jffs2|tmpfs" | while read dev mp fstype opts rest; do
    case "$mp" in /sys/fs/cgroup) continue;; esac
    line=$(df -k "$mp" 2>/dev/null | awk 'NR==2{print $2,$3,$4,$5}')
    [ -n "$line" ] || continue
    tot=$(echo $line|awk '{print $1}'); used=$(echo $line|awk '{print $2}'); avail=$(echo $line|awk '{print $3}'); pct=$(echo $line|awk '{print $4}')
    printf '{"mount":"%s","fs":"%s","total_kib":%s,"used_kib":%s,"avail_kib":%s,"use_pct":"%s"}\n' "$mp" "$fstype" "$tot" "$used" "$avail" "$pct"
  done
}
disks=""
for d in $(df_json); do
  if [ -z "$disks" ]; then disks="$d"; else disks="$disks,$d"; fi
done

# Beijing time (UTC+8), no Z suffix
ts=$(date -u -d @$(($(date -u +%s)+28800)) +%Y-%m-%dT%H:%M:%S 2>/dev/null)
chip_label="${wifi_chips}x Qualcomm QCN6224 (Wi-Fi 7)"

printf '{"sampled_at":"%s","uptime_s":%s,"load":[%s,%s,%s],"cpu":{"model":"%s","temp_c":%s,"usage0":%s,"usage1":%s},"memory":{"total_kib":%s,"free_kib":%s,"available_kib":%s,"cached_kib":%s,"total_mb":%s,"free_mb":%s,"available_mb":%s,"cached_mb":%s,"used_mb":%s},"wifi":{"chip_count":%s,"chip":"%s","radio2g":%s,"radio5g":%s},"ethernet":{"ports":[%s,%s,%s,%s,%s]},"wan":{"ipv4":"%s","peer":"%s","ipv6":"%s","gateway_v4":"%s","gateway_v6":"%s"},"connections":{"conntrack_total":%s,"tcp":%s,"udp":%s,"wan_rx_bytes":%s,"wan_tx_bytes":%s,"lan_rx_bytes":%s,"lan_tx_bytes":%s},"storage":[%s]}\n' \
  "$ts" "$uptime_s" "$load1" "$load5" "$load15" "$model" "$temp" "$cpu0" "$cpu1" \
  "$mem_total" "$mem_free" "$mem_avail" "$mem_cached" "$mem_total_m" "$mem_free_m" "$mem_avail_m" "$mem_cached_m" "$mem_used_m" \
  "$wifi_chips" "$chip_label" "$r2" "$r5" "$p_wan" "$p_l1" "$p_l2" "$p_l3" "$p_l4" \
  "$wan_ip4" "$wan_peer" "$wan_ip6" "$gw4" "$gw6" \
  "$conn_total" "$conn_tcp" "$conn_udp" "$ppp_rx" "$ppp_tx" "$br_rx" "$br_tx" "$disks"
