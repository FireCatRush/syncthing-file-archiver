# 开发、测试与本地恢复

自研程序仅使用 Go 标准库。主模块在仓库根目录，目标平台为 Windows x64、Linux x64 和 Linux ARM64。版本由 [VERSION](../VERSION) 提供。开发与 CI 基线为 Go 1.27.5，运行包设置 `CGO_ENABLED=0`。

## 仓库导航

| 目录 | 用途 |
| --- | --- |
| `cmd/server`、`cmd/client` | 两个角色的启动入口 |
| `internal/app` | CLI、本机 HTTP、受控操作、工作进程和静态中文页面 |
| `internal/profile` | 配对信息、ID 校验、本地配置、设备隔离 |
| `internal/transport` | 官方 CLI 引导、进程生命周期、REST 读写与事件 |
| `internal/transfer` | 成品登记、独立归档、回执、Windows 与 Linux 的清理保护 |
| `internal/localfile` | 小文件原子写入、轮转日志 |
| `internal/upstream` | 原版程序版本、SHA-256 和启动前校验 |
| `cmd/release`、`internal/bundle`、`deploy` | 发布工具、归档读写和启动脚本 |
| `internal/integration` | 对实际压缩包进行内容检查和回环传输测试 |
| `docs`、`third_party`、`.github` | 角色教程、验证记录、第三方许可和发布流程 |

## 常用命令

在根目录执行。Windows 可用系统 Go 或不纳入 Git 的 `tools/go/bin/go.exe`。脚本自动选择可用工具，运行前保存环境，结束时恢复。Linux 上使用已安装的对应版本。

```powershell
./scripts/check.ps1
./scripts/check.ps1 -Integration
./scripts/check.ps1 -Integration -Offline
```

第一行检查格式、静态分析、单元测试和交叉编译。第二行还会获取并核对三个官方压缩包，构建四份预览包，再启动临时实例做真实传输。第三行适合已缓存上游包的机器。预览包输出至 `build/preview`，不要把预览目录当成发布目录。

```sh
go test -trimpath -count=1 ./...
go vet ./...
go run ./cmd/release -preview
SFA_RELEASE_DIR="$PWD/build/preview" go test -v -count=1 -timeout 6m ./internal/integration
```

上游缓存位于 `build/upstream`。`go run ./cmd/release -prepare` 可只下载并核对，`-offline` 则禁止下载。应用启动还会单独校验旁边的上游程序。直接运行 `go run ./cmd/client` 不会自动带上运行包的 `vendor`，日常验证请解压预览包。重复测试使用全新目录和生成的无敏感数据。

集成测试只使用 `127.0.0.1`、操作系统临时目录和新身份。Windows 运行实际服务端和两个客户端。Linux 运行实际客户端和临时编译的同代码服务端测试程序。交叉执行测试时可通过 `SFA_TEST_SERVER` 提供自行编译的本地 Linux 测试程序路径。Linux 删除测试要求本机文件系统支持读租约。`go test -race ./internal/...` 另需支持竞态检测的本机工具链。

修改归档逻辑，要同时测数据先到、记录先到、损坏内容、错误回执、写入占用、同名替换、停机和重启。修改分发时应检查 [发布流程](releasing.md)。修改同步参数先看[设计说明](architecture.md)与[官方 REST API](https://docs.syncthing.net/rest/index.html)，并更新矩阵与验证记录。

## 本地资源与版本保护

`tools/go/` 可存便携编译器，`build/` 存缓存和本机实验，`releases/` 存各版本的交付物，`backups/` 存离线 Git bundle 和摘要。这些都不进入源码历史。历史部署包存放在 `releases/v1/`、`releases/v2/`，旧文档见 [V2 手册](legacy/v2/usage.html)。没有跟踪的数据不会随 Git 恢复。

```sh
git status --short --branch
git log --oneline --decorate -8
git tag --list
git bundle create backups/local.bundle --all
git bundle verify backups/local.bundle
git clone backups/local.bundle ../sfa-recovery
```

给备份使用未占用的文件名，恢复使用全新目录。另行保存用户数据、配置、密钥和发布包到受控介质。切勿向公共仓库上传本地 bundle、运行目录或设备身份。
