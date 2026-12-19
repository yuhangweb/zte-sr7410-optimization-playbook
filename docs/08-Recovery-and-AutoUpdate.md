# 08 看门狗、恢复与每日规则更新

## 1. 组件重建锁

开机时 `service.sh boot` 与 `supervise.sh` 可能同时调用 `restore.sh`。必须串行化：

```sh
LOCK=<RUN_DIR>/restore.lock
while ! mkdir "$LOCK" 2>/dev/null; do sleep 1; done
trap 'rmdir "$LOCK" 2>/dev/null' 0 1 2 15
/bin/sh <CONTROL_DIR>/restore_body.sh "$@"
```

锁放在 tmpfs，重启自动清除，带超时接管防死锁。

## 2. 看门狗策略

`scripts/supervise.sh`：

- 本地重启 mihomo：进程死了就用 `service.sh start mihomo`，**绝不为此重启整机**。
- 受控恢复：仅当 manager 长期死亡才考虑重启，且：
  - `GRACE=300`，必须大于 57MB 二进制恢复耗时；
  - `restore.lock` 存在时不判定失败；
  - `.reboot_attempts` 写在闪存，上限 2 次，防死循环。
- 单实例锁放在 tmpfs，信号处理正确释放。
- 幂等补写 RPS 到后创建接口 `ppp0` / `stk-tun`。
- 幂等自愈 `geosite.dat` 符号链接。

## 3. 坏块处理

B 槽 jffs2 可能出现坏块，导致 57MB 二进制 I/O error 或截断。

处理步骤：

1. 卸载 `/var/ext/bslot`；
2. 用 `mtd_bbtool markbad` 标记坏块；
3. 擦除所有好块，跳过坏块；
4. 重新挂载；
5. `restore.sh mihomo` 重建；
6. 全量读回校验字节数。

频繁中途重启打断恢复写入是坏块/截断的主要诱因。

## 4. 国内路由表每日更新

脚本：`scripts/update-cn-routes.sh`

- 来源：`https://cdn.jsdelivr.net/gh/Loyalsoldier/clash-rules@release/cncidr.txt`
- 上游 GitHub Actions 每天北京时间 06:30 构建；CDN 约 12 小时延迟。
- 流程：
  1. `curl` 拉取规则文件；
  2. `awk` 提取 IPv4 CIDR，过滤 IPv6；
  3. 少于 3000 条时拒绝覆盖；
  4. 原子替换 `<CONTROL_DIR>/cn-ipv4.txt`；
  5. 写时间戳与日志；
  6. `gateway.sh detach mihomo`，由 guard 重建策略路由。

`supervise.sh` 每轮检查时间戳：

- 距上次成功 ≥86400 秒才更新；
- 失败后把时间戳回拨到 1 小时前，避免每 4 秒打爆 CDN。

## 5. geosite 自愈

`geosite.dat` 原件放 `/Plugin/.sr7410-toolkit/geosite.dat`。hook 与 supervise 都会检查：

```sh
GEO=<MIHOMO_RUN_DIR>/geosite.dat
[ -e "$GEO" ] || { rm -f "$GEO"; ln -s /Plugin/.sr7410-toolkit/geosite.dat "$GEO"; }
```

mihomo 组件重建后也能自动恢复。

## 6. 回退

- 配置层：恢复备份的 `mihomo.yaml`；
- 路由层：删除 `cn-ipv4.txt`，`gateway.sh detach mihomo`；
- 脚本层：恢复旧 `hook.sh` / `supervise.sh` / `restore_body.sh`；
- 组件层：成对回退 `.part`、`installed.json` 与 `ARCHIVE_ID`；
- 不因回退而频繁重启，尤其不要在大二进制恢复期间重启。
