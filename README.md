# SR7410 原厂固件不刷机优化实战（全脱敏）

面向中兴问天 BE7200 Pro+（ZXSLC SR7410）的**不刷机**改造与优化手册：从 SSH 自启、持久化落位、mihomo 重构、toolkit 增强版 manager、系统信息面板，到性能调优、国内直连内核路由与 24 小时规则自动更新。

> 本项目只记录方法、脚本模板与验证数据。所有真实地址、账号、密钥、订阅、令牌、安装 ID、SSID、MAC、IPv6 等均已用占位符替换或删除。

## 这套方案解决什么

- **不刷固件**：只写用户配置、已验证的持久分区与组件分片，可回退。
- **SSH 稳定自启**：修复原厂 dlspeed hook 导致的重启后 SSH 消失。
- **大文件持久化**：mihomo 57MB 二进制放在 B 槽改造出的 `/var/ext/bslot`，配置放 jffs2，重启由分片重建。
- **完整 mihomo**：官方 v1.19.35，订阅全量本地化，DNS fake-ip + 规则集 + TUN 网关。
- **国内直连不绕路**：国内域名返回真实 IP，国内 IP 命中策略路由 `throw`，直接由内核从 WAN 口转发，不进 mihomo TUN。
- **性能调优**：DNS 缓存、TUN GSO、TCP 参数、双核 RPS、后创建接口补应用。
- **可观测面板**：toolkit manager 增加 `/api/sysinfo`，按需刷新、默认关闭、浏览器零存储。
- **自愈**：组件重建锁、本地看门狗、受控失败恢复、geosite 自愈、国内路由表每日更新。

## 实测摘要

| 项目 | 优化前 | 优化后 |
| --- | --- | --- |
| 国内域名 DNS | 约 572ms，返回 `198.18.x.x` 假 IP | 约 10–76ms，返回真实 IP |
| 国内 20MB 下载 | 约 2 MB/s，流量经 TUN | 约 30–38 MB/s，流量经内核/WAN |
| 代理测速延迟 | 约 0.42s | 约 0.26s（最快节点约 0.11s） |
| 软中断 | 集中单核 | 双核 RPS 分担 |

> 实测受运营商、镜像源与节点影响，数字仅作参考，不构成通用保证。

## 目录结构

```text
.
├── README.md                     本文件
├── docs/
│   ├── 00-Overview.md            整套方案总览
│   ├── 01-Flash-and-Boot.md      闪存布局、槽位真相、启动链
│   ├── 02-SSH-and-Persistence.md SSH 自启与持久化落位
│   ├── 03-Mihomo-Rebuild.md      内核/配置/规则集重构
│   ├── 04-Toolkit-Manager.md     7.3 增强版 manager 构建与部署
│   ├── 05-Sysinfo-Panel.md       系统信息面板与 GUI
│   ├── 06-Performance-Tuning.md  DNS/TUN/TCP/RPS 性能调优
│   ├── 07-Domestic-Direct.md     国内直连内核路由与 DNS 修复
│   └── 08-Recovery-and-AutoUpdate.md 看门狗、恢复、每日规则更新
├── scripts/                      脱敏脚本模板
├── config-templates/             脱敏配置模板
└── manager/                      可编译的 7.3 增强版 manager 源码
```

## 占位符约定

| 占位符 | 含义 |
| --- | --- |
| `<ROUTER_IP>` | 路由器 LAN 地址 |
| `<WAN_IF>` | WAN 接口，本方案通常为 `ppp0` |
| `<UID0_USER>` | 设备上 UID 0 的真实用户名 |
| `<NS>` | toolkit 命名空间，例如 `sr7410-toolkit` |
| `<INSTALL_ID>` | 每台设备唯一安装标识 |
| `<SUB_URL>` | 用户自己的订阅地址 |
| `<ADMIN_TOKEN>` / `<MIHOMO_SECRET>` | 本地生成的管理密钥 |
| `<STATE_DIR>` | 持久状态目录 |
| `<MIHOMO_RUN_DIR>` | mihomo 运行目录（B 槽挂载点内） |

## 重要边界

1. 仅用于你自己拥有并授权的设备。
2. 任何破坏性操作前先做全量备份。
3. 固件升级后必须重新核对 LXCInfo 的 `ConfFile` 是否仍指向带 hook 的 `nativeC.conf`。
4. 不要为了“立刻看到默认值”而重启：如果正在恢复 57MB 二进制，重启会打断写入。
5. 网关模式必须保持 `rule`；切到 `direct` / `global` 会因 fake-ip 无法还原而断网。

## License

MIT。上游项目与依赖保留各自许可证。
