#!/bin/sh
# Refresh the China IPv4 bypass table from Loyalsoldier/clash-rules.
# Upstream rebuilds cncidr.txt daily (Beijing 06:30); this script extracts IPv4
# CIDRs from the rule-provider payload and re-applies the gateway policy routes.
set -f
ROOT=/usercfg/sr7410-toolkit
DST="$ROOT/cn-ipv4.txt"
TMP="$ROOT/.cn-ipv4.tmp"
STAMP="$ROOT/.cn_routes_updated"
LOG="$ROOT/.cn_routes_update.log"
URL="https://cdn.jsdelivr.net/gh/Loyalsoldier/clash-rules@release/cncidr.txt"

log() { echo "$(date -u +%FT%TZ 2>/dev/null) $1" >> "$LOG"; }

raw=$(curl -k --noproxy '*' -fsSL --connect-timeout 5 --max-time 60 "$URL" 2>/dev/null)
if [ -z "$raw" ]; then
    log "fetch failed: $URL"
    exit 1
fi

printf '%s\n' "$raw" | awk '
{
    line=$0
    sub(/^[[:space:]]*-[[:space:]]*/, "", line)
    gsub(/[\047\042]/, "", line)
    if (line ~ /^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\/[0-9]+$/) print line
}' > "$TMP"

count=$(wc -l < "$TMP" 2>/dev/null)
case "$count" in ''|*[!0-9]*) count=0 ;; esac
if [ "$count" -lt 3000 ]; then
    log "refusing bad payload: only $count IPv4 routes"
    rm -f "$TMP"
    exit 1
fi

chmod 600 "$TMP" 2>/dev/null || exit 1
mv -f "$TMP" "$DST" || { rm -f "$TMP"; exit 1; }
sync
date +%s > "$STAMP" 2>/dev/null
log "updated $count IPv4 routes from $URL"

# Force the gateway guard to rebuild table 20277 with the new throw routes.
/bin/sh "$ROOT/gateway.sh" detach mihomo >/dev/null 2>&1
exit 0
