# 现场文件回传 · Linux ARM64 / RK3588

使用 `sfa-client-linux-arm64-v3.0.0-rc.3.tar.gz`。接收端使用 Windows x64 服务端。无需桌面、Go 或单独安装 Syncthing。运行 `uname -m` 和 `getconf LONG_BIT`，本包用于 `aarch64`、64 位用户空间。芯片型号不能代替系统架构检查。

## 首次配置

先向服务端取得完整的 `SFA3/…` 配对信息。若使用 `relay`，确认允许公共发现和加密中继。使用实际生产文件的普通账号，选择能长期保留的本地位置。不要解压到发送目录、共享盘或任何已有同步目录里。

```sh
tar -xzf sfa-client-linux-arm64-v3.0.0-rc.3.tar.gz
cd sfa-client-linux-arm64
```

从下表**选择一种**方式。首次启动按提示粘贴配对信息并回车，把输出的本机设备 ID 交给服务端核对并添加。稍后可用 `./client id` 重新查看。

| 想怎样运行 | 在解压目录执行 | 注意 |
| --- | --- | --- |
| 无人值守，开机就运行 | `./install.sh` | 需 systemd，安装时会调用 sudo。请勿用 sudo 启动整个脚本，服务以当前用户运行 |
| 无管理员权限，有可用的用户服务 | `./install.sh --user` | 默认登录后启动。注销后能否继续由本机的用户会话设置决定，不自动开启 linger |
| 只试一次，或系统没有 systemd | `./start.sh` | 在前台运行。保持终端开启，另开终端进入相同目录操作，Ctrl+C 停止 |

只需预先配对可用 `./client setup`，不会启动传输。已有配对会沿用。试用后要切换到后台，先停止前台，再执行所选的 `./install.sh` 命令。无需修改 `.bashrc`，也不要另加重复启动脚本。

跨网试传前先看 `./client status`。本机加入中继后，还要等「服务端」一行显示已连接，连接类型通常是 `relay-client` 或 `relay-server`。若两端都已加入中继，三分钟后仍未互联，先核对配对 ID、暂停状态与网络，再在客户端执行一次 `./client reconnect`。可用 `./client doctor` 查看不含设备 ID 的诊断。

## 数据放在哪里

默认只发送 `sfa-client-linux-arm64/Drop/` 里的成品和子目录。`./client status` 的「目录」显示当前实际监听位置。

若要直接使用其他数据盘，首次配对时在选定命令后追加 `--source /data/finished`，例如 `./install.sh --source /data/finished`。目录须已存在且专用，选中后将取代默认 `Drop`。**里面已有的成品也会发送。** 先在空目录验证，再开始采集。保留程序写入的 `.stignore` 和 `.stfolder`。换盘后应核对挂载和原标记，勿手工重建标记。

每个成品使用唯一名称。例如在同一目录写完 `001.jpg.part`，关闭文件后改名成 `001.jpg`。点开头、`.part`、`.tmp`、`~` 结尾的文件和目录会跳过。只投放普通文件，收到回执前不覆盖、不移动、不手动删除。在其他位置复制的原件不受本程序清理。

## 验证回执，再决定是否清理

两端都显示已连接后，用下面的命令发送一份无业务数据的测试文件。

```sh
./client status
./client probe --wait
```

等到 `ACK → KEEP`，在服务端打开对应设备的归档，核对同名 `SFA-test-….txt`。默认保留本机原件。`--wait` 最长等待约两分钟，超时不会撤销投递。可用 `./client logs` 检查同名记录。单独运行 `./client probe` 会在创建后立即返回，登记通常需要几秒。刚创建时的「待确认 0」和「同步 100%」都不能证明已归档。

**以下操作会允许永久删除原件。** 先暂停投放、核对备份，确认发送目录中没有不该删除的文件。仅本轮开启后登记、收到匹配回执并通过原件复核的文件会被清理。开关在重启后仍生效。开启时目录内已有但还没登记的文件也可能进入这一轮。

```sh
./client cleanup on --confirm DELETE
./client probe --wait
```

第二份样例应显示 `ACK → DELETED`。核对第二份原件已消失、两份独立归档都可读，先前已登记保留的第一份仍在。若只为试用，请执行 `./client cleanup off` 停止后续清理。

Linux 清理需要文件属主权限、目录写权限和本地文件系统读租约支持。遇到 `RETRY`、`HOLD` 或原件状态需核对时先查日志，勿强删。RC.3 开发预览已在一台 RK3588S 的 Linux 5.10.160 OverlayFS 上完成中继传输、独立归档与收到回执后清理。固件、挂载和数据盘可能不同，部署时仍需用样例复验。

## 日常管理

| 操作 | 命令 |
| --- | --- |
| 脱敏诊断、最近本机记录 | `./client doctor`、`./client logs` |
| 机器可读状态、复核目录并重连 | `./client status --json`、`./client reconnect` |
| 查看系统服务、重启 | `./client service status`、`./client service restart` |
| 暂停或恢复系统服务 | `./client service stop`、`./client service start` |
| 卸载系统服务，保留程序、配对和数据 | `./client service uninstall` |
| 查看用户服务或卸载 | `./client service status --user`、`./client service uninstall --user` |

使用用户服务时，每条 `service` 管理命令末尾都要加 `--user`。切换方式前先卸载原服务，卸载不会关闭已保存的清理开关。需要停用清理时先用 `./client cleanup off`。安装后建议在维护窗口验证重启、离线积压与恢复。

故障见同目录的 `TROUBLESHOOTING.md`。请保留 `state/`，其中含私钥和会话，不要提交或复制到其他设备。

空闲时文件事件会唤醒后台处理，定期复查仍保留。资源预算和用量检查见随包的 `RESOURCES.md`。
