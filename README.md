<h1 align="center"><code>fkssh</code></h1>

<p align="center"><strong>在命令行、终端界面和 MCP 客户端中使用同一份 SSH 主机配置。</strong></p>

<p align="center">
  <a href="#一键安装">一键安装</a> ·
  <a href="#让-agent-安装和配置">让 Agent 安装和配置</a> ·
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

## 让 Agent 安装和配置

把下面这段复制给能操作本机终端的 Agent。如果已有 SSH 主机别名，可以一并告诉它。

```text
请帮我安装并配置 fkssh（https://github.com/wsshow/feikong-ssh）。

1. 安装：按 README 检查本机安装情况，按需安装，用 fkssh version 验证。
2. 配置：复用现有 SSH 别名和跳板。缺少连接信息时问我，需要传文件时确认两端目录。
3. 接入 MCP 时：按 docs/mcp.md 连接服务，并为当前 Agent 安装仓库里的 skills/fkssh-mcp 技能。
4. 验证：用 fkssh hosts 查看别名。已接入 MCP 就用 ssh_ping 检查连通性，否则做一次只读 SSH 检查。

凭据由我在本机输入，首次连接由我核对主机指纹。最后告诉我结果和下次的使用方式。
```

技能安装步骤和验证示例见 [Agent 技能与 MCP 配合使用](docs/mcp.md#配合-agent-技能使用)。

## 首次连接

把下面的用户名和地址换成自己的服务器。

```sh
fkssh ssh deploy@prod.example.com
```

首次连接时，核对服务器指纹并确认。登录成功后，可以按提示输入别名（例如 `prod`）。下次运行 `fkssh prod` 即可重连，也可以运行 `fkssh tui` 在主机列表中选择。已有 OpenSSH 配置时，可先用 `fkssh hosts` 查看可用别名。

## 使用指南

- [主机配置与认证](docs/configuration.md) · 通过跳板连接 prod、配置认证和 MCP 文件传输的完整示例
- [命令行与终端界面](docs/cli.md) · 文件传输、端口转发、后台任务和 TUI 快捷键
- [MCP 接入与工具](docs/mcp.md) · 连接 MCP 客户端、配置 HTTP 服务和查看日志
