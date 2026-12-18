# 本机验证记录

2026-12-18 · 单台 Windows x64 电脑 · WSL2 Ubuntu · Syncthing 2.2.0 · 单设备试用

## 传输了什么

全程只投递临时生成的测试文件。两端使用 WSL 虚拟网卡的私网 IPv4 直连。传输日志确认 TLS 1.3。关闭外部发现、中继、UPnP / NAT 自动映射、Web 管理页和自动更新。没有更改监测项目、现有 FTP 配置、路由器或 Windows 防火墙。

| 测试 | 结果 |
| --- | --- |
| Ubuntu x86_64 → Windows，含中文子目录的 CSV、文本、零字节文件、2 MiB 随机文件 | 4 份校验通过，4 份回执 |
| 已归档后删除 Linux 端的 CSV | Windows 的内容与原 SHA-256 一致 |
| Windows 接收端停机，Linux 新增 offline.csv，更新 same.txt，同一时间有 2 个包滞留 | 两份文件均落入独立发送队列 |
| 删除已入队的 offline.csv 源文件，停止并重启两端 | 2 份补传成功，2 份回执，旧版 same.txt 原样保留，新版保留摘要后缀 |
| 两轮结束后检查 | 6 份归档，6 份回执，两端数据队列均为 0。没有把 .part 临时文件和符号链接作为普通文件发送 |
| 用 QEMU 和 PRoot 在 Ubuntu 本机运行实际 Linux ARM64 发送程序与 ARM64 Syncthing，以 -source 指定独立目录 | abc/投递测试.txt 到达独立 Windows 接收实例，原始与目标 SHA-256 相同，已收到第 7 份回执 |

核对依据见 `verified.json`。Windows 归档单元测试还验证了损坏包不回执、不安全路径拒收、重复投递幂等、同名不同内容不覆盖和错误回执拒绝。运行了 `go test -trimpath -v .` 以及 Windows x64、Linux ARM64 的 `go vet .`。

## 验证边界

使用两个独立的本机 Windows 接收配置，先后与 Linux x86_64 和模拟的 ARM64 发送端配对。未接入实际 RK3588、现场存储或公网。未测试 relay 方式、企业防火墙可达性、断电损坏、长时间运行和磁盘耗尽。无系统服务、计划任务或自动清理生产目录的操作。

## 构建与校验

项目外独立工具。源码在 source，使用 Go 1.27.5 标准库，CGO_ENABLED=0。分别在 source 目录按目标设置 GOOS 与 GOARCH 后运行 `go build -trimpath -ldflags "-s -w" -o <程序名> .`。Windows 使用 windows/amd64 和 receive.exe，RK3588 使用 linux/arm64 和 send。每个平台 vendor 目录中的 Syncthing 取自对应架构的官方原版，未修改其程序。三个官方下载包均比对 GitHub Release 元数据与官方 SHA-256 清单，程序启动时也会核对内置 Syncthing 可执行文件摘要。

在解压后的 MonitorPilot 目录运行 `Get-FileHash -Algorithm SHA256 .\Windows-x64.zip` 和 `Get-FileHash -Algorithm SHA256 .\RK3588-arm64.tar.gz`，比对同目录的 SHA256SUMS.txt。
