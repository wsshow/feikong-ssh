# 安装选项、构建与发布

## 安装选项

[一键安装](../README.md#一键安装)默认将最新稳定版安装到当前用户主目录的 `.fkccs/bin`。脚本会校验 SHA-256 和程序版本。要安装指定版本或更换目录，在安装前设置环境变量 `FKSSH_VERSION`（例如 `v1.2.3`）或 `FKSSH_INSTALL_DIR`（绝对路径）。

Linux 和 macOS 的一键安装需要 `unzip`。手动安装时，下载匹配系统和架构的 `fkssh-<系统>-<架构>.zip`，用同一 Release 的 `SHA256SUMS` 校验 ZIP，再将包内的 `fkssh`（Windows 为 `fkssh.exe`）解压到安装目录。macOS 对应的系统名为 `darwin`。

卸载时删除安装目录中的 `fkssh`（Windows 为 `fkssh.exe`）。如果还要清除配置、凭据、日志和任务记录，可在备份后删除 `~/.fkssh/`。

## 使用终端代理安装

Linux 和 macOS 使用 curl。先在当前终端设置 `https_proxy`（例如 `export https_proxy=http://127.0.0.1:7890`），再运行 README 中的安装命令。下载脚本和 ZIP 都会使用该代理。curl 也支持 `ALL_PROXY` 和 `NO_PROXY`。

Windows PowerShell 5.1 中可以显式指定引导脚本的代理。将示例地址换成本机代理，然后在 PowerShell 中执行：

```powershell
$env:HTTPS_PROXY = 'http://127.0.0.1:7890'
Invoke-RestMethod 'https://raw.githubusercontent.com/wsshow/feikong-ssh/main/install.ps1' -Proxy $env:HTTPS_PROXY -ErrorAction Stop | Invoke-Expression
```

下载 ZIP 和校验清单时，两端也支持只设置 `HTTP_PROXY` 的终端。Windows 配置了终端代理时优先使用 `curl.exe`，支持 `ALL_PROXY` 和 `NO_PROXY`。使用系统代理时由 `Invoke-WebRequest` 下载；缺少 `curl.exe` 的环境也可以通过 `HTTPS_PROXY` 指定 HTTP 代理。

## 从源码构建

需要 Go 1.26.11 或以上版本。发布产物位于 `dist/`。

```sh
make build
make dev
make test
make release VERSION=0.1.0
```

`make build` 生成当前平台的发布版，`make dev` 保留调试符号。`make release` 交叉编译六个平台的二进制，并使用 Python 3 将六个 ZIP 和校验清单写入 `dist/release/`。Windows 上也可以在 PowerShell 中直接构建。

```powershell
$env:CGO_ENABLED = "0"
go build -trimpath -buildvcs=false -ldflags "-s -w -X main.version=dev" -o dist/fkssh.exe ./cmd/fkssh
```

在仓库根目录执行上述命令。当前平台构建完成后，可运行 `./dist/fkssh version`（Windows 为 `.\dist\fkssh.exe version`）检查版本。

## 测试

`make test` 使用本地 SSH 和内存 SFTP 测试服务。Unix 终端集成测试使用 PTY，Windows 终端集成测试使用 ConPTY。Windows 测试可在 Windows 主机上使用 `go test ./...` 运行。

## 发布到 GitHub Releases

维护者推送形如 `v1.2.3` 的标签后，GitHub Actions 会运行测试，构建并校验六个 ZIP，解压验证 Linux amd64 程序版本，再将 ZIP 和 `SHA256SUMS` 发布到 GitHub Releases。`v1.2.3-rc.1` 等预发布标签会标记为 Pre-release，可通过 `FKSSH_VERSION` 显式安装。
