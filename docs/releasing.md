# 版本、发布和回滚

新版本标签使用 `v主.次.修订`，候选版追加 `-rc.N`。项目版本独立于 Syncthing，兼容性或清理语义变化需在更新记录中单列。旧标签 `v1` 和 `v2` 保留。

## 切版前

- [ ] 统一更新 `VERSION`、[更新记录](../CHANGELOG.md)、[首页](../README.md)、四份平台说明的文件名和 `docs/releases/v版本号.md`。
- [ ] 核对上游出处、许可和 API。升级 Syncthing 时从官方发布页复核压缩包、程序及源码的 SHA-256，更新 [锁定清单](../internal/upstream/syncthing.json) 与[声明](../THIRD_PARTY_NOTICES.md)。遇到不一致立即停止。不要用下载结果自行覆盖锁定值。
- [ ] 完成 Windows 和 Linux 测试、断线重启、目录隔离、错误回执与清理测试，记录未覆盖的网络和实机条件。
- [ ] 检查 `git status`、`git ls-files`、标签、提交作者邮箱和历史，排除私钥、凭据、日志、业务数据与公司内部标识。

## 本地构建

在干净的版本提交上从根目录运行。发布命令不会创建 Git 标签，不推送代码，也不会顺带上传 Release。

```sh
go run ./cmd/release
```

输出到 `releases/v版本号/`。首次从上游获取指定压缩包后，缓存可用 `go run ./cmd/release -offline` 复用。已有目录含其他内容或异版文件时拒绝覆盖。可用 `-out build/verify-release` 在另一空目录重建并比较摘要。

| 产物 | 怎么核对 |
| --- | --- |
| 四个运行包 | 按角色、架构和版本分别核对，验收从解压后的程序启动 |
| `syncthing-file-archiver-v版本号-source.zip` | 对应提交的 Git 跟踪内容，不含本地提交历史和运行实例 |
| `manifest.json` | 提交、Go 和 Syncthing 版本，各平台官方来源、程序与包摘要 |
| `SHA256SUMS` | 对四个运行包、源码包和清单做 SHA-256 校验 |

验证发布目录的脚本示例使用当前候选版。

```powershell
$dir = Join-Path releases ('v' + (Get-Content -Raw VERSION).Trim())
./scripts/check.ps1 -ReleaseDir $dir
Push-Location $dir
Get-Content SHA256SUMS | ForEach-Object {
    $digest, $name = $_ -split '  ', 2
    if ((Get-FileHash -Algorithm SHA256 -LiteralPath $name).Hash -ne $digest) { throw $name }
}
Pop-Location
```

Linux 在发布目录执行 `sha256sum -c SHA256SUMS`。摘要帮助检查完整性，分发者身份仍需可信的来源或签名。当前包没有项目方代码签名。

## GitHub

1. 仓库公开前检查提交历史与身份。如果不打算公开旧工程历史，可用已审查的源码 ZIP 在新目录新建仓库，设置合适的公开提交身份。使用新历史后，须以新提交重新构建和打标签。
2. 设置默认分支、分支保护、私密漏洞报告和标签推送权限。先让 [Checks](../.github/workflows/ci.yml) 在受控仓库验证 Windows、Linux 两套环境。不要向 PR 提供部署密钥。
3. 本地创建与 `VERSION` 一致的注释标签。明确决定对外发布时，单独推送对应提交与该标签。避免批量上传全部历史标签。
4. [Draft release](../.github/workflows/release.yml) 仅由匹配的版本标签触发，检查版本、发行说明、上游摘要及成品包。Windows 和 Linux 都验证构建产物后，才允许创建有写权限的草稿。RC 草稿带预发布标记。人工核对附件、限制、迁移说明和源代码后再发布。

## 回滚

发现回执或删除异常，立即在客户端关闭清理，必要时停止两端并保全原件、归档及状态。新版本使用新标签，不移动已有版本。按[迁移与回退](migration.md)恢复已备份的程序和状态，重做试传。不能通过还原 Git 代替数据恢复。
