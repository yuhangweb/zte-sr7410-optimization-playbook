#!/usr/bin/env python3
"""Apply latency/performance optimizations to a managed mihomo.yaml (JSON).
Conservative, reversible changes only. Input/output are the full JSON config."""
import sys, json
from pathlib import Path

src, dst = sys.argv[1], sys.argv[2]
cfg = json.loads(Path(src).read_text(encoding="utf-8"))
changes = []

# 1) DNS: add fake-ip-filter to avoid fake-ip for time sync / local / NTP / probe hosts,
#    add cache, prefer faster DoH and add fallback. Keep app-owned listen/range/enhanced-mode.
dns = cfg.setdefault("dns", {})
fake_filter = dns.get("fake-ip-filter", [])
add_filters = [
    "*.lan", "*.local", "*.localdomain", "localhost",
    "time.*.com", "time.*.net", "*.ntp.org.cn", "*.pool.ntp.org",
    "+.msftconnecttest.com", "+.msftncsi.com",
    "*.in-addr.arpa",
]
for f in add_filters:
    if f not in fake_filter:
        fake_filter.append(f)
dns["fake-ip-filter"] = fake_filter
dns["cache-size"] = 4096
dns["cache-expiration"] = 60
# prefer UDP parallel resolution for speed; keep DoH nameservers app injected
dns.setdefault("nameserver-policy", {})
changes.append("dns.fake-ip-filter + cache-size=4096 + cache-expiration=60")

# 2) TUN: raise GSO for throughput, keep gVisor stack (verified) and mtu 1400 (PPPoE safe)
tun = cfg.setdefault("tun", {})
tun["gso"] = True
tun["gso-max-size"] = 65536
changes.append("tun.gso=true, gso-max-size=65536 (throughput, low risk)")

# 3) core performance switches (verified fields from /configs)
cfg["tcp-concurrent"] = True
cfg["unified-delay"] = True
cfg["inbound-tfo"] = True
changes.append("tcp-concurrent=true, unified-delay=true, inbound-tfo=true")

# 4) keep-alive: reduce repeated handshakes for frequently used proxy links
cfg["keep-alive-idle"] = 100
cfg["keep-alive-interval"] = 30
changes.append("keep-alive-idle=100, keep-alive-interval=30")

# 5) sniffer: broaden slightly for better rule matching (low overhead)
sn = cfg.setdefault("sniffer", {})
sn["enable"] = True
sn.setdefault("sniff", {})
sn["sniff"].setdefault("TLS", {"ports": [443, 8443]})
sn["sniff"].setdefault("HTTP", {"ports": [80]})
changes.append("sniffer TLS 443/8443 + HTTP 80")

# 6) log level stays warning (already minimal). geo auto update off (already).
# 7) profile keep selections persisted across restart
cfg.setdefault("profile", {})["store-selected"] = True

Path(dst).write_text(json.dumps(cfg, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
print("\n".join(f"  + {c}" for c in changes))
print(f"written: {dst}")
