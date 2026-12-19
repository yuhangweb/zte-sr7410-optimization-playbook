# 02 SSH 自启与持久化

## 1. 安装 SSH

使用上游 `pupie/zte-sr7410` 的工具完成：

- 离线开启 LAN Telnet；
- 从 Telnet 获得 UID 0 shell；
- 安装独立 Dropbear 到 `/Plugin/sr7410-ssh`；
- 仅允许 Ed25519 公钥认证，禁用密码；
- 挂载 `/var/pts` 修复交互 PTY；
- 生成设备专属主机密钥。

客户端配置中只写占位符，不写真实用户名、密钥路径或已知主机指纹。

## 2. 重启后 SSH 消失的根因

原厂 `/etc/dlspeed_tar.sh` 只在 `/dlspeedPlugin/dlspeed_rt` 目录**不存在**时解压 override 包。该目录持久存在，且里面是原厂版 `dlspeed_monitor.sh`，没有 SSH 自启 hook。

因此即使安装器写入了带 hook 的 override，重启后实际执行的仍是原厂脚本，Dropbear 不会启动。

## 3. 修复方法

1. 从 override 包中取出带 SSH hook 的 `dlspeed_monitor.sh`。
2. 备份实际执行脚本：
   ```sh
   cp /Plugin/dlspeed_rt/dlspeed_monitor.sh \
      /Plugin/dlspeed_rt/dlspeed_monitor.sh.pre-ssh-autostart.bak
   ```
3. 用带 hook 的版本覆盖实际执行脚本。
4. 逐字节校验一致。
5. 连续两次重启验证：22 端口监听、公钥认证、UID 0 命令、交互终端均正常。

## 4. 持久化检查清单

- `/usercfg/<NS>/enabled` 存在；
- nativeC.conf 末行指向正确 hook；
- hook 内启动 `service.sh boot`、`supervise.sh`、`net-tune.sh`；
- `.owner`、`INSTALL_ID`、各 `.bundle-id` 与分片匹配；
- 配置在 jffs2，运行副本在 tmpfs，不要改 tmpfs 当持久配置。

## 5. 回退

- 恢复备份的 `dlspeed_monitor.sh`；
- 恢复原始 `nativeC.conf` 与 `LXCInfo.ConfFile`；
- 如需彻底回到原厂，恢复用户自己的原始 `config.bin`。
