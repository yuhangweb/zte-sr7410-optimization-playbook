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

## 7. 关键：订阅更新与国内直连必须解耦（血的教训）

### 现象

一次手动/定时「全量导入订阅」后，国内速率从 30+ MB/s 掉回约 40 Mbps（假 IP 复现）。

### 根因

manager 的 `refreshSubscriptions()` 从订阅源**重建整个 mihomo.yaml**，只应用
`merge.yaml` 里的字段。此前把 DNS 优化、`geosite:cn`、`cncidr` 规则、性能开关
**直接写进了 mihomo.yaml**，订阅更新时全部被覆盖：

- `dns.fake-ip-filter` 丢了 `geosite:cn` → 国内域名重新拿到 `198.18.x.x`；
- `cncidr` rule-provider 与 `RULE-SET,cncidr,DIRECT` 消失；
- DNS 退回订阅源的 DoH，冷查询变慢。

内核层路由表（table 20277 的 4144 条 throw）其实没坏——但客户端拿的是假 IP，
流量又进了 TUN，等于国内直连在 mihomo 层被推翻。

### 正确做法：把本机优化固化到 merge.yaml

`config-templates/merge.example.yaml` 就是已验证的生产模板。要点：

```yaml
dns:
  nameserver: [223.5.5.5, 119.29.29.29, 180.76.76.76]
  nameserver-policy: { geosite:cn: [223.5.5.5, 119.29.29.29, 180.76.76.76] }
  fake-ip-filter: [..., geosite:cn]
  cache-size: 4096
rule-providers:
  cncidr: {type: http, behavior: ipcidr, url: <jsdelivr cncidr.txt>, path: <ruleset/cncidr.yaml>, proxy: PROXY}
prepend-rules:
  - RULE-SET,cncidr,DIRECT     # 只放本 merge 自己定义的 provider，避免依赖订阅源规则集名称
tun: {gso: true, gso-max-size: 65536}
tcp-concurrent: true
unified-delay: true
inbound-tfo: true
```

`applyMerge` 语义：`rules/proxies/proxy-groups` 整体替换；`prepend-rules` 插入头部；
`dns/tun/rule-providers` 等 map 深度合并。**只 insert 自己确定存在的 provider**，
否则订阅源变化可能让 `mihomo -t` 校验失败 → 全量导入失败。

### 两条更新链互不干扰

| 更新链 | 触发 | 写入 | 不碰 |
| --- | --- | --- | --- |
| mihomo 订阅 | manager 每天 04:30 / 手动 | mihomo.yaml、subscription.yaml（经 merge 注入优化） | cn-ipv4.txt |
| 国内直连路由 | supervise 每 24h | cn-ipv4.txt、table 20277、时间戳 | mihomo.yaml |

验证：`update-cn-routes.sh` 对 `mihomo.yaml` 的引用数为 0。

### API 落地

```sh
# 保存 merge（订阅更新时自动应用）
curl -X POST -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d "{\"payload\": $(json_escape merge.yaml)}" \
  http://<ROUTER_LAN_IP>:18080/api/config/merge

# 立即应用（不下载订阅）
curl -X POST -H "Authorization: Bearer $TOKEN" -d '{}' \
  http://<ROUTER_LAN_IP>:18080/api/config/merge/apply
```

注意：manager 只监听 LAN IP（`<ROUTER_LAN_IP>:18080`，即路由器自身），不监听 `127.0.0.1`；
接口要求 JSON body 且 `DisallowUnknownFields`。

### 验证判据

全量导入后应仍然满足：

```text
grep -c geosite:cn mihomo.yaml      # >=2
grep -c cncidr mihomo.yaml          # >=4
rules[0] == RULE-SET,cncidr,DIRECT
DNS: 国内域名 -> 真实IP(157.x/101.x) / 国外域名 -> 198.18.x.x
```

## 8. 定时刷新失败的排查

manager 面板 `/api/status` 的 `subscriptionSchedule.lastResult` 会显示最近一次
（定时或手动）导入结果。定时刷新在 `scheduleLoop()` 里按北京时间 04:30 触发。

失败常见原因（按 `refreshSubscriptions()` 代码路径）：

1. **订阅下载失败**：订阅服务器在该时段临时不可达 → `订阅下载失败，请检查网络与证书`；
2. **校验失败**：`mihomo -t` 40s 超时或规则集引用不存在 → `Mihomo 校验失败：...`；
3. **核心重启失败**：`service.sh restart mihomo` 90s 超时（重启时并发下载大规则集、
   bslot 写入慢）→ `核心重启失败，已尝试恢复原配置：...`。

关键点：失败会触发内部 `rollback()` 恢复原配置并重启核心，**不会重启整机**，
所以服务不会长时间中断。但 `lastResult` 会被下一次成功的手工导入覆盖，
排查要及时抓。建议部署后核对 `lastResult` 与 `subscriptions.json` 的 `lastOk`。
