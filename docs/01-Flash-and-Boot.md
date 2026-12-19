# 01 闪存布局、槽位真相与启动链

## 1. MTD 分区

| MTD | 名称 | 大小 | 挂载点 | 易失性 |
| --- | --- | --- | --- | --- |
| mtd0 | 全片 | 256MB | — | — |
| mtd1/2 | boot/tags | 1MB | — | 固件 |
| mtd3 | wifi | 2MB | `/wlan` | 持久，勿擦 |
| mtd4 | usercfg | 2MB | `/usercfg` | 持久，空间紧 |
| mtd5 | defcfg | 2MB | `/defcfg` | 持久 |
| mtd6 | kernel1 | 80MB | — | A 槽 |
| mtd7 | kernel2 | 80MB | — | B 槽 |
| mtd8 | rootfs1 | 57MB | `/` | 当前只读固件 |
| mtd9 | rootfs2 | 80MB | `/var/ext/bslot` | B 槽，借用作大文件存储 |
| mtd10 | status | 5MB | `/status` | 持久，空间紧 |
| mtd11 | UnifiedStorage | 1MB | `/UnifiedStorage` | 持久 |
| mtd12 | Plugin | 42MB | `/Plugin` | 持久 |

tmpfs（重启即丢）：`/var`、`/tmp`、`/DPITMP`、`/plugintmp`、`/DBTMP` 等。

## 2. 落位原则

| 内容 | 位置 |
| --- | --- |
| 配置文件、开关、token、`installed.json` | `/usercfg/<NS>` |
| 订阅缓存、fake-ip 状态、cache.db | `/UnifiedStorage/<NS>` |
| 组件压缩分片 `.part` | 各允许分区的 `/.sr7410-toolkit/` |
| manager / affinity / gateway 运行时 | `/DPITMP/<NS>` |
| mihomo 57MB 二进制与 UI | `/var/ext/bslot/<NS>/mihomo` |
| 规则集 | `/Plugin/sr7410-rules`，软链到运行目录 |
| 国内路由表、geosite 数据 | `/usercfg/<NS>` 与 `/Plugin/.sr7410-toolkit/` |

绝不把持久数据放在 tmpfs；`usercfg` 和 `status` 空间紧张，优先用 `bslot` 与 `Plugin`。

## 3. B 槽不是双系统

- `/proc/cmdline` 只有一套 `root=/dev/mtdblock8`。
- `versionstates` 显示只有当前版本有效。
- 槽位配对：`A-slot(mtd6=mtd8)`、`B-slot(mtd7=mtd9)`。
- toolkit 的 `ensure_bslot` 在检测到 A 槽启动时挂载 mtd9 到 `/var/ext/bslot`；必要时用 `mtd_erase_a 7` 擦除 B 槽 kernel 后重试。
- 结论：B 槽被整体借用为持久大容量存储，不是可切换的备用固件。

## 4. 启动链

```text
/etc/rc / init.norm
  └─ 挂载 tmpfs 与 jffs2
  └─ dlspeedplugind → /etc/dlspeed_tar.sh → /Plugin/dlspeed_rt/dlspeed_monitor.sh
       └─ SSH 自启 hook
  └─ LXCInfo.ConfFile → /usercfg/<NS>/nativeC.conf
       └─ lxc.hook.start-host → /usercfg/<NS>/hook.sh
            ├─ service.sh boot
            │   ├─ restore manager / mihomo / affinity
            │   ├─ start manager
            │   ├─ start autostart plugins
            │   └─ gateway.sh guard
            ├─ supervise.sh
            └─ net-tune.sh
```

固件升级可能把 `LXCInfo.ConfFile` 重置回原厂 `/lxc/nativeC.conf`。升级后必须重新核对并指回带 hook 的副本。

## 5. 组件重建机制

`restore.sh <component>` 流程：

1. 校验各 `.part` 字节数；
2. 目标存在且 `.bundle-id` 匹配则跳过；
3. 否则校验 `.owner` 与非符号链接，删除目标后重建；
4. 拼接分片 → `unxz` → `tar` 解包 → 写 `.bundle-id`。

务必用目录锁串行化 `restore.sh`，否则开机时 `service.sh boot` 与 `supervise.sh` 可能并发重建并把 57MB 二进制写坏。
