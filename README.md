# syncthing-file-archiver

MonitorPilot V1 将 Linux 端的文件通过 Syncthing 投递到 Windows，按相对路径独立归档，源文件会保留。Windows 回读校验成功后返回回执，Linux 清理已确认的队列副本。

- [部署与操作](docs/deployment.md)
- [本机验证记录](docs/validation/v1/report.md)
- [原试用包校验值](docs/validation/v1/packages.sha256)
- [可执行文件校验值](docs/validation/v1/binaries.sha256)

本次提交从原 V1 试用包导入。Go 模块位于仓库根目录，启动脚本在 `deploy/`，第三方程序与运行数据单独保管。
