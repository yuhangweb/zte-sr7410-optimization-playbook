# 05 系统信息面板

## 1. 数据源

采集脚本：`scripts/sysinfo.sh`，纯 BusyBox，输出 JSON。

| 信息 | 来源 |
| --- | --- |
| 温度 | `/proc/tempsensor` 的 `temper value` |
| CPU | `/proc/cpuusage`、`/proc/loadavg` |
| 内存 | `/proc/meminfo`，含 `MemAvailable` 与 `Cached` |
| WiFi 信道/频宽/频点/功率 | `iw dev <iface> info` |
| WiFi 客户端数/信号 | `hostapd_cli -i <iface> -p /var/run/hostapd-wifi0|wifi1 all_sta` |
| 网口 | `eth0` WAN，`eth1-4` LAN；`carrier` 判在线 |
| WAN IPv4/IPv6 | `ppp0` |
| 连接数 | `/proc/net/nf_conntrack` |
| 流量 | `/proc/net/dev` |
| 存储 | `df` 或对应分区挂载点 |
| 采样时间 | `date -u -d @$(($(date -u +%s)+28800))`，北京时间 |

原厂 BusyBox 缺少 `head`、`tail`、`sort`、`uniq`、`seq`、`paste`、`python3`、`nslookup`、`file`，需用 `awk`、`sed`、`grep` 替代。

注意：该驱动 `iw station dump` 恒为空，客户端数必须用 `hostapd_cli all_sta`；`speed` sysfs 无效，链路 up 时用额定速率兜底。

## 2. API

manager 新增：

```go
GET /api/sysinfo
```

读取 `<CONTROL_DIR>/sysinfo.json`，校验 JSON 与大小后返回：

```json
{"ok": true, "sysinfo": { ... }}
```

## 3. 前端行为

- 默认关闭面板；
- 点击“打开面板”后才每秒刷新；
- `visibilitychange` / `beforeunload` 自动关闭并停止定时器；
- token 仅内存变量，不写浏览器存储；
- 字段包括温度、CPU、负载、运行时间、内存、WAN 地址、连接数、流量、WiFi、网口、存储。

## 4. GUI 动态效果

- `badge.live` 脉冲；
- 数值变化 flash；
- 进度条 meter；
- 温度渐变色；
- 行淡入；
- 流量条纹动画；
- 尊重 `prefers-reduced-motion`。

## 5. 验证要点

- `cached_mb` 字段存在，避免前端 `undefined`；
- 采样时间是北京时间；
- WiFi 客户端数与网口速率显示合理；
- 面板关闭时不再每秒请求 `/api/sysinfo`。
