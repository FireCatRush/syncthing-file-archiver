# 版本、发布和回滚

每次切版在集成 PR 里记录版本、目标提交、已通过的检查、未覆盖的环境和是否允许对外发布。角色分工见[贡献说明](../CONTRIBUTING.md)。本地打包、合入默认分支、推送标签和公开 Release 是独立操作。未决定对外发布时可停在候选包验收，不推标签。

<details>
<summary>复制到集成 PR 的交付记录</summary>

```md
**候选版与提交**　版本、完整提交、相关 Issue 和 PR
**使用者变化**　入口、数据路径、清理行为、升级与回退
**验收记录**　CI 链接、实际包摘要、平台与模式、试用反馈和修复复测
**未验或阻断**　影响、临时处置、跟踪 Issue
**发布决定**　仅开发预览 / 允许候选试用 / 允许公开预发布 / 允许正式发布
**公开后复核**　Release 链接、实际下载与摘要、三处下载入口更新
```

</details>

## 一、对照用户能看到的内容

- [ ] **版本一致**　[VERSION](../VERSION) 使用 `主.次.修订` 或 `主.次.修订-rc.N`。标签在前面加 `v`。[更新记录](../CHANGELOG.md)、四份平台 README 和 `docs/releases/v版本号.md` 指向同一版。说明中区分新安装与沿用清理配置。
- [ ] **下载无歧义**　[首页](../README.md)、[服务端](server/README.md)、[客户端](client/README.md) 分清已公开下载和候选手册。候选说明以包名和随包文件为准，不预挂尚不存在的附件地址。界面截图使用演示信息。
- [ ] **解压可用**　逐包打开 `README.md`、`TROUBLESHOOTING.md` 和 `RESOURCES.md`，Windows 再核对 `WINDOWS.md` 与 `开始使用.txt`。对照程序实际菜单和命令，确认首次配对、默认目录、试传、关闭与重开、停用自启、卸载服务均可操作。Linux 核对脚本换行、执行权限和安装账号。
- [ ] **升级可退**　[迁移说明](migration.md)与[安全说明](../SECURITY.md)覆盖备份、旧启动方式交接、权限、归档目录和清理周期。发行说明列出不兼容变化、签名状态与尚未验证的条件。
- [ ] **来源明确**　复核 [MIT](../LICENSE)、[第三方声明](../THIRD_PARTY_NOTICES.md)、[上游锁定清单](../internal/upstream/syncthing.json) 与包内许可。升级 Syncthing 时独立复核官方压缩包、可执行程序和对应源码的 SHA-256，更新锁定值前查明所有差异。
- [ ] **可公开**　检查 `git status`、`git ls-files`、差异、提交历史和作者身份。不要公开运行目录、设备标识、登录信息、截图中的密钥或现场数据。

## 二、构建并核对七份附件

从与目标提交一致的干净检出运行 `go run ./cmd/release`。已缓存上游文件时可追加 `-offline`。输出在 `releases/v版本号/`，可用 `-out build/verify-release` 在另一空目录重建。已有异版内容会阻止覆盖。`build/preview` 的提交标记为 `dev`，没有源码包，也可能保留其他版本文件，仅供开发测试。

| 附件 | 数量 | 复核内容 |
| --- | ---: | --- |
| Windows x64 ZIP | 2 | 服务端和客户端各一份，`SFA.exe` 及对应的 `server.exe` 或 `client.exe` |
| Linux 客户端 tar.gz | 2 | x64、ARM64 各一份，含 `client`、`install.sh`、`start.sh` |
| `syncthing-file-archiver-v版本号-source.zip` | 1 | 目标提交的源码与说明，不含运行实例。在 Git 检出中对照 `git ls-tree` 核对全部路径，与 GitHub 自动显示的源码链接分开核对 |
| `manifest.json` | 1 | 项目版本、提交、Go 版本、上游来源、四个角色程序和两个桌面入口摘要，以及五个压缩包摘要 |
| `SHA256SUMS` | 1 | 恰好六条，覆盖五个压缩包和清单本身 |

从仓库根目录执行。这里检查的是完整交付目录，单包用户只需核对下载的那一项。摘要用于检查文件完整性，分发者身份仍需可信渠道或签名。

