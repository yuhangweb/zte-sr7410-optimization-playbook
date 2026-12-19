# 04 Toolkit 增强版 Manager

`manager/` 目录包含可编译的 7.3 增强版源码，已合并系统信息面板与浏览器零存储改造。

## 1. 功能

- 多订阅管理：`subscriptions.json` 保存多个订阅、启用状态、定时计划、最后成功时间。
- 订阅全量导入：保留代理组、规则、规则集、DNS、sniffer，不只提取节点。
- inline payload 兼容：支持新版 Clash.Meta 的 `proxy-providers.*.payload`。
- app-owned 字段注入，避免订阅覆盖破坏网关模式。
- 规则集 CDN 化，配 `proxy: PROXY` 经代理下载。
- 校验/提交分离：校验用 file 型规则集，提交用 http 型。
- 进程重启代替 reload，规避 http 规则集阻塞。
- merge.yaml 增量配置，兼容 clash-verge 语义。
- 统一配置编辑器：增量配置 + 最终只读配置。
- 安全应用：校验 → 写盘 → 重启 → 失败回滚。
- `/api/sysinfo`：读取 `sysinfo.json` 供前端面板使用。
- 前端 token 仅内存，不使用 `sessionStorage` / `localStorage`。

## 2. 编译

```sh
cd manager
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
  go build -trimpath -buildvcs=false -ldflags="-s -w -buildid=" \
  -o toolkit-manager .
```

产物为 Linux/ARM64 静态 ELF，machine=183。

## 3. 打包为 toolkit 组件

1. 用 USTAR tar 打包，可执行位 700，mtime=0。
2. 用 xz LZMA2 压缩：`preset=9 | PRESET_EXTREME`、`dict_size=1MiB`。
3. 计算压缩分片 SHA256 作为 `ARCHIVE_ID`。
4. 更新 `restore_body.sh` 中：
   - `ARCHIVE_ID`
   - `manager-00.part` 的字节数校验
5. 同步更新 `installed.json` 中 manager 的：
   - `archive_bytes`
   - `archive_sha256`
   - `unpacked_bytes`
   - `files[].bytes` 与 `files[].sha256`

## 4. 部署

- 先备份当前 `manager-00.part`、`manager` 二进制、`restore_body.sh`、`installed.json`。
- 上传新分片到临时路径并回读校验。
- 原子 `mv` 替换分片与元数据。
- `service.sh restart manager`，从新分片重建并启动。
- 验证二进制 hash、`.bundle-id`、API、前端元素。

## 5. 前端补丁注意

系统信息面板的补丁是整文件替换版本，直接套用会丢掉 7.3 的多订阅/配置编辑器 UI。本仓库 `manager/static/` 已手动合并，保留 7.3 功能同时加入系统信息面板。
