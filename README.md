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

把下面这段复制给能操作本机终端的 Agent。已有 OpenSSH 别名时，只需告诉它要连接的别名。

```text
请帮我在当前机器安装并配置 fkssh。项目仓库是 https://github.com/wsshow/feikong-ssh 。
先识别系统和架构，检查现有安装，按项目 README 的安装说明操作，用 fkssh version 验证。
参考 docs/configuration.md，优先复用我的 OpenSSH 别名和现有 fkssh 配置。缺少信息时，
请问我要连接哪台主机、是否经过跳板，以及使用私钥、ssh-agent 还是密码。
如果我要接入 MCP，请确认客户端在本机还是另一台机器。如果还要传文件，请确认
MCP 服务机上的收发目录和目标机上的授权目录，只把我选的目录写进配置。
合并相关配置并保留其他主机和策略。密码、私钥口令和 Bearer token 由我在本机输入；
聊天中只使用主机别名、配置项名称和脱敏结果。首次 SSH 指纹由我核对确认。
最后用 fkssh hosts 和一次只读连接验证；若配置了 MCP，再从客户端验证工具连接。
告诉我验证结果，以及下次如何启动和使用。
```

### 为 Agent 安装 fkssh MCP 技能

仓库提供 [fkssh-mcp 技能](skills/fkssh-mcp/SKILL.md)。将整个 `skills/fkssh-mcp/` 目录复制到客户端的技能目录，保留 `fkssh-mcp/SKILL.md` 这一层。例如，使用 Codex 的默认用户技能目录时，从本仓库根目录执行：

```sh
mkdir -p ~/.codex/skills
cp -R skills/fkssh-mcp ~/.codex/skills/
```

让客户端加载新技能，并按 [MCP 接入说明](docs/mcp.md)连接 fkssh 服务。在 Codex 中可以这样验证，先把 `prod` 换成已配置的主机别名：

```text
使用 $fkssh-mcp，通过已连接的 fkssh MCP 检查 prod 的 SSH 连通性，告诉我结果。
```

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
