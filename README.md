<img align="right" src="internal/app/web/mark.svg" width="56" height="56" alt="">

# Syncthing File Archiver

**把多台现场设备的成品文件传回一台 Windows 电脑，按设备独立归档。**

适合监测站、工控机和 RK3588。客户端只监听指定目录，现场无需另存一份发送副本。默认保留原件。若要释放磁盘空间，可在收到归档回执并复核通过后，逐份自动清理。

## 下载预发布版 v3.0.0-rc.2

先为接收电脑选一个**服务端**，再为每台现场设备选一个**客户端**。运行包已包含原版 Syncthing。Linux 可用 `uname -m` 查看架构。

| 用途 | 设备 | 下载 RC.2 | 对应手册 |
| --- | --- | --- | --- |
| 接收与归档 | Windows x64，建议本地 NTFS | [服务端 ZIP](https://github.com/FireCatRush/syncthing-file-archiver/releases/download/v3.0.0-rc.2/sfa-server-windows-amd64-v3.0.0-rc.2.zip) | [Windows 服务端](https://github.com/FireCatRush/syncthing-file-archiver/blob/v3.0.0-rc.2/docs/server/windows-amd64/README.md) |
| 现场回传 | Windows x64 | [客户端 ZIP](https://github.com/FireCatRush/syncthing-file-archiver/releases/download/v3.0.0-rc.2/sfa-client-windows-amd64-v3.0.0-rc.2.zip) | [Windows 客户端](https://github.com/FireCatRush/syncthing-file-archiver/blob/v3.0.0-rc.2/docs/client/windows-amd64/README.md) |
| 现场回传 | Linux `x86_64` | [客户端 x64](https://github.com/FireCatRush/syncthing-file-archiver/releases/download/v3.0.0-rc.2/sfa-client-linux-amd64-v3.0.0-rc.2.tar.gz) | [Linux x64](https://github.com/FireCatRush/syncthing-file-archiver/blob/v3.0.0-rc.2/docs/client/linux-amd64/README.md) |
| 现场回传 | Linux `aarch64`，如 RK3588 | [客户端 ARM64](https://github.com/FireCatRush/syncthing-file-archiver/releases/download/v3.0.0-rc.2/sfa-client-linux-arm64-v3.0.0-rc.2.tar.gz) | [Linux ARM64](https://github.com/FireCatRush/syncthing-file-archiver/blob/v3.0.0-rc.2/docs/client/linux-arm64/README.md) |

RC.2 在 Windows 上双击 `Start.cmd`，Linux 上运行 `./start.sh`。请保留启动窗口。

[GitHub 发布页](https://github.com/FireCatRush/syncthing-file-archiver/releases/tag/v3.0.0-rc.2) · [SHA-256 校验值](https://github.com/FireCatRush/syncthing-file-archiver/releases/download/v3.0.0-rc.2/SHA256SUMS) · [RC.2 验证记录](docs/validation/v3/rc.2.md)

## 试用 v3.0.0-rc.3

> 本分支为开发中的候选版，尚未公开发布。下文的 Windows 托盘、Linux 服务安装和等待回执命令需要 RC.3 运行包。两端请用同一版本并在独立目录试传。
>
> [本地构建](docs/development.md#常用命令) · [选包与版本说明](docs/releases/v3.0.0-rc.3.md) · [验收记录](docs/validation/v3/rc.3.md)

### 收到第一份回执

**单机试用**　将 Windows 服务端和客户端分别完整解压到两个独立目录。第 1 步选「内网或 VPN 直连」，点击「仅本机试用」填入 `127.0.0.1:22000`。

**跨设备部署**　已互通的内网或 VPN 可选直连。跨网回传使用 Syncthing 公共发现和加密中继，请先确认两端网络许可。详见[网络选择](docs/server/README.md#选择连接方式)。

1. **[服务端](docs/server/README.md)**　双击 `SFA.exe`，选择连接方式和归档目录，点「生成配对信息」。如果选跨网回传，建议先等服务端加入公共中继。把完整的 `SFA3/…` 发给可信的客户端。
2. **[客户端](docs/client/README.md)**　Windows 双击 `SFA.exe`，Linux 运行 `./start.sh`。粘贴配对信息，确认发送目录，把完整的本机设备 ID 交给服务端。
3. **服务端**　核对 ID，点「添加设备」，给它取一个唯一名称，例如「东门监测站」。等对应设备显示「已连接」。
4. **客户端**　点「发送测试文件」，Linux 可另开终端进入客户端目录执行 `./client probe --wait`。记下本次生成的 `SFA-test-` 开头的文件名。
5. **两端核对同一份文件**　在服务端 `Archive/东门监测站/` 打开归档，在客户端确认「收到回执」与「保留原件」。同步进度达到 100% 后，仍需等归档校验完成。

<details>
<summary>查看服务端和客户端界面（RC.3 演示数据）</summary>

服务端可逐台查看连接、积压和最近归档。

![服务端的三台现场设备、归档盘空间和最近记录](docs/images/server.png)

客户端示例中已手动开启清理。第一份样例保留，第二份在收到回执后删除。

![客户端本次测试从创建、归档、回执到删除原件的进度](docs/images/client.png)

</details>

### 现场如何投放和释放空间

- 只把成品放进客户端 `Drop/` 或首次指定的发送目录。子目录和已有文件也在范围内。先写 `001.jpg.part`，关闭文件后改成唯一正式名称。收到回执前不要移动、覆盖或删除。
- 服务端把 `Drop/测点03/001.jpg` 归档为 `Archive/东门监测站/测点03/001.jpg`。现场清理会同步到接收工作区，独立归档仍保留。重要归档另做备份。
- **新安装默认保留。** 如需自动删除，先读[清理范围和两次试传](docs/client/README.md#清理范围和两次试传)，核对归档后在客户端输入 `DELETE` 确认。仅本次开启后新登记的文件可能被永久删除，包括当时已放入但尚未登记的文件。复制进发送目录的文件，原位置那份不会被清理。

### 关掉窗口后继续传

| 运行场景 | 如何启动 | 如何停止 |
| --- | --- | --- |
| Windows，日常登录使用 | 双击 `SFA.exe`，关闭网页后继续。可在托盘勾选「登录 Windows 后启动」 | 托盘选「停止后台传输」，或注销当前用户 |
| Windows，开机后无人登录 | 管理员按[Windows 服务说明](docs/windows-background.md)单独部署 | 在 Windows 服务管理器中停止对应服务 |
| Linux，开机启动 | 普通采集账号运行 `./install.sh`，安装 systemd 系统服务时按提示使用 sudo | `./client service stop` |
| Linux，当前用户登录后运行 | `./install.sh --user` | `./client service stop --user` |

Linux 前台试用先按 `Ctrl+C` 停止，再安装服务。两端都要运行，现场需为断网时的积压留出空间。正式离场前，在目标设备重启后再传一份样例，确认预期的自启动方式生效。遇到异常可先运行对应程序的 `doctor` 命令，详见[故障排查](docs/TROUBLESHOOTING.md)。

### 长期运行会占用多少资源

空闲时程序降低查询频率。成品改名或回执到达时，Syncthing 事件直接唤醒相关设备。后台还会定期复查，防止漏掉变动。无需一直打开管理页，也不用给应用另设扫描任务。

在一台 RK3588S 上，中继连接空闲约 200 秒时，客户端和 Syncthing 合计平均占用约 0.125% 的单核 CPU、55.8 MiB 常驻内存。这是一次短时观测，具体用量随设备、数据量和网络变化。

现场电脑资源紧张时，先看[后台用量与可选限额](docs/resources.md)和[实测数据](docs/validation/v3/performance.md)。Linux 支持使用 systemd 对整个客户端和传输进程试设 CPU 配额、内存回收阈值。默认配置不改系统限额。

## 组件与维护

| 组件 | 职责 | 代码或来源 |
| --- | --- | --- |
| 官方 Syncthing | 文件监听、加密传输、断点恢复、重试、同步进度和官方管理页 | 运行包 `vendor/` 内的[原版应用](https://github.com/syncthing/syncthing/releases/tag/v2.2.0) · [版本与摘要](internal/upstream/syncthing.json) |
| 本项目的设备管理 | 独立实例、设备配对、按设备隔离和官方 REST API 调用 | [transport](internal/transport/) · [profile](internal/profile/) |
| 本项目的归档与清理 | 投递记录、回读校验、独立归档、回执与逐份清理 | [transfer](internal/transfer/) · [系统架构](docs/architecture.md) |
| 本项目的应用与分发 | 本机中文面板、命令行、托盘、系统服务和分平台打包 | [app](internal/app/) · [windowsapp](internal/windowsapp/) · [systemd](internal/systemd/) · [cmd](cmd/) |

项目独立开发。自研部分使用 [MIT](LICENSE)，Syncthing 使用 MPL-2.0。详见[第三方声明与对应源码](THIRD_PARTY_NOTICES.md)。

[产品设计](docs/design.md) · [开发与测试](docs/development.md) · [发布流程](docs/releasing.md) · [更新记录](CHANGELOG.md) · [迁移与回退](docs/migration.md) · [贡献指南](CONTRIBUTING.md) · [安全说明](SECURITY.md)
