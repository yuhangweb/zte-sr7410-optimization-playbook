#!/usr/bin/env python3
"""Replicate the enhanced manager's localizeDoc() offline, to produce
mihomo.yaml + subscription.yaml cache from a raw Clash.Meta subscription."""
import sys, os, json, yaml
from pathlib import Path

SUB = Path(sys.argv[1]).read_text(encoding="utf-8")
CACHE_PATH = "/UnifiedStorage/sr7410-toolkit/subscription.yaml"
MIHOMO_RUNTIME = "/var/ext/bslot/sr7410-toolkit/mihomo"
# Supplied via environment; never hardcode device-specific values in a public repo.
LANIP = os.environ.get("ROUTER_IP", "192.0.2.1")
SECRET = os.environ.get("MIHOMO_SECRET", "")
if not SECRET:
    raise SystemExit("set MIHOMO_SECRET to the toolkit manager token before running")

src = yaml.safe_load(SUB)
cfg = dict(src)

# 1. collect proxies from both sources
all_proxies, seen = [], set()
def add(p):
    if not isinstance(p, dict): return
    n, k = p.get("name"), p.get("type")
    if n and k and (n, k) not in seen:
        seen.add((n, k)); all_proxies.append(p)

for p in src.get("proxies", []) or []: add(p)

# 2. collect inline payloads, convert all providers to file type
new_providers = {}
for name, pv in (src.get("proxy-providers") or {}).items():
    if not isinstance(pv, dict): continue
    for p in pv.get("payload", []) or []: add(p)
    np = {"type": "file", "path": CACHE_PATH, "interval": 300}
    if "health-check" in pv: np["health-check"] = pv["health-check"]
    new_providers[name] = np

if not all_proxies:
    raise SystemExit("no proxies found")
if len(all_proxies) > 4000:
    raise SystemExit("too many proxies")

cfg["proxy-providers"] = new_providers

# main provider = first use reference in proxy-groups that exists
main_provider = "subscription"
for g in cfg.get("proxy-groups", []) or []:
    if not isinstance(g, dict): continue
    for u in g.get("use", []) or []:
        if u in new_providers:
            main_provider = u; break
    if main_provider != "subscription": break
if main_provider not in new_providers:
    main_provider = sorted(new_providers)[0]

# add "subscription" provider only if referenced
need_sub = any(
    u == "subscription"
    for g in (cfg.get("proxy-groups") or []) if isinstance(g, dict)
    for u in (g.get("use", []) or [])
)
if need_sub and "subscription" not in new_providers:
    new_providers["subscription"] = {"type": "file", "path": CACHE_PATH, "interval": 300}

# 4. rule-providers: CDN rewrite + local path + proxy
for name, rp in (cfg.get("rule-providers") or {}).items():
    if not isinstance(rp, dict): continue
    url = rp.get("url", "")
    url = url.replace("raw.githubusercontent.com/Loyalsoldier/clash-rules/release/",
                      "cdn.jsdelivr.net/gh/Loyalsoldier/clash-rules@release/", 1)
    url = url.replace("raw.githubusercontent.com/Loyalsoldier/clash-rules/master/",
                      "cdn.jsdelivr.net/gh/Loyalsoldier/clash-rules@master/", 1)
    rp["url"] = url
    rp["path"] = f"{MIHOMO_RUNTIME}/ruleset/{name}.yaml"
    rp["proxy"] = "PROXY"
    rp.setdefault("interval", 86400)

# 5. app-owned fields
cfg.update({
    "allow-lan": True, "bind-address": LANIP,
    "external-controller": f"{LANIP}:9090",
    "external-ui": f"{MIHOMO_RUNTIME}/ui",
    "secret": SECRET, "port": 0, "socks-port": 0, "mixed-port": 7890,
    "redir-port": 0, "tproxy-port": 0, "log-level": "warning",
    "profile": {"store-fake-ip": False, "store-selected": True},
})
cfg["tun"] = {"enable": True, "device": "stk-tun", "stack": "gvisor", "mtu": 1400,
    "auto-detect-interface": False, "auto-redirect": False, "auto-route": False,
    "dns-hijack": ["any:53"], "inet4-address": ["198.18.0.1/30"], "inet6-address": []}
dns = cfg.get("dns") or {}
dns.update({"enhanced-mode": "fake-ip", "fake-ip-range": "198.18.0.1/16",
            "listen": "0.0.0.0:1053", "enable": True})
dns.setdefault("nameserver", ["https://doh.pub/dns-query", "https://dns.alidns.com/dns-query"])
cfg["dns"] = dns

# 6. ensure PROXY group & valid use refs
groups = cfg.get("proxy-groups") or []
has_proxy = False
for g in groups:
    if not isinstance(g, dict): continue
    if g.get("name") == "PROXY": has_proxy = True
    uses = g.get("use")
    if uses is not None:
        valid = [u for u in uses if u in new_providers]
        if valid: g["use"] = valid
        elif g.get("type") in ("url-test", "fallback", "load-balance"):
            g["use"] = [main_provider]
if not has_proxy:
    groups.append({"name": "PROXY", "type": "select", "proxies": ["DIRECT", "AUTO"], "use": [main_provider]})
cfg["proxy-groups"] = groups

# outputs
cache = yaml.safe_dump({"proxies": all_proxies}, allow_unicode=True, sort_keys=False)
Path(sys.argv[2]).write_text(cache, encoding="utf-8")
Path(sys.argv[3]).write_text(json.dumps(cfg, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")

print(f"proxies={len(all_proxies)} main_provider={main_provider} rule_providers={len(cfg.get('rule-providers',{}))}")
print(f"groups={[g.get('name') for g in groups]}")
