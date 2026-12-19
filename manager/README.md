# 7.3 增强版 Manager 源码

本目录是可直接编译的 toolkit manager 源码，基于上游 7.3 增强版，并已合并：

- `/api/sysinfo` 与系统信息面板；
- 浏览器零存储（token 仅内存）；
- 保留多订阅、全量导入、merge.yaml 编辑器与安全应用/回滚。

## 编译

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
  go build -trimpath -buildvcs=false -ldflags="-s -w -buildid=" \
  -o toolkit-manager .
```

需要 Go 1.24+。产物是 Linux/ARM64 静态 ELF，machine=183。

## 部署

不要直接覆盖运行中的 tmpfs 二进制。应按 toolkit 组件机制：

1. 用 USTAR tar 打包 `toolkit-manager`，mtime=0，可执行位 700；
2. xz LZMA2 压缩，`preset=9|EXTREME`、`dict_size=1MiB`；
3. 计算分片 SHA256 作为 `ARCHIVE_ID`；
4. 更新 `restore_body.sh` 的 `ARCHIVE_ID` 与字节数校验；
5. 同步 `installed.json`；
6. 原子替换分片与元数据；
7. `service.sh restart manager`。

详见 `../docs/04-Toolkit-Manager.md`。
