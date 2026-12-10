<h1 align="center"><code>fkssh</code></h1>

<p align="center"><strong>一份 SSH 配置，终端直连、跳板登录和 AI Agent 运维都能用。</strong></p>

<p align="center">
  <a href="https://github.com/wsshow/feikong-ssh/releases/latest"><img alt="最新稳定版" src="https://img.shields.io/github/v/release/wsshow/feikong-ssh?label=release&amp;color=orange"></a>
  <a href="go.mod"><img alt="构建所需 Go 版本" src="https://img.shields.io/github/go-mod/go-version/wsshow/feikong-ssh?label=Go&amp;prefix=v&amp;color=blue"></a>
  <a href="LICENSE"><img alt="开源许可证" src="https://img.shields.io/github/license/wsshow/feikong-ssh?label=license&amp;color=green"></a>
</p>

<p align="center">
  <a href="#一键安装">一键安装</a> ·
  <a href="#让-agent-安装和配置">让 Agent 安装和配置</a> ·
  <a href="#首次连接">首次连接</a> ·
  <a href="#使用指南">使用指南</a>
</p>

**feikong-ssh** 是内置 MCP 服务的跨平台 SSH 客户端。假设你平时通过跳板登录 `prod`，现在可以用 `fkssh prod` 登录，也可以让接入 MCP 的 Agent「查一下 prod 的磁盘用量」。两种方式沿用同一套跳板和认证配置，SSH 私钥和密码由运行 fkssh 的机器管理。

- **沿用已有主机，也能批量添加。** fkssh 读取 `~/.ssh/config` 中的别名和 `ProxyJump`。用 `fkssh hosts add` 可以离线录入主机和认证，供 Agent 直接连接。多台主机可以从清单导入，也可以粘贴到终端界面。[主机管理指南](docs/cli.md#离线添加主机供-agent-使用)
- **终端发起任务，Agent 接着查结果。** 用 `fkssh job start` 启动耗时命令后，可以关掉终端。同一本机用户下的 MCP 客户端可以按任务 ID 查询状态、读取输出或取消任务。[后台任务指南](docs/cli.md#后台任务)
- **传文件时限定目录，事后有记录可查。** 可以为每台主机指定 SFTP 允许访问的目录，为 MCP 服务指定本地收发目录。排查传输失败时，本地审计日志会记录目标主机、路径和操作结果。[访问策略和审计](docs/configuration.md#访问策略和审计)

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
4. 验证：用 fkssh hosts 查看别名。已接入 MCP 就用 ssh_ping 检查连通性，否则用 fkssh hosts check <别名> 验证无交互认证。

凭据由我在本机输入，首次连接由我核对主机指纹。最后告诉我结果和下次的使用方式。
```

技能安装步骤和验证示例见 [Agent 技能与 MCP 配合使用](docs/mcp.md#配合-agent-技能使用)。

## 首次连接

把下面的用户名和地址换成自己的服务器。

```sh
fkssh ssh deploy@prod.example.com
```

首次连接时，核对服务器指纹并确认。登录成功后，可以按提示输入别名（例如 `prod`）。下次运行 `fkssh prod` 即可重连，也可以运行 `fkssh tui` 在主机列表中选择。TUI 可以同时连接多台主机。用 Ctrl+] 返回工作区，按 `w` 切换或并排查看已打开的 SSH 会话。已有 OpenSSH 配置时，可先用 `fkssh hosts` 查看可用别名。

## 使用指南

- [主机配置与认证](docs/configuration.md) · 通过跳板连接 prod、配置认证和 MCP 文件传输的完整示例
- [命令行与终端界面](docs/cli.md) · 文件传输、端口转发、后台任务和 TUI 快捷键
- [MCP 接入与工具](docs/mcp.md) · 连接 MCP 客户端、配置 HTTP 服务和查看日志
