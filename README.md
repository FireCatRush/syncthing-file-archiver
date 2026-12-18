# Syncthing File Archiver

把多台现场设备的成品文件回传到一台 Windows 电脑。服务端按设备独立归档，客户端可在收到有效回执并复核原件后，**逐份释放磁盘空间**。

适用于监测站、工控机和 RK3588 等设备。V3 由原版 Syncthing 直接监听专用目录，现场无需再为同一份文件保留整份投递副本。自研部分负责部署、设备配对、归档与安全清理。

**[下载 v3.0.0-rc.2 预发布版](https://github.com/FireCatRush/syncthing-file-archiver/releases/tag/v3.0.0-rc.2)** · [版本说明](docs/releases/v3.0.0-rc.2.md) · [验证记录](docs/validation/v3/rc.2.md)

## 下载安装包

先选接收文件的[服务端](docs/server/README.md)，再为每台现场设备选一个[客户端](docs/client/README.md)。运行包已带对应平台的 Syncthing。点击下表中的包名即可下载，下载后可用 [SHA256SUMS](https://github.com/FireCatRush/syncthing-file-archiver/releases/download/v3.0.0-rc.2/SHA256SUMS) 校验。标有 `source` 的源码包仅用于开发。

| 用途 | 系统与架构 | 下载 | 教程 |
| --- | --- | --- | --- |
| 接收与归档 | Windows x64，NTFS | [`sfa-server-windows-amd64-v3.0.0-rc.2.zip`](https://github.com/FireCatRush/syncthing-file-archiver/releases/download/v3.0.0-rc.2/sfa-server-windows-amd64-v3.0.0-rc.2.zip) | [服务端](docs/server/windows-amd64/README.md) |
| 现场回传 | Windows x64 | [`sfa-client-windows-amd64-v3.0.0-rc.2.zip`](https://github.com/FireCatRush/syncthing-file-archiver/releases/download/v3.0.0-rc.2/sfa-client-windows-amd64-v3.0.0-rc.2.zip) | [原生 Windows](docs/client/windows-amd64/README.md) |
| 现场回传 | Linux x86_64 | [`sfa-client-linux-amd64-v3.0.0-rc.2.tar.gz`](https://github.com/FireCatRush/syncthing-file-archiver/releases/download/v3.0.0-rc.2/sfa-client-linux-amd64-v3.0.0-rc.2.tar.gz) | [Linux x64](docs/client/linux-amd64/README.md) |
| 现场回传 | Linux aarch64 | [`sfa-client-linux-arm64-v3.0.0-rc.2.tar.gz`](https://github.com/FireCatRush/syncthing-file-archiver/releases/download/v3.0.0-rc.2/sfa-client-linux-arm64-v3.0.0-rc.2.tar.gz) | [RK3588 / ARM64](docs/client/linux-arm64/README.md) |

## 跑通第一份文件

1. **服务端**完整解压，在独立目录双击 `Start.cmd`。浏览器打开本机中文页面。选择网络，复制 `SFA3/…` 配对信息。
2. **客户端**独立解压。Windows 双击 `Start.cmd`，Linux 运行 `./start.sh`。粘贴配对信息，把本机设备 ID 交给服务端。
3. **服务端**核对完整 ID，点击「添加设备」，输入唯一名称。可重复添加不同客户端。等两边都显示「已连接」。
4. **客户端**点击「发送测试文件」或另开终端执行 `./client probe`。在服务端 `Archive/设备名/` 打开测试文件，确认客户端收到回执并保留原件。
5. 后续只需向客户端 `Drop/` 投放成品。若有专用成品目录，可在首次配对时指定它替代 `Drop`。关闭网页后仍可运行，启动窗口需保留。

**网络选择**　同一内网或已互通的 VPN 用直连，指定服务端可监听的私有 IPv4 和 TCP 端口。跨网方式使用公共发现和[加密中继](https://docs.syncthing.net/users/relaying.html)，需两端允许相应外网访问。通常无需操作路由器。公司统一出口地址不能直接用于内网监听。两端均需在线才能完成一轮传输和确认。

<details>
<summary>查看 Windows 界面示例（演示数据）</summary>

![多设备归档界面](docs/images/server.png)

![现场客户端发送路径和清理记录](docs/images/client.png)

</details>

## 数据放在哪里，什么时候删除

```text
现场客户端                                 服务端
Drop/站点/001.jpg  ──── Syncthing ────►   同步工作区
       │                                    │ 独立写入、回读、校验
       │                                    ▼
       └── 收到匹配回执并复核 ◄──────────  Archive/设备名/站点/001.jpg
             │
             └── 默认保留，开启清理后才删除这份原件
```

- **只监听指定目录及子目录**，包括已有文件。可先写 `001.jpg.part`，写完关闭后改名为 `001.jpg`。点开头的条目和 `.part`、`.tmp`、`~` 后缀会跳过。用唯一文件名，收到回执前不要覆盖、移动或删除。
- **默认不删除。** 收到第一份有效回执后，核对归档，再在客户端「设置清理」输入 `DELETE`，或执行 `./client cleanup on --confirm DELETE`。只处理本次开启后新登记的文件。用第二份样例验证。可用 `./client cleanup off` 关闭。
- **清理仅作用于发送目录里的那一份。** 如果从其他位置复制进来，原位置的文件不会被删除。想节省现场空间，可直接写入发送目录，或在同盘移动已完成的文件。
- 删除会同步至服务端临时接收区，独立归档保留。断网期间未确认的文件会积压。客户端采用保留模式时，服务端还会存一份同步数据。重要归档需要额外备份。

[操作和状态排查](docs/TROUBLESHOOTING.md) · [文件与回执机制](docs/architecture.md) · [安全注意事项](SECURITY.md)

## 哪些是官方功能

| 归属 | 负责什么 | 在哪里 |
| --- | --- | --- |
| [Syncthing 官方应用](https://github.com/syncthing/syncthing/releases/tag/v2.2.0) | 文件监听、块传输、连接加密、重试与断点恢复、设备状态和官方 Web 界面 | 运行包 `vendor/`，原版二进制，版本和摘要由[上游清单](internal/upstream/syncthing.json)锁定 |
| 本项目的集成代码 | 启动独立实例、配对、设备隔离、网络选择和[官方 REST API](https://docs.syncthing.net/rest/index.html)调用 | [transport](internal/transport/) · [profile](internal/profile/) |
| 本项目的归档逻辑 | 投递记录、独立归档、摘要回读、回执与受保护的逐份删除 | [transfer](internal/transfer/) |
| 本项目的界面和分发 | 中文引导、本机状态页、无界面命令行、启动脚本和打包校验 | [app](internal/app/) · [cmd](cmd/) · [deploy](deploy/) |

本项目独立开发。自研部分使用 [MIT License](LICENSE)，原版 Syncthing 使用 MPL-2.0。详见[第三方声明和对应源码](THIRD_PARTY_NOTICES.md)。

## 维护

[开发与测试](docs/development.md) · [发版与回滚](docs/releasing.md) · [更新记录](CHANGELOG.md) · [贡献说明](CONTRIBUTING.md) · [迁移与回退](docs/migration.md)
