# syncthing-file-archiver

将现场 Linux 设备上的成品文件通过 Syncthing 单向投递到 Windows。接收端校验内容，按相对路径归档，再向发送端返回回执。现场删除文件不会同步删除归档。

**当前试用版为 MonitorPilot V2。** Go 模块沿用 `monitorpilot`。这是独立的文件投递工具，使用 Syncthing 2.2.0 传输队列与回执。

[操作手册](docs/usage.html) · [部署步骤](docs/deployment.md) · [V2 测试记录](docs/validation/v2/report.md) · [开发、验证与 Git 恢复](docs/development.md)

## 现场使用

| 角色 | 平台 | 程序 | 默认目录 |
| --- | --- | --- | --- |
| 接收 | Windows x64，NTFS | `windows-amd64/Start.cmd` | `Archive/` |
| 发送 | RK3588，Linux ARM64 | `linux-arm64/start.sh` | `Drop/` |
| 发送 | Linux x64 或 Windows 上的 WSL2 Ubuntu x64 | `linux-amd64/send` | `Drop/` |

1. 使用 V2 配套的两端部署包。两台设备各自启动，在对方窗口填写完整设备 ID。每个实例只配对一台设备。
2. 内网互通时可选 `direct`。允许公共发现和中继的网络可选 `relay`。两端需同时运行。
3. 先将一个无敏感信息的样例放入现场 `Drop/`。确认 Windows 出现 `ARCHIVED`、文件可读、现场收到对应的 `ACK`。
4. 默认保留原件。需要释放空间时，先检查采集目录的范围和备份，再按手册修改发送端配置。只有 `DELETED` 表示原件已删。

**注意**　原件和队列副本在回执到达前可能同时占用空间。请让生产程序先写临时文件，完成后改名。避免直接监控数据库、密钥目录和业务程序仍会读取的目录。

## 源码入口

| 文件 | 职责 |
| --- | --- |
| [main.go](main.go) | 配对、网络模式、Syncthing 配置和进程生命周期 |
| [queue.go](queue.go) | 采集、入队、校验、无覆盖归档 |
| [receipts.go](receipts.go) | 读取配置、校验回执、清理队列 |
| [remove_linux.go](remove_linux.go) | 删除前核对文件身份、内容和写入状态 |
| [os_linux.go](os_linux.go)、[os_windows.go](os_windows.go)、[remove_windows.go](remove_windows.go) | 平台相关行为 |
| [queue_test.go](queue_test.go)、[deletion_linux_test.go](deletion_linux_test.go) | 归档、异常回执、删除安全性等自动化测试 |
| [deploy/](deploy/) | 启动脚本和默认关闭清理的配置样例 |

## 开始开发

在仓库根目录使用 Go 1.27.5 运行 `go test -count=1 -trimpath .`。PowerShell 用户也可执行 [scripts/check.ps1](scripts/check.ps1)，完成当前平台单元测试、三种目标平台的静态检查和编译。复现交付版本、联调与分支管理见[开发指南](docs/development.md)。

## 版本记录

| Git 标签 | 原始版本 | 核对依据 |
| --- | --- | --- |
| `v1` | 保留原件，归档后释放发送队列 | [测试记录](docs/validation/v1/report.md) · [包摘要](docs/validation/v1/packages.sha256) |
| `v2` | 增加可选的逐文件确认删除和 Linux x64 部署包 | [测试记录](docs/validation/v2/report.md) · [包摘要](docs/validation/v2/packages.sha256) |

两个版本均从已有试用包恢复。提交时间代表导入时间。标签标记的是本工具的源码快照，Syncthing 有独立版本。仓库只保留源码、配置样例、操作说明和脱敏的验证资料。

现有传输实测覆盖 WSL2、模拟 ARM64 和 Windows 之间的本机直连。真实 RK3588、公网中继和长时间运行仍需现场验证。
