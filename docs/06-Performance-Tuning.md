# 06 性能调优

## 1. Mihomo 配置层

脚本：`scripts/optimize_mihomo.py`，输入/输出为完整 JSON 配置。

| 配置项 | 取值 | 目的 |
| --- | --- | --- |
| `dns.fake-ip-filter` | 追加 `geosite:cn` 与本地/NTP/探测域名 | 国内域名返回真实 IP，减少异常与重试 |
| `dns.cache-size` | `4096` | 降低重复解析 |
| `dns.cache-expiration` | `60` | 兼顾缓存收益与 IP 变化 |
| `tun.gso` | `true` | 提升 TUN 吞吐 |
| `tun.gso-max-size` | `65536` | 减少拷贝 |
| `tcp-concurrent` | `true` | 并发建连，降低慢节点拖尾 |
| `unified-delay` | `true` | 统一延迟测试口径 |
| `inbound-tfo` | `true` | 入站 TCP Fast Open |
| `keep-alive-idle` | `100` | 保持常用代理连接 |
| `keep-alive-interval` | `30` | 保活间隔 |
| `sniffer.sniff` | TLS `443,8443`，HTTP `80` | 改善规则匹配 |
| `profile.store-selected` | `true` | 重启保留节点选择 |
| `log-level` | `warning` | 降低日志 I/O |

不要动 app-owned 字段：`external-controller`、`secret`、`bind-address`、`allow-lan`、`tun.device/stack`、`dns.listen/fake-ip-range/enhanced-mode`、`proxy-providers` 的本地 file path。

## 2. 路由器运行时层

脚本：`scripts/net-tune.sh`，只写 `/proc/sys` 与 sysfs，不写固件。

### sysctl

| 参数 | 值 |
| --- | --- |
| `tcp_max_syn_backlog` | `1024` |
| `tcp_tw_reuse` | `2` |
| `tcp_fin_timeout` | `30` |
| `tcp_keepalive_time` | `1200` |
| `tcp_keepalive_intvl` | `30` |
| `tcp_keepalive_probes` | `3` |
| `tcp_fastopen` | `3` |

### RPS

设备为双核 `cpu0-1`，掩码 `3`：

- `rps_cpus=3`：`ppp0 eth0 eth1 eth2 eth3 eth4 br0 stk-tun wlan0 wlan4`
- `rps_sock_flow_entries=4096`
- `rps_flow_cnt=4096`：关键接口

四核用 `15`，八核用 `255`，不要照抄 `3`。

`ppp0` 与 `stk-tun` 在启动 hook 执行时通常尚未创建，`supervise.sh` 每轮幂等补写 RPS。

## 3. 验证

```sh
for d in ppp0 eth0 stk-tun; do
  printf '%s=' "$d"; cat "/sys/class/net/$d/queues/rx-0/rps_cpus"
done
cat /proc/sys/net/core/rps_sock_flow_entries
cat /proc/sys/net/ipv4/tcp_fastopen
```

代理延迟通过 Mihomo API 的 `/group/AUTO/delay` 验证。

## 4. 回退

- 恢复备份配置，删除新增键后 `mihomo -t` 校验并重启核心；
- 从 hook 移除 `net-tune.sh`；
- 将接口 `rps_cpus` 写回 `0`；
- 不要为了“立刻看到默认值”而重启，如果正在恢复大二进制，重启会打断写入。
