# v3.0.0-rc.3 预发布版验证记录

2026-12-20，Go 1.27.5，原版 Syncthing 2.2.0。使用全新身份和合成文件。所有“通过”都限定在所述环境和样本内。下文分开记录公开附件、同一提交的本地构建与开发预览。

**可以先在独立目录试用。** 建议先保留原件，在接收端读回首份文件，核对两端记录，再评估清理。首次使用公共中继可能等待数分钟。真实无人登录开机、持续断网或满盘、突然断电后的恢复仍需在目标环境验收。

## 公开附件与最终运行包

[RC.3 下载页](https://github.com/FireCatRush/syncthing-file-archiver/releases/tag/v3.0.0-rc.3)对应提交 [dbb6ee05](https://github.com/FireCatRush/syncthing-file-archiver/commit/dbb6ee051aa82efd2ecadf7ee9b71366af52665a)。[标签构建与验包](https://github.com/FireCatRush/syncthing-file-archiver/actions/runs/50547225488)在 Ubuntu 生成运行包，Windows 和 Ubuntu 分别验证了同一组附件。发布后通过未登录的链接逐项下载，核对了四个运行包、源码包、清单和校验表。七份文件均与实测构建的 SHA-256 一致。GitHub 另列出两份自动生成的源码压缩包。

公开下载后另做了三组本机回环试传。Windows x64 使用下载的服务端和客户端，WSL2 使用下载的 Linux x64 客户端及经 QEMU 运行的 ARM64 客户端，分别连接临时 Linux 测试接收程序。三组都验证了两台设备投递同名文件、默认保留、按回执清理、离线积压和重启补传。Windows 还验证了后台进程恢复与主动停止。下表中的中继和资源记录来自发布前对同一摘要运行包的实机测试。

| 最终包复验 | 结果 |
| --- | --- |
| RK3588S 首次配对 | 先等 Windows 加入公共中继，再启动全新身份的 Linux 客户端。这次约 2 秒后自动连通。两端分别显示 `relay-server` 和 `relay-client`，首次连接时间不作保证 |
| 按回执清理 | 第一份试传 `ACK → KEEP`。开启清理后第二份 `ACK → DELETED`，第一份原件和两份独立归档保留。随后关闭清理 |
| 总字节数未变 | 16 KiB 样例和空文件以 `.part` 名称放置约 24 秒未登记。改名时目录总量不变，两份均在改名约 8.8 秒后收到回执。核对原件与归档摘要一致，待确认归零 |
| 空闲资源 | ARM64 客户端和 Syncthing 经中继空闲 201.56 秒，合计约占单核 0.109%，平均 RSS 57.78 MiB。只读采样方法见[资源记录](performance.md) |
| 其他验证 | Chrome 158 与 Edge 159 各完成 18 项操作及 52 个视图检查。Windows 后台、Linux x64、ARM64 模拟、临时用户服务重启与短时满盘恢复通过。详见[集成验收](https://github.com/FireCatRush/syncthing-file-archiver/pull/4#issuecomment-7874945829) |

## 开发预览的 RK3588S 中继测试

客户端运行于 Ubuntu 20.04.6 ARM64，Linux 5.10.160，发送和工作目录位于 OverlayFS。由临时 systemd 用户单元运行，不注册开机启动。Windows x64 使用独立的无界面接收进程。两端均为 `118cf48` 对应的开发预览，包摘要和采样方法见[资源记录](performance.md)。测试后停止两端临时进程。

- 双方独立选择 `relay`。先观察到各自加入中继，**此时尚未互联**。首次配对等了五分钟以上，在 Windows 手动重连一次后连通。没有据此判定首次等待的原因，也没有把这次记录为全自动首连。
- 两端设备列表中的实际连接类型分别为 `relay-client`、`relay-server`，重启后两端角色曾交换。验证依据是[设备会话的连接类型](https://docs.syncthing.net/rest/system-connections-get.html)和实际投递结果。远程管理路径与传输路径分开，未模拟运营商网络、丢包或断电。
- 此后的候选代码补充了中继等待、已加入中继、对端已连接三种提示和长时间等待时的排查步骤。提示不自动重启引擎。页面状态转换另有[浏览器离线模拟](ux-rc.3.md#中继提示离线模拟)。

| 操作 | 观察到的结果 |
| --- | --- |
| 连接前放入 64 KiB 和 0 字节文件 | 连通后两份均补传。客户端 `QUEUED → ACK → KEEP`，原件保留，归档摘要一致 |
| 首次回执后开启清理，用 `.part` 改名投递一份 256 KiB 样本 | 从登记到回执约 6.14 秒，随后出现 `DELETED`。单份原件及中间同步副本消失，独立归档与目录外参考文件的摘要一致。先前两份原件仍在。随后关闭清理 |
| 空闲观测约 200 秒后投递 1 MiB 随机文件 | 登记至回执约 6.16 秒，原件和归档的 SHA-256 一致。空闲时两进程合计约占单核 0.125%，平均 RSS 55.78 MiB |
| 仅暂停测试设备，在 Linux 新建文件 | 确认设备断开、待确认 1、原件仍在、Windows 尚无归档。恢复接收约 8 秒后完成补传并保留原件，未手动重连 |
| 停止 Linux 临时服务，放入新文件，再启动同一目录 | 原身份和配对仍有效。重新启动约 10 秒后收到归档回执，原件保留。未重启主机 |

六份文件均有独立归档，收到回执的投递 ID 和服务端归档记录一致。最终待确认数为零，测试实例清理已关闭。时间包含检测、传输、写入和回执等环节，以单次观察为准。

## 开发预览的其他回归

| 环境 | 验证内容 |
| --- | --- |
| Windows x64 本机回环 | 两个发送端隔离、暂停恢复、试传跟踪、保留与清理、进程异常退出后恢复及主动停止。Chrome 和 Edge 路径见[界面记录](ux-rc.3.md) |
| Windows x64 与 Ubuntu 一次性 CI 运行器 | 使用预览包实际安装、启动、重启、试传和卸载 Windows SCM 或 Linux systemd 系统服务。Linux 另检查临时资源限制与撤销。见[分支](https://github.com/FireCatRush/syncthing-file-archiver/actions/runs/50534540405)和[PR](https://github.com/FireCatRush/syncthing-file-archiver/actions/runs/50535350834)检查 |
| WSL2 Linux x64 及 QEMU 模拟 ARM64 | 客户端与临时 Linux 接收程序直连。真实 Syncthing 传输、回执、清理和重启恢复。Linux 接收程序只作为测试工具，分发的服务端为 Windows x64 |
| 隔离的 Linux 5.10.46 OverlayFS | x64 和 QEMU ARM64 的读租约复核、归档版本、中途取消摘要计算、收到回执后停用清理的保护用例通过 |
| WSL2 隔离的 16 MiB 归档卷 | 首份成功后将试验卷占满。后续样本停留待确认，接收端重启后原件仍在。释放空间后补归档并收到回执，才允许删除。仅验证了短时归档盘满 |
| Linux 用户服务 | 临时单元运行、异常退出重启与主动停止。真实开机和用户注销后的存活取决于部署方式，不能用临时单元推断 |

## 下一次如何复验

1. 对照[发布清单](../../releasing.md)检查四份运行包、源码包、清单和摘要。检出 `v3.0.0-rc.3` 标签后，在干净的工作区执行 `./scripts/check.ps1 -Offline -ReleaseDir releases/v3.0.0-rc.3`，保留结果和实际包摘要。回环测试不会替用户安装系统服务。
2. 在允许使用公共发现和中继的网络，按[接收端](../../server/windows-amd64/README.md)与[现场端](../../client/linux-arm64/README.md)教程投递无敏感内容的样例。先等服务端加入中继。两端互联后，执行 `./client probe --wait`，同时核对原件、独立归档与同名回执。使用保留和清理两种设置时分别记录同一批样例的最终状态。
3. 在允许停机的维护窗口按[现场验收清单](https://github.com/FireCatRush/syncthing-file-archiver/issues/3)验证开机时数据盘就绪顺序、后台自动恢复、离线积压和空间告警。持续运行后再观察资源和完整性，跟踪[性能与长期运行](https://github.com/FireCatRush/syncthing-file-archiver/issues/7)。对外报告只保留脱敏结果，勿附设备 ID、网络地址、原始日志和真实样本。
