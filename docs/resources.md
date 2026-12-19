# 后台运行与资源占用

**保持收发两端运行，工作时再处理文件。** 只需向指定发送目录投放已完成、文件名唯一的成品。无需反复打开管理页、定时启动客户端，也无需计算文件夹大小。

## 该选哪种运行方式

| 现场情况 | 建议做法 | 注意事项 |
| --- | --- | --- |
| Windows 已有人登录 | 双击 `SFA.exe`，确认配对后关闭浏览器。无需图标时可选「退出托盘（不停止传输）」 | 再次双击可重开面板。普通用户后台会在注销后退出 |
| Windows 无人值守 | 按运行包里的 `WINDOWS.md` 部署系统服务 | 管理员安装，服务自行管理进程。无需登录启动和常驻托盘 |
| Linux，含 RK3588 | 首次试传后用普通采集账号执行 `./install.sh`，由 systemd 托管 | 安装系统服务时需要管理员授权。`--user` 模式一般需用户登录 |
| 信号差或接收端关机 | 保持客户端运行，按预计最长离线时间预留本地容量 | 离线期间原件必须保留。检查 `status`、`doctor` 和服务端磁盘 |

### 为什么不按文件夹总大小决定是否发送

采集程序先在同一目录写 `camera-001.jpg.part`，写完再改名为 `camera-001.jpg`。这次改名没有改变总大小，却恰好是应该开始发送的时候。空文件、等量增删和独立回执也会让总字节数失去参考意义。逐个文件统计总量本身也需要遍历目录。

SFA 使用 Syncthing 的[文件监听](https://docs.syncthing.net/users/syncing.html)和[事件接口](https://docs.syncthing.net/rest/events-get.html)。通常事件到达后立即安排相关设备复查。空闲时状态查询约每 30 秒一次，Syncthing 的扫描基准为 120 秒，业务复查约每 180 秒一次。漏掉事件、积压或磁盘异常会推迟处理。**这些间隔不是送达时限。** 查看单份文件要核对归档及回执，不能只看同步百分比。

### 默认资源预算

| 范围 | 客户端 | 服务端 |
| --- | ---: | ---: |
| Syncthing 并行文件夹上限 | 2 | 4 |
| 单个文件夹的哈希和复制并发数 | 各 1 | 各 1 |
| 每个 Syncthing 进程处理传入数据请求的预算 | 32 MiB | 64 MiB |
| SFA 同时写入独立归档的文件数 | 不负责归档 | 最多 2 份，完成一份后释放名额 |

[这些设置](https://docs.syncthing.net/users/tuning.html)约束在途工作量。它们不预先占满对应内存，也不代表整个应用的内存上限。文件数、索引、收发队列、缓存和文件系统都影响实际占用。SFA 启动时会重建所管理的 Syncthing 配置，不要依赖手改 `config.xml` 长期调参。

## Linux 只读采样

管理员需要测现场开销时，可从同版本源码包另取 `scripts/measure-linux.sh`，与运行程序分开放置。使用启动客户端的普通账号，在源码根目录执行以下命令，将示例目录改为实际解压路径。x64 和 ARM64 均可。需要 Bash、procps、GNU coreutils、awk，以及读取自己两个进程的 `/proc` 和 `smaps_rollup` 的权限。

```bash
bash scripts/measure-linux.sh --observe "$HOME/sfa-client-linux-arm64" 200
```

`--observe` 不启动或停止程序，也不读投递日志。约 200 秒后分别列出客户端、Syncthing 和合计用量。`cpuCorePct` 以一个逻辑核为 100%，`rssMeanMiB` 为平均常驻内存。可分别在空闲时和投递代表性文件时运行一次。出现进程重启时，等服务稳定后重测。

## Linux 可选限额

已有回传影响采集时，先用一份普通大小的样例观察。以下操作仅适用于使用默认 **系统服务**、启用 cgroup v2 并提供 `cpu` 与 `memory` 控制器的 Linux。用户服务、前台运行或没有对应控制器的固件请跳过。不要直接照搬到正式采集任务中。

先确认当前安装和控制器，记录原始值。若已有组织配置的限额或定制单元，请保留现有策略。

```sh
./client service status
cat /sys/fs/cgroup/cgroup.controllers
systemctl show sfa-client.service -p ControlGroup -p CPUQuotaPerSecUSec -p MemoryHigh -p MemoryCurrent
```

在允许试验的设备上，可通过管理员权限给当前服务及其子进程临时设置用量。下例假定原来没有限额，CPU 最多使用相当于半个逻辑核的时间，192 MiB 是触发内存回收和限速的阈值，仍可能短时超过。应根据实际内存余量和文件量调整。

```sh
sudo systemctl --runtime set-property sfa-client.service CPUQuota=50% MemoryHigh=192M
systemctl show sfa-client.service -p CPUQuotaPerSecUSec -p MemoryHigh -p MemoryCurrent
./client probe --wait
./client status
```

在专用试验目录进行，`probe` 只创建小样例，并沿用当前清理策略。再用接近日常大小的副本测试，检查采集任务、队列、可用磁盘和归档耗时。若持续积压、采集变慢或出现内存压力，应及时解除测试限额。

```sh
sudo systemctl --runtime set-property sfa-client.service CPUQuota= MemoryHigh=infinity
systemctl show sfa-client.service -p CPUQuotaPerSecUSec -p MemoryHigh
```

`--runtime` 设置仅在本次开机周期内有效。停止或重启服务未必清除临时设置。没有确定设备余量前不建议设置很低的硬内存上限，进程可能被系统终止。详见 [systemd 资源控制](https://www.freedesktop.org/software/systemd/man/latest/systemd.resource-control.html)与 [systemctl set-property](https://www.freedesktop.org/software/systemd/man/latest/systemctl.html)。