```powershell
$version = (Get-Content -Raw VERSION).Trim()
$dir = Join-Path releases "v$version"
./scripts/check.ps1 -ReleaseDir $dir
$manifest = Get-Content -Raw (Join-Path $dir 'manifest.json') | ConvertFrom-Json
if ($manifest.version -ne $version -or $manifest.commit -ne (git rev-parse HEAD)) {
    throw '构建提交或版本不一致'
}
$names = @($manifest.packageSHA256.PSObject.Properties.Name) + 'manifest.json'
$files = @(Get-ChildItem -Force -LiteralPath $dir)
$lines = @(Get-Content -LiteralPath (Join-Path $dir 'SHA256SUMS'))
if ($files.Count -ne 7 -or $names.Count -ne 6 -or $lines.Count -ne 6) {
    throw '发布附件或摘要数量异常'
}
foreach ($name in $names) {
    if ($name -cnotin $files.Name) { throw "缺少 $name" }
    $hash = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $dir $name)).Hash
    if ("$hash  $name" -notin $lines) { throw "摘要不一致 $name" }
}
```

Linux 在完整交付目录执行 `sha256sum -c SHA256SUMS`。两次构建应使用同一提交和工具链。若摘要不同，先定位差异，再确定验证对象。

## 三、决定试用范围

- [ ] [Checks](../.github/workflows/ci.yml) 在目标提交对应的 Windows 与 Ubuntu 作业通过。另从待交付目录运行包级检查。PR 的预览包验证与最终附件验证分别留证。
- [ ] 实测首次配对、两台设备同名文件、断线积压、重启续传、主动停止、原件默认保留和回执后清理。核对错误回执、标记丢失、目录冲突或原件改变时不误删。
- [ ] 试用者只拿压缩包和随包说明，在新目录完成首份归档。界面改动补做[浏览器回归](validation/v3/ux-rc.3.md)。记录平台、模式、步骤、结果、提交或包摘要，关联到原 Issue。
- [ ] 改动监听、轮询、缓存或并发时，附[性能记录](validation/v3/performance.md)。比较同一主机与文件集下的空闲开销、批量完成时间、唤醒和异常恢复。若资源节省伴随等待变长，应在候选说明中写明。
- [ ] 分开记录模拟与实机、进程重启与整机冷启动、登录启动与无人登录服务、磁盘告警与持续满盘恢复。未验条件在发行说明标明，不能凭单元测试宣称通过现场验收。

出现误删、错误回执、覆盖已有归档、身份泄露、摘要异常或测试失败时，先阻止分发，修复后重建复验。需要长期无人值守的部署另行核对目标设备的冷启动、断电、积压、满盘恢复及独立备份恢复结果。

## 四、GitHub 草稿和公开后的核对

1. 确认有发布决定、版本提交和目标仓库，复核分支与标签写权限。为已验证提交创建与 `VERSION` 匹配的注释标签，只推送对应标签。保留旧标签。
2. [Draft release](../.github/workflows/release.yml) 由版本标签推送触发。Ubuntu 构建并校验一组附件。Windows 和 Ubuntu 下载同一组附件执行测试。通过后，有写权限的独立步骤创建草稿，RC 标记为预发布。普通分支推送和 PR 只执行 Checks。
3. 草稿中核对标签指向、标题、版本说明、预发布标记和七份附件。比对附件清单提交和本地已验版本，核对 SHA-256。附件或版本说明有误时先停止发布。草稿不提供公开下载。
4. 经明确授权公开后，从未登录的访问路径核对下载、摘要和解压试传。验证通过再单独更新首页和两份角色页的下载入口、候选提示与教程链接。将版本链接和复验结果回填 Issue 与 PR，跟踪未完成的现场项目。

## 五、异常回退

先关闭客户端清理，暂停投放并保全原件、归档、状态和未确认记录。按[迁移与回退](migration.md)停止新版托管，成套恢复已备份的程序、配置和数据，重新试传。单独保全升级后新增的归档。公开版存在问题时发布风险提示，使用新标签交付修复，保留既有版本的可追溯性。
