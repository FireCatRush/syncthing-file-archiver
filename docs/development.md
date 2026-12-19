# 开发、测试与本地恢复

自研运行程序只依赖 Go 标准库。可选的浏览器测试使用 Node.js，依赖仅供开发。主模块在仓库根目录，目标平台为 Windows x64、Linux x64 和 Linux ARM64。版本由 [VERSION](../VERSION) 提供。开发与 CI 基线为 Go 1.27.5，运行包设置 `CGO_ENABLED=0`。

## 仓库导航

| 目录 | 用途 |
| --- | --- |
| `cmd/server`、`cmd/client`、`internal/entry` | 角色入口、命令行及服务分流 |
| `cmd/sfa-desktop`、`internal/windowsapp`、`internal/winresource` | Windows 桌面入口、托盘、登录启动、进程监护、服务与程序资源 |
| `internal/systemd` | Linux 服务单元生成与生命周期管理 |
| `internal/app` | CLI、本机 HTTP、受控操作、工作进程和静态中文页面 |
| `internal/profile` | 配对信息、ID 校验、本地配置、设备隔离 |
| `internal/transport` | 官方 CLI 引导、进程生命周期、REST 读写与事件 |
| `internal/transfer` | 成品登记、独立归档、回执、Windows 与 Linux 的清理保护 |
| `internal/localfile` | 小文件原子写入、轮转日志 |
| `internal/upstream` | 原版程序版本、SHA-256 和启动前校验 |
| `cmd/release`、`internal/bundle`、`deploy` | 发布工具、归档读写和启动脚本 |
| `internal/integration` | 验证实际压缩包内容、回环传输、Windows 后台退出和恢复 |
| `scripts/ux` | Chrome、Edge 操作回归和无障碍检查 |
| `docs`、`third_party`、`.github` | 角色教程、验证记录、第三方许可和发布流程 |

## 常用命令

在根目录执行。Windows 可用系统 Go 或不纳入 Git 的 `tools/go/bin/go.exe`。脚本自动选择可用工具，运行前保存环境，结束时恢复。Linux 上使用已安装的对应版本。

```powershell
./scripts/check.ps1
./scripts/check.ps1 -Integration
./scripts/check.ps1 -Integration -Offline
```

第一行检查格式、静态分析、单元测试和交叉编译。第二行还会获取并核对三个官方压缩包，构建四份预览包，再启动临时实例做真实传输。第三行适合已缓存上游包的机器。预览包输出至 `build/preview`，清单中 `commit` 为 `dev`，可能留有其他版本。按清单选取对应文件。验收干净提交的交付目录用 `./scripts/check.ps1 -ReleaseDir releases/v版本号`，见[发布清单](releasing.md)。

```sh
go test -trimpath -count=1 ./...
go vet ./...
go run ./cmd/release -preview
SFA_RELEASE_DIR="$PWD/build/preview" go test -v -count=1 -timeout 6m ./internal/integration
```

上游缓存位于 `build/upstream`。`go run ./cmd/release -prepare` 可只下载并核对，`-offline` 则禁止下载。应用启动还会单独校验旁边的上游程序。直接运行 `go run ./cmd/client` 不会自动带上运行包的 `vendor`，日常验证请解压预览包。重复测试使用全新目录和生成的无敏感数据。

集成测试只使用 `127.0.0.1`、操作系统临时目录和新身份。Windows 运行实际服务端和两个客户端。Linux 运行实际客户端和临时编译的同代码服务端测试程序。交叉执行测试时可通过 `SFA_TEST_SERVER` 提供自行编译的本地 Linux 测试程序路径。Linux 删除测试要求本机文件系统支持读租约。`go test -race ./internal/...` 另需支持竞态检测的本机工具链。

## 按改动选择验收项目

| 变更 | 核对重点 |
| --- | --- |
| 投递与归档 | 数据先到、记录先到、同名隔离、损坏内容、错误回执、标记丢失、原件替换、写入占用。先用默认保留样例，再用另一份样例试清理，分别读取独立归档 |
| 后台与托管 | 重复启动、启动失败、非正常退出后恢复、用户主动停止、接管与卸载。测试只操作隔离实例，登录项、真实服务安装和无人登录重启另记结果 |
| 资源使用 | 按[性能对照](validation/v3/performance.md)核对端侧与服务端，保留相同的测试周期、数据量、版本和进程口径。验证长时间安静后的首份文件、空文件及相同大小的不同文件 |
| UI 和命令行 | 独立试用者只读随包说明，验证配对、样例结果与告警处置。按[设计约定](design.md)检查窄屏、键盘与错误提示 |
| 同步参数 | 复核[架构说明](architecture.md)与[官方 REST API](https://docs.syncthing.net/rest/index.html)，记录网络方式、断网重试和暂停范围 |
| 分发和文档 | 比对程序入口、架构、包名、摘要、版本、截图和恢复步骤。试读解压后的文档，避免依赖只存在于源码树的相对链接 |

### 浏览器回归

Windows x64 使用 Node.js 20 以上、npm、系统 `tar.exe` 和已安装的 Chrome 或 Edge。准备当前版本 Windows 两个运行包及 `manifest.json` 后，从仓库根目录运行。测试使用 [Playwright Core 和 axe-core 的锁定版本](../scripts/ux/package-lock.json)，运行包无需 Node.js。

```powershell
npm ci --prefix scripts/ux --ignore-scripts --no-audit --no-fund
$env:SFA_BROWSER = 'chrome'
node scripts/ux/test.mjs build/preview
node scripts/ux/relay.mjs
$env:SFA_BROWSER = 'msedge'
node scripts/ux/test.mjs build/preview --dark --touch --narrow
node scripts/ux/relay.mjs --dark --touch --narrow
```

`test.mjs` 在本机直连，指定其他目录可测最终交付包。`relay.mjs` 使用本地页面和模拟响应验证中继提示，不建立网络会话。结果和截图在 `build/ux-qa/`，仅供本地复核。公开记录需脱敏。范围与限制见[管理页验收](validation/v3/ux-rc.3.md)。[Checks](../.github/workflows/ci.yml) 执行双平台回环和 Linux 竞态测试。分支推送及同仓库 PR 还会在 GitHub 一次性运行器上分别验证 Windows SCM 和 Linux systemd 的安装、重启、传输与卸载。来自派生仓库的 PR、独立标签构建流程和本机常规测试均不安装系统服务。浏览器和现场验收另行记录。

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
