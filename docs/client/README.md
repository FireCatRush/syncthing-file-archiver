# 客户端 · 现场回传

从这台设备发送成品文件。一个客户端只连接一个[服务端](../server/README.md)。每台设备都从原始运行包独立解压，首次运行会生成自己的 ID。请勿复制已配对设备的 `state/`。

**客户端 v3.0.0-rc.3 预发布版** · [校验文件](https://github.com/FireCatRush/syncthing-file-archiver/releases/download/v3.0.0-rc.3/SHA256SUMS) · [预发布说明](https://github.com/FireCatRush/syncthing-file-archiver/releases/tag/v3.0.0-rc.3)

建议与同版本服务端配对。升级前请先查阅[迁移与回退](../migration.md)，沿用配置会保留原清理开关。仍在使用旧包时请查看 [RC.2 客户端手册](https://github.com/FireCatRush/syncthing-file-archiver/blob/v3.0.0-rc.2/docs/client/README.md)。

## 选择客户端

| 现场设备 | 下载 RC.3 | 分步安装 | 首次试用 | 后台运行 |
| --- | --- | --- | --- | --- |
| Windows x64 | [Windows ZIP](https://github.com/FireCatRush/syncthing-file-archiver/releases/download/v3.0.0-rc.3/sfa-client-windows-amd64-v3.0.0-rc.3.zip) | [Windows 客户端](windows-amd64/README.md) | 双击 `SFA.exe` | 默认在用户后台运行 |
| Linux `x86_64`，Intel 或 AMD | [Linux x64](https://github.com/FireCatRush/syncthing-file-archiver/releases/download/v3.0.0-rc.3/sfa-client-linux-amd64-v3.0.0-rc.3.tar.gz) | [Linux x64 客户端](linux-amd64/README.md) | `./start.sh` | `./install.sh` |
| Linux `aarch64`，如 RK3588 | [Linux ARM64](https://github.com/FireCatRush/syncthing-file-archiver/releases/download/v3.0.0-rc.3/sfa-client-linux-arm64-v3.0.0-rc.3.tar.gz) | [Linux ARM64 客户端](linux-arm64/README.md) | `./start.sh` | `./install.sh` |

向接收电脑索取整段 `SFA3/…` 配对信息。首次试用建议用空的默认 `Drop/`，粘贴配对信息后，把完整的本机设备 ID 交回服务端。对方添加后，确认显示「已连接」。

## 清理范围和两次试传

**第一份用来验证归档。** 保持「归档后删除原件」关闭。Windows 点「发送测试文件」，Linux 在客户端目录执行下列命令。若 `./start.sh` 还在前台运行，请另开一个终端。

```sh
./client probe --wait
```

命令最多等待 2 分钟。超时后，只要客户端继续运行，待确认文件仍会处理。先用 `./client status` 和 `./client logs` 核对本次文件名，无需重复发送。

记下本次生成的文件名，请接收方打开 `Archive/设备名/` 下的同名文件。查看客户端「本次测试」或 `./client logs`，确认这份样例收到回执、保留原件。若选择始终保留，就可以开始投放成品。

**第二份只用于验证自动清理。** 先备份重要数据，暂停投放，核对发送目录内已有文件的登记和归档结果。首次收到有效回执后，按需开启。

> **删除不经过回收站。** 开关在重启后仍生效。只处理本次开启后新登记的文件，包括开启时已经放入、但尚未登记的文件。关闭再开启不会追删上一轮已登记的文件。仅用于试验时，核对完成后请关闭清理。

| 操作 | Windows 面板 | Linux 终端 |
| --- | --- | --- |
| 开启清理 | 点「设置清理」，核对路径、勾选已核对归档，输入 `DELETE` 并确认 | `./client cleanup on --confirm DELETE` |
| 再发一份样例 | 点「发送测试文件」 | `./client probe --wait` |
| 停用清理 | 点「关闭清理」 | `./client cleanup off` |

验证第二份时，客户端应收到这份文件的 `ACK`，随后出现 `DELETED`。检查发送目录里第一份还在、第二份已删除，服务端两份归档都可读。没有对应回执，或正在重试时，不要手动删除原件。

| 看到的状态 | 该怎么判断 |
| --- | --- |
| 已连接、同步 100% 或待确认 0 | 刚放入的文件可能还在等待登记。按本次文件名查回执 |
| `QUEUED` 已登记 | 客户端已登记，正在等待服务端归档与校验 |
| `ACK` 收到回执 | 客户端已确认该次归档，继续看同一文件的处理结果 |
| `KEEP` 保留原件或原件待核对 | 程序未执行删除。若提示「原件待核对」，展开记录，核对原因和实际文件 |
| `DELETED` 已删原件 | 本次清理已完成，可到服务端核对独立归档 |
| `RETRY`、`HOLD`、`MISSING` | 查看[故障排查](../TROUBLESHOOTING.md)。若文件缺失或待核对，先暂停投放和清理，保留现场 |

<details>
<summary>查看两次试传的演示界面，图中已手动开启清理</summary>

![客户端显示第一份样例保留，第二份回执确认后删除](../images/client.png)

</details>

## 成品放在哪里

默认只监听客户端程序旁的 `Drop/` 及其子目录。首次配对可改选已有的专用成品目录，Windows 展开「更改发送目录」，Linux 首次运行可加 `--source /绝对路径`。请在开始前核对「本机发送目录」或 `./client status`。**指定目录里的已有成品也会发送。**

| 采集程序的动作 | 结果 |
| --- | --- |
| 写到发送目录外 | 这份文件不参与回传或清理 |
| 写 `Drop/测点03/001.jpg.part` | 作为临时文件忽略。以 `.` 开头或以 `.tmp`、`~` 结尾的条目也会跳过 |
| 关闭文件后，在同一目录改名为 `Drop/测点03/001.jpg` | 开始回传。服务端按设备名和相对路径归档 |
| 从别处复制文件进发送目录 | 程序只管理复制进来的一份，原位置的文件仍占用空间 |

每份成品使用 Windows 可接受的唯一文件名，避免仅靠大小写区分。收到回执前请勿覆盖、移动或删除。请保留程序创建的 `.stignore` 和 `.stfolder`。跨盘投放先复制为 `.part`，完成后再改名。直接缓慢写入正式文件名可能传出未写完的内容。不要投放活动数据库、轮转日志或唯一备份。

## 离开现场之前

- **Windows**　关闭网页或退出托盘后仍继续传输。普通模式注销后停止，可在托盘设置「登录 Windows 后启动」。若需要开机后无人登录也能运行，请先阅读[Windows 后台说明](../windows-background.md)。
- **Linux**　前台试用结束按 `Ctrl+C`。使用采集账号运行 `./install.sh` 安装开机启动的 systemd 服务，安装时会按需调用 sudo。只需用户登录后运行可选 `./install.sh --user`。两种方式选一种，均沿用现有配对和清理设置。
- **核对状态**　Linux 使用 `./client service status` 和 `./client status` 分别检查服务和传输。临时停用执行 `./client service stop`，取消服务执行 `./client service uninstall`。采用用户服务时，在每条 `service` 命令末尾加 `--user`。卸载服务会保留程序、配对与数据。
- **资源占用**　无需开着浏览器。后台会在文件变化时唤醒，并保留周期补查。若影响采集，参考[资源预算与可选限额](../resources.md)和[性能实测](../validation/v3/performance.md)。
- **预留空间**　断网期间仍需在现场留住所有未确认的原件。按最长预计离线时间和每天产量预留容量，定期检查积压和可用磁盘。

离场前，在维护时段重启设备，验证自启动。如果需要开机后无人登录也能传，请让采集程序在开机后自动产出一份新样例。登录前先请接收方核对这份新归档。

[接收电脑的操作](../server/README.md) · [文件与回执机制](../architecture.md) · [返回项目首页](../../README.md)
