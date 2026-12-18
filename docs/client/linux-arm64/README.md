# 现场客户端 · Linux ARM64 / RK3588

这台设备发送成品文件。接收端使用 Windows x64 服务端。RK3588 需运行 64 位 Linux 用户空间，不能只看芯片型号。无需桌面、Go 或额外安装 Syncthing。

## 首次启动

1. 请接收端先生成 `SFA3/…` 配对信息。`relay` 表示两端会使用公共发现和加密中继，须有外网访问许可。内网方式需能连接邀请中的地址和 TCP 端口。
2. 把对应的 `tar.gz` 放在可写、允许执行程序的本地磁盘，用日常采集用户登录。`uname -m` 应显示 `aarch64` 或 `arm64`，`getconf LONG_BIT` 应为 `64`。在下载目录运行一次解压命令。

```sh
tar -xzf sfa-client-linux-arm64-v3.0.0-rc.2.tar.gz
cd sfa-client-linux-arm64
./start.sh
```

3. 终端会显示**本机 ID**。粘贴对方的完整配对信息并回车。把本机 ID 交给服务端核对和添加。保持此进程运行。下次直接运行 `./start.sh`。
4. 另开终端，进入同一个解压目录，运行以下命令。设备显示「已连接」后，等待日志里同一个文件出现 `ACK` 和 `KEEP`。请接收方核对 `Archive/设备名/` 里的文件。

```sh
./client status
./client probe
./client status
```

## 数据放在哪里

默认只发送程序旁 `Drop/` 的成品及其子目录。首次配对可以改用**已有的专用绝对路径**。此时运行下面的命令代替第一次 `./start.sh`，输入配对信息。原来的 `Drop/` 不再作为发送目录。程序会写入 `.stignore` 和 `.stfolder`，该目录已有的成品也会被同步。

```sh
./start.sh --source /data/finished
```

成品使用唯一文件名，推荐在目标目录内写 `.part`，写完关闭后改名。以下命令仅生成无业务数据的样例。自定义路径时把 `Drop` 换成实际路径。

```sh
name="Drop/demo-$(date +%s)-$$.txt"
printf '%s\n' 'test' > "$name.part"
mv -n "$name.part" "$name"
```

文件名以点开头、以 `.part`、`.tmp` 或 `~` 结尾的条目会跳过。不要在其中维护正在写入的数据库、日志或链接。收到回执前不覆盖、不挪走、不主动删除。复制到此目录不会清理其他位置的原件。

## 验证后再按需开启清理

默认保留原件。第一次收到有效回执且接收方检查了归档后，才考虑下列操作。**启用后，符合条件的新登记文件会永久删除，不经过回收站。** 设置在重启后仍然生效。先用第二份样例确认。

```sh
./client cleanup on --confirm DELETE
./client probe
./client status
```

`ACK` 表示已确认归档。`DELETED` 才表示现场这一份已清理。前一轮已登记保留的文件不会被新开关追删。Linux 需要文件属主权限、目录写权限和本地文件系统读租约支持，建议在实际 ext4 数据盘验证。遇到 `RETRY` 时，`./client status` 会显示近期错误详情。启动时会先打印历史记录，请按时间和文件名判读。同步 100% 只表示传输进度，确认现场清理请看对应的 `DELETED`。

| 操作 | 在解压目录执行 |
| --- | --- |
| 关闭自动清理 | `./client cleanup off` |
| 查看本机 ID | `./client id` |
| 查看机器可读状态 | `./client status --json` |
| 重连，保留配对 | `./client reconnect` |
| 停止 | `./client stop` 或在启动终端按 Ctrl+C |

不要把运行过的 `state/` 复制到其他设备。离线故障排查见随包的 `TROUBLESHOOTING.md`。

本版包含经过 RK3588 实机验证的 Linux 5.10 OverlayFS 清理修复。不同固件和存储配置可能有差异，请在自己的成品目录完成一次保留和一次清理测试后，再接入生产数据。
