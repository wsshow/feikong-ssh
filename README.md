<h1 align="center"><code>fkssh</code></h1>

<p align="center"><strong>在命令行、终端界面和 MCP 客户端中使用同一份 SSH 主机配置。</strong></p>

<p align="center">
  <a href="#一键安装">一键安装</a> ·
  <a href="#首次连接">首次连接</a> ·
  <a href="#使用指南">使用指南</a> ·
  <a href="https://github.com/wsshow/feikong-ssh/releases">版本下载</a> ·
  <a href="LICENSE">MIT 许可</a>
</p>

**feikong-ssh** 是跨平台 SSH 客户端，命令名为 `fkssh`。你可以沿用 OpenSSH 主机别名，在终端中选择服务器、执行命令和传输文件，也可以让 MCP 客户端使用相同的跳板、认证和访问策略。

## 一键安装

以下命令安装最新稳定版，支持 Linux、macOS 和 Windows 的 amd64、arm64 架构。也可以从[版本下载](https://github.com/wsshow/feikong-ssh/releases/latest)获取对应平台的 ZIP 压缩包。

**Linux / macOS**

```sh
curl -fsSL https://raw.githubusercontent.com/wsshow/feikong-ssh/main/install.sh | sh
```

**Windows（PowerShell 或命令提示符）**

```powershell
powershell -NoProfile -Command "irm 'https://raw.githubusercontent.com/wsshow/feikong-ssh/main/install.ps1' -ErrorAction Stop | iex"
```

默认安装到用户主目录的 `.fkccs/bin`。按提示设置 `PATH` 后，运行 `fkssh version` 验证安装。再次运行安装命令即可升级。详见[安装选项](docs/installation.md#安装选项)和[终端代理](docs/installation.md#使用终端代理安装)。

## 首次连接

把下面的用户名和地址换成自己的服务器。

```sh
fkssh ssh deploy@prod.example.com
```

首次连接时，核对服务器指纹并确认。登录成功后，可以按提示输入别名（例如 `prod`）。下次运行 `fkssh prod` 即可重连，也可以运行 `fkssh tui` 在主机列表中选择。已有 OpenSSH 配置时，可先用 `fkssh hosts` 查看可用别名。

## 使用指南

- [主机配置与认证](docs/configuration.md) · OpenSSH 配置、跳板、密钥和密码
- [命令行与终端界面](docs/cli.md) · 文件传输、端口转发、后台任务和 TUI 快捷键
- [MCP 接入与工具](docs/mcp.md) · 连接 MCP 客户端、配置 HTTP 服务和查看日志
