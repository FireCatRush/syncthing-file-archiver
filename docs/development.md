# 开发与版本管理

## 工作目录

仓库根目录就是 Go 模块根目录。旧版投递包中名为 `source/` 的目录对应这里的 `*.go` 和 `go.mod`。开发时在仓库里修改，运行实例、已配对设备和备份另存。

- `deploy/windows-amd64/Start.cmd` 与 Windows 的 `receive.exe` 放在一起。
- `deploy/linux-arm64/start.sh` 随 RK3588 的 `send` 分发。Linux x64 和 WSL2 使用 `./send`。
- [默认配置](../deploy/linux/config.example.json)复制到发送程序旁并命名为 `config.json`。保持 `delete_after_upload` 为 `false` 进行首次试传。
- `docs/validation/` 保留每版的本机验证记录、测试样例摘要、原始程序和部署包的 SHA-256。历史报告中的路径以当时的部署包为准。

## 本地工具与交付物

以下目录由 Git 忽略。新克隆的仓库需要另行准备工具和部署包。

| 仓库内相对路径 | 内容 |
| --- | --- |
| `tools/go/` | Windows x64 便携版 Go 1.27.5 |
| `releases/v1/`、`releases/v2/` | 原始部署压缩包。V2 的 `MonitorPilot-v2-QuickStart.zip` 包含手册及三种平台程序 |
| `backups/` | Git 离线备份与 SHA-256 校验文件。迁移前的快照单独保存在 `3cb1276/` |

运行中的 Windows 接收端独立放在 `D:\MonitorTransfer\windows-amd64`。归档目录和配对状态只在运行实例中维护。请将重要备份另存到独立介质，清理仓库时避开这些未跟踪目录。

## 验证改动

项目只用 Go 标准库。导入基线使用 Go 1.27.5，目标为 Windows x64、Linux x64 和 Linux ARM64。单元测试无需启动 Syncthing，测试文件只写到临时目录。Linux 的自动删除测试需要本地文件系统支持读租约。

在仓库根目录执行以下命令，Linux 和 Windows 都可以运行。

```sh
go test -count=1 -trimpath .
go vet .
```

PowerShell 可使用[检查脚本](../scripts/check.ps1)运行当前平台单元测试，对三个目标分别运行 `go vet` 并编译程序。编译结果写到 `build/<系统>-<架构>/`。脚本不连接现场、不启动同步，也不修改部署目录。请在 Linux 或 WSL2 上另跑 Linux 专属测试。

```powershell
.\scripts\check.ps1
```

要验证原版 V2，使用 Go 1.27.5 和 `-CheckV2`。没有全局 Go 环境时，用 `-GoExe` 指向便携版编译器。下面路径是本机示例。

```powershell
.\scripts\check.ps1 -GoExe '.\tools\go\bin\go.exe' -CheckV2
```

`-CheckV2` 对照[原版应用二进制摘要](validation/v2/binaries.sha256)检查结果。新功能可能改变摘要，开发期间执行普通检查即可。复现时关闭 Git 版本信息嵌入，设置 `CGO_ENABLED=0`，编译参数为 `-trimpath -buildvcs=false -ldflags "-s -w"`。

## 本地联调

1. 在仓库外分别新建 Windows 和 Linux 运行目录。可从对应版本的干净部署包解压。用本次编译产物替换测试目录里的同名应用。请避开正在使用的接收端、采集目录和 `state/`。
2. 传输依赖是 [Syncthing 2.2.0](https://github.com/syncthing/syncthing/releases/tag/v2.2.0)。沿用对应平台的原版 `vendor/`，包括程序、作者和许可证文件。程序启动时会核对二进制摘要。更新第三方版本时同时核对平台源码中的摘要、配置兼容性和随附许可文件。
3. 先按[部署步骤](deployment.md)配对两个测试实例，选 `direct`，用新建的无敏感内容样例验证。核对源文件、归档内容的 SHA-256 和同一投递编号的 `ACK`。
4. 需要测试清理时只在专用的临时目录启用。验证离线不删、写入中的文件不被删除、同名新版本保留，随后关闭清理。测试完停止两端。开启公共中继和接入真实设备属于独立现场验证。

## Git 使用

`main` 为本地主分支。`v1`、`v2` 是已导入的试用版本。用独立分支开发，提交前核对暂存区。已有标签保持不变，新版本使用新标签。

```sh
git status --short --branch
git log --graph --decorate --oneline --all
git diff --stat v1 v2
git switch -c codex/my-change
```

按实际修改的文件选择性执行 `git add`，然后检查并提交。

```sh
git diff --cached --check
git diff --cached
git commit -m "描述这次变更的目的"
```

只读查看旧版时可用 `git show v1:main.go`。需要单独运行旧版时，可以用 `git worktree add --detach ../archiver-v1 v1` 创建独立工作目录，避免覆盖当前修改。

请勿提交设备密钥、配对文件、日志、归档、待传数据和可执行文件。默认目录由 [Git 忽略规则](../.gitignore) 保护。手工指定的其他数据目录应放在仓库外。

## 离线备份与恢复

Git bundle 只包含已提交的文件和引用。未提交的改动、被忽略的运行数据、Go 编译器以及部署压缩包需另行保存。备份是生成时的快照，后续提交后需再次创建。可在仓库根目录用 PowerShell 生成带时间的备份。

```powershell
New-Item -ItemType Directory -Path .\backups -Force | Out-Null
$backup = "./backups/syncthing-file-archiver-$(Get-Date -Format yyyyMMdd-HHmmss).bundle"
git bundle create $backup --all
git bundle verify $backup
```

在另一台电脑上，将备份文件放到当前目录，使用实际文件名恢复到一个全新目录。

```sh
git clone syncthing-file-archiver.bundle restored-archiver
git -C restored-archiver fsck --full
git -C restored-archiver tag --list
```
