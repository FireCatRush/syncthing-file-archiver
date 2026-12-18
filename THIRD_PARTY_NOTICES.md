# 自研与第三方组件

Syncthing File Archiver 是独立项目，与 Syncthing 官方没有从属关系。

| 组件 | 用途 | 许可与分发 |
| --- | --- | --- |
| 本项目 Go 源码、本机中文页面、部署脚本和项目文档 | 配对引导、调用官方 REST API、归档、回执与清理 | 项目贡献者，MIT，见 `LICENSE` |
| [Syncthing v2.2.0](https://github.com/syncthing/syncthing/releases/tag/v2.2.0) | 独立运行的上游应用，负责发现、连接、同步与官方管理页 | Mozilla Public License 2.0，按原样分发二进制 |
| [Go](https://go.dev/) 标准库和运行时 | 编入自研程序 | Go Authors，BSD 类许可 |

## 获取 Syncthing 对应源码

[下载官方 v2.2.0 源码包](https://github.com/syncthing/syncthing/releases/download/v2.2.0/syncthing-source-v2.2.0.tar.gz)。SHA-256 为 `52c5d17cb293e491485f284f4148cb9d0379c68c087179d350ee7bbb993b5540`。源码包、各平台官方压缩包及程序的摘要均列于 `syncthing.json`。本项目不修改或链接 Syncthing 的源码，以独立进程与本机 REST API 集成。

源码仓库中，上游清单在 `internal/upstream/syncthing.json`，许可证在 `third_party/syncthing-dist/LICENSE.txt` 与 `third_party/go/LICENSE.txt`。运行包中，原版程序、许可证、作者名单、上游说明和签名位于 `vendor/`，Go 许可与锁定清单位于 `licenses/`。上游说明适用于 Syncthing 独立运行，日常部署请使用本包根目录的 `README.md`。

MIT 仅覆盖自研内容。第三方代码、商标和原始文件各自保留其权利与声明。
