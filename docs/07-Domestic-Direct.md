# 07 国内直连：内核路由而非 mihomo TUN

## 1. 问题现象

- 国内域名解析后得到 `198.18.x.x` 假 IP；
- 国内流量进入 `stk-tun`，经 mihomo gVisor 用户态栈再转发出去；
- 国内下载只有约 2 MB/s，而路由器本机直连同一镜像约 3 MB/s。

## 2. 两个必要条件

国内流量要走内核直连，必须同时满足：

1. **客户端拿到真实 IP**：`dns.fake-ip-filter` 必须包含 `geosite:cn`；
2. **策略路由表有国内 throw 路由**：`cn-ipv4.txt` 必须存在且非空。

缺一不可。只有 throw 路由但客户端仍用假 IP，流量还是会进 TUN。

## 3. DNS 修复

```json
"dns": {
  "enhanced-mode": "fake-ip",
  "fake-ip-filter": ["...", "geosite:cn"],
  "nameserver": ["223.5.5.5", "119.29.29.29", "180.76.76.76"],
  "nameserver-policy": {
    "geosite:cn": ["223.5.5.5", "119.29.29.29", "180.76.76.76"]
  },
  "proxy-server-nameserver": ["https://doh.pub/dns-query"]
}
```

`geosite:cn` 需要 `geosite.dat` 放在 mihomo 配置目录。脚本通过 hook/supervise 自愈符号链接。

## 4. 路由修复

`gateway.sh` 在 rule 模式且 `cn-ipv4.txt` 非空时，向表 20277 写入：

```sh
ip route add throw <CN_CIDR> table 20277
```

表 20277 最后仍有：

```sh
default dev stk-tun
```

所以：

- 国内 IP → 命中 `throw` → 回落主路由表 → `default via <WAN_GW> dev <WAN_IF>`
- 境外 IP → 未命中 throw → `default dev stk-tun` → mihomo

## 5. 实测证据

### 路由选择

```text
ip route get <CN_IP> from <LAN_CLIENT> iif br0
→ via <WAN_GW> dev ppp0

ip route get <FOREIGN_IP> from <LAN_CLIENT> iif br0
→ dev stk-tun
```

### 20MB 国内下载计数器

| 接口 | 增量 |
| --- | ---: |
| `ppp0` RX | +25,268,060 字节 |
| `stk-tun` RX | +40 字节 |
| `stk-tun` TX | +40 字节 |

`STKFORWARD` 链仅增加 1 个包，属于探测流量，不是下载数据。

### conntrack

```text
src=<LAN_CLIENT> dst=<CN_IP> sport=... dport=443
src=<CN_IP> dst=<WAN_IP> sport=443 dport=...
```

回复方向直接是 `CN_IP → WAN_IP`，没有 `stk-tun`。

## 6. 结论

- **DNS**：仍由 mihomo 接管，但国内域名返回真实 IP。
- **数据**：国内流量走路由器内核转发/NAT，从 WAN 口直接出去，不经过 mihomo TUN。
- **境外流量**：继续走 mihomo TUN 与代理节点。

这也解释了国内速率从约 2 MB/s 提升到 30–38 MB/s 的原因。
