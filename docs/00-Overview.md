# 00 整套方案总览

本方案分八个阶段，按顺序实施、逐项验证。每一阶段都保持可回退，不依赖刷机。

## 阶段 1：SSH 与持久化基础

- 通过离线修改用户配置开启 LAN Telnet，再由上游工具安装 Dropbear SSH。
- 修复原厂 `dlspeed_monitor.sh` 覆盖逻辑，使 SSH 自启 hook 在重启后仍被执行。
- 确认哪些分区重启易失、哪些分区持久，确定配置/二进制/规则集/缓存的落位。

## 阶段 2：闪存与槽位认知

- `mtd4 usercfg`、`mtd5 defcfg`、`mtd10 status`、`mtd11 UnifiedStorage`、`mtd12 Plugin` 为 jffs2 持久分区。
- `mtd9` 被 toolkit 借用为 `/var/ext/bslot`，存放 57MB mihomo 二进制。
- 所谓“kernel1/kernel2 双系统”不成立：当前只跑 A 槽，B 槽被 repurpose 为大文件存储。

## 阶段 3：mihomo 重构

- 使用官方 v1.19.35，校验 ELF 为 AArch64。
- 订阅全量本地化：`proxy-providers` 的 inline payload 改为 file provider；规则集 URL 改 CDN 并经代理更新。
- app-owned 字段强制注入：`tun`、`dns fake-ip`、`external-controller`、`secret`、`profile`。
- 使用 `mihomo -t` 校验后再生效。

## 阶段 4：toolkit 增强版 manager

- 7.3 版支持多订阅、全量导入、merge.yaml 增量配置、配置编辑器与安全应用/回滚。
- 增加 `/api/sysinfo`，前端新增系统信息面板；浏览器零存储，token 仅内存。
- 以 Go ARM64 静态编译，按 toolkit 组件分片算法打包，更新 `ARCHIVE_ID` 与 `installed.json`。

## 阶段 5：性能调优

- DNS：fake-ip-filter、cache-size、cache-expiration、UDP 国内 DNS。
- TUN：GSO、gso-max-size，保留 gVisor 栈与 PPPoE 安全 MTU。
- 核心：tcp-concurrent、unified-delay、inbound-tfo、keepalive。
- 内核：TCP backlog/FIN/keepalive/TFO 参数；双核 RPS 与后创建接口补应用。

## 阶段 6：国内直连内核路由

- 国内域名通过 `geosite:cn` 从 fake-ip-filter 中排除，返回真实 IP。
- 国内 IP 段写入 `cn-ipv4.txt`，网关在策略路由表 20277 中生成 `throw` 路由。
- 国内流量命中 `throw` 后回落到主路由表，从 `ppp0` 直接由内核/NAT 转发，不进 `stk-tun`。
- 境外流量继续走 `stk-tun`，由 mihomo 按规则处理。

## 阶段 7：可观测与自愈

- 系统信息面板按需刷新，默认关闭；页面隐藏或关闭时停止定时器。
- 看门狗只在本地重启 mihomo；只有 manager 长期死亡才考虑受控重启整机，且有闪存计数上限。
- 恢复期间有 `restore.lock`，避免并发重建写坏大二进制。
- geosite 数据与国内路由表都有自愈/自动更新机制。

## 阶段 8：验证与回退

- 每次修改后验证进程、API、DNS、路由、速率、二进制完整性。
- 回退文件保存在本地备份目录；组件分片与 `installed.json` 需成对回退。
