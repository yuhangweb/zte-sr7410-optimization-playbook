# 03 Mihomo 重构与规则本地化

## 1. 内核

- 使用官方 `mihomo` v1.19.35。
- 校验下载文件 SHA256，以实际下载文件为准。
- 解压后确认 ELF64 AArch64，machine=183。
- 当前设备的二进制 hash 与官方发行版一致，无需替换内核；重构的是配置与规则集。

## 2. 配置本地化

脚本：`scripts/localize_subscription.py`

将 Clash.Meta 订阅转换为本机完整配置：

- `proxy-providers.*.payload`（inline）提取为本地 file provider；
- 缓存所有节点到 `<STATE_DIR>/subscription.yaml`；
- 保留订阅的 `proxy-groups`、`rules`、`rule-providers`、`dns`、`sniffer`；
- 规则集 URL 中的 `raw.githubusercontent.com` 改为可达 CDN 镜像；
- 每个规则集加 `proxy: PROXY`，通过代理下载；
- 注入 app-owned 字段：
  - `allow-lan` / `bind-address`
  - `external-controller` / `secret` / `external-ui`
  - `tun`
  - `dns` fake-ip 与监听端口
  - `profile`

## 3. 配置校验

```sh
HOME=<RUN_DIR> XDG_CONFIG_HOME=<RUN_DIR>/.config \
SAFE_PATHS=<CONTROL_DIR>:<STATE_DIR>:<RUN_DIR>:<MIHOMO_RUN_DIR> \
<MIHOMO_RUN_DIR>/mihomo -t -d <MIHOMO_RUN_DIR> -f <CONTROL_DIR>/mihomo.yaml
```

校验通过后再由 manager 写入并重启核心，避免 http 规则集下载阻塞 reload。

## 4. 国家 IP 规则

新增 `rule-providers.cncidr`：

```yaml
type: http
behavior: ipcidr
url: https://cdn.jsdelivr.net/gh/Loyalsoldier/clash-rules@release/cncidr.txt
path: <MIHOMO_RUN_DIR>/ruleset/cncidr.yaml
interval: 86400
proxy: PROXY
```

并在规则中于 `RULE-SET,proxy,PROXY` 之前插入：

```yaml
RULE-SET,cncidr,DIRECT
```

上游规则来自 17mon/china_ip_list，GitHub Actions 每天北京时间 06:30 构建；CDN 版本约 12 小时延迟。

## 5. DNS 策略

- `enhanced-mode: fake-ip`
- `fake-ip-filter` 包含 `geosite:cn`，国内域名返回真实 IP
- `nameserver` 使用国内 UDP DNS：`223.5.5.5`、`119.29.29.29`、`180.76.76.76`
- `nameserver-policy["geosite:cn"]` 使用同一组 UDP DNS
- `proxy-server-nameserver` 保留 DoH，用于解析代理节点域名

这需要 `geosite.dat` 放在 mihomo 配置目录；脚本通过 hook/supervise 自愈符号链接。

## 6. 国内直连的数据路径

- LAN DNS 仍被劫持到 mihomo `1053`，但国内域名返回真实 IP。
- 客户端连接真实 IP，命中策略路由表 20277 的国内 `throw` 路由。
- 数据回落到主路由表，从 `ppp0` 由内核/NAT 直接转发，不经过 `stk-tun`。
- 境外流量才走 `stk-tun` → mihomo → 代理节点。
