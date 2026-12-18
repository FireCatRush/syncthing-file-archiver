# 更新记录

## v3.0.0-rc.1 · 2026-12-18

- 改为原版 Syncthing 直接监听成品目录，现场不再生成 `.pkt` 数据副本。要求唯一文件名和回执前保留成品。
- Windows 提供原生服务端与客户端、本机中文页面。Linux x64、ARM64 提供无界面客户端。
- 一台 Windows 服务端接收多台客户端，逐台配对、暂停与恢复，按设备目录隔离归档。
- 使用官方 REST API 获取连接与进度。独立归档回读后逐份确认，可选清理默认关闭，首次回执后才能开启。
- 加入按角色分发、上游校验、离线说明、状态与密钥排除、GitHub 构建和草稿发布流程。

**兼容性变化**　与 V1 / V2 的队列、配对及回执不互通。旧实例请按[迁移说明](docs/migration.md)处理。

## v2

MonitorPilot 引入逐文件确认和可选清理。采用独立投递包，需额外现场磁盘空间。见 [V2 记录](docs/validation/v2/report.md)。

## v1

MonitorPilot 首次打通 Linux 向 Windows 的独立归档。见 [V1 记录](docs/validation/v1/report.md)。
