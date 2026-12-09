# feikong-ssh

`fkssh` 是纯 Go 的 SSH 客户端和 MCP server。CLI、终端界面和 MCP 共用主机配置、跳板、指纹校验、策略与审计。

## 一键安装

安装脚本从 GitHub Releases 下载最新稳定版，支持 Linux、macOS 和 Windows 的 amd64 与 arm64。首次使用需要仓库已发布稳定版。

**Linux / macOS**

```sh
curl -fsSL https://raw.githubusercontent.com/wsshow/feikong-ssh/main/install.sh | sh
```

**Windows PowerShell**

```powershell
& ([scriptblock]::Create((Invoke-RestMethod 'https://raw.githubusercontent.com/wsshow/feikong-ssh/main/install.ps1')))
```

默认安装到当前用户主目录的 `.fkccs/bin`，无需管理员权限。脚本校验 SHA-256，显示已安装的版本和路径，并按需给出当前终端的 `PATH` 命令。长期使用时可将安装目录加入用户的 `PATH`。运行 `fkssh hosts` 即可开始使用。

再次运行同一条命令即可升级，并保留 `~/.fkssh/` 中的配置和凭据。要安装指定版本或更换目录，在安装前设置环境变量 `FKSSH_VERSION`（例如 `v1.2.3`）或 `FKSSH_INSTALL_DIR`（绝对路径）。

## 构建

需要 Go 1.26.11 或以上版本。发布产物位于 `dist/`。

```sh
make build
make dev
make test
make release VERSION=0.1.0
```

`make build` 生成当前平台的发布版，`make dev` 保留调试符号。 `make release` 生成 Linux、macOS 和 Windows 的 amd64 与 arm64 单二进制。Windows 产物使用 `.exe` 扩展名。Windows 上也可以在 PowerShell 中直接构建。

```powershell
$env:CGO_ENABLED = "0"
go build -trimpath -buildvcs=false -ldflags "-s -w -X main.version=dev" -o dist/fkssh.exe ./cmd/fkssh
```

维护者推送形如 `v1.2.3` 的标签后，GitHub Actions 会运行测试，构建六个平台产物，并将它们和 `SHA256SUMS` 一起发布到 GitHub Releases。`v1.2.3-rc.1` 等预发布标签会标记为 Pre-release，可通过 `FKSSH_VERSION` 显式安装。

## 配置和认证

运行 `fkssh hosts` 会按需创建带注释的 `~/.fkssh/config.toml`。使用 `--config` 或 `FKSSH_CONFIG` 时，请提供现有文件。fkssh 可以只读合并 OpenSSH 的 `Host`、`HostName`、`User`、`Port`、`IdentityFile`、`Include` 和 `ProxyJump`。TOML 中明确填写的字段优先。

```toml
[hosts.prod]
hostname = "prod.example.com"
user = "deploy"
identity_file = "~/.ssh/id_ed25519"
jump = ["bastion"]
remote_path_prefixes = ["/home/deploy", "/srv/app"]

[hosts.bastion]
hostname = "bastion.example.com"
user = "jump"
identity_file = "~/.ssh/id_ed25519"
```

交互登录支持主机别名，也支持临时指定 `用户@主机[:端口]`。省略端口时使用匹配的配置或默认端口 22。直连成功后，输入别名并按 Enter 即可将主机保存到当前 fkssh 配置。下次打开 TUI 就能选中该别名连接。直接按 Enter 会跳过保存并进入远端终端。其他 CLI 子命令和 MCP 工具通过配置中的别名选择主机。fkssh 从自己的 `known_hosts` 和 OpenSSH 的 `known_hosts` 校验每一跳。首次连接时，可在终端或 TUI 核对并确认未知指纹。认证优先使用配置的密钥和 ssh-agent。CLI 和 TUI 可以在终端请求密码或私钥口令。

在 TUI 选中主机并按 Enter，或使用 `fkssh ssh <别名>` 通过密码登录后，在保存密码提示处输入 `y`，同一本地用户的 MCP 和 CLI 即可复用该密码。按 Enter 跳过保存。密码绑定到用户名、主机地址、端口及已验证的 SSH 主机指纹。修改远端密码后，可再次通过 CLI 登录并保存新密码。

密码凭据保存在 `~/.fkssh/credentials/`。Windows 使用当前用户的 DPAPI 加密；macOS 和 Linux 使用 AES-256-GCM，密钥也保存在该私有目录中，能读取整个目录的人可以解密密码。删除该目录即可清除全部已保存密码。

一旦设置远端路径前缀，SFTP 读写都受此前缀限制。空前缀只允许读取。全局或主机只读模式禁止文件写入、删除、重命名和远程转发。远程删除、远程转发和非 loopback 监听需要分别在 `[policy]` 中启用。下载会保护 OpenSSH 文件、配置的私钥和 fkssh 状态文件。命令过滤检查远端命令的词和命令位置。远端账户权限仍决定远端 shell 和命令实际能访问的资源。

审计写入 `~/.fkssh/logs/audit.log`，后台任务输出和元数据写入 `~/.fkssh/jobs/`。卸载时删除二进制和 `~/.fkssh/` 即可。

## SSH、文件和转发

```sh
fkssh hosts
fkssh prod
fkssh ssh prod
fkssh ssh nist@192.168.11.133
fkssh ssh nist@192.168.11.133:2222
fkssh exec prod -- uname -a
fkssh exec prod -- 'printf "one\\ntwo\\n" | wc -l'
fkssh ls prod:/srv/app
fkssh cp ./app.conf prod:/srv/app/app.conf
fkssh cp -r prod:/srv/app/logs ./logs
fkssh forward local prod 8081 127.0.0.1:8080
fkssh forward remote prod 9000 127.0.0.1:9000
fkssh forward dynamic prod 1080
fkssh forward list
fkssh tui
```

`exec` 单个命令参数按 shell 命令串传递，多个参数逐个引用。远端退出码会成为 CLI 退出码。转发监听可用 `host:port` 或单独的端口，单独端口绑定到 `127.0.0.1`。转发随所在进程存活。

### TUI 主机管理

运行 `fkssh tui`。用 `h`、`j`、`f` 切换主机、任务和转发，按 `?` 查看当前页面的快捷键。

| 主机页按键 | 操作 |
| --- | --- |
| `a` | 新增主机，填写别名、`用户@主机[:端口]` 和可选的私钥路径 |
| `b` | 批量新增主机，或为已有别名离线录入 SSH 密码 |
| `e` | 编辑选中主机的连接地址、用户、端口和私钥 |
| `D` 或 Delete | 删除选中主机的 fkssh 配置，按 `y` 确认，按 Esc 取消 |
| `/` | 按别名、用户或地址筛选，Enter 应用，筛选框内按 Esc 清空 |
| ↑ / ↓、Enter | 选择主机并连接 |
| `d` | 查看来源、跳板和路径限制 |

批量录入时，主机地址和密码分开输入，保存时无需连接服务器。格式和首次连接的指纹校验见[批量录入说明](docs/tui-batch.md)。

表单中用 Tab / Shift+Tab 切换字段，按 Ctrl+S 或在最后一项按 Enter 保存，Esc 取消。保存立即写入当前使用的 TOML 文件（默认为 `~/.fkssh/config.toml`，也支持 `--config` 和 `FKSSH_CONFIG`），之后可用 `fkssh ssh 别名` 连接。编辑 OpenSSH 导入的主机会在 fkssh 配置中创建覆盖项，删除该覆盖项会恢复导入值。纯 OpenSSH 条目由其源文件管理。

## 后台任务

```sh
fkssh job start prod -- 'sleep 30; printf "done\\n"'
fkssh job list
fkssh job status JOB_ID
fkssh job output JOB_ID --stdout-offset 0 --stderr-offset 0
fkssh job cancel JOB_ID
```

CLI 启动的任务由脱离终端的监督进程持有。MCP 启动的任务由 MCP 进程持有。两者共享任务目录，可互相查询和取消。任务取消请求通过元数据传递。任务持有进程消失后，仍标为 `running` 的任务会在下次查询时更新成 `lost`。

## MCP

在支持 stdio 的 MCP 客户端中配置 `fkssh` 和参数 `["mcp"]`。Streamable HTTP 使用无状态协议传输，连接、会话、后台任务和端口转发由同一个 server 进程持有。

```sh
fkssh mcp
fkssh mcp --http
fkssh mcp --http 127.0.0.1:8080
```

`--http` 使用 `[mcp].http_addr`。设置 `[mcp].token_env` 指定的环境变量后，客户端必须发送 `Authorization: Bearer <token>`。默认变量为 `FKSSH_MCP_TOKEN`。监听非 loopback 地址时必须配置 token。stdio 的诊断输出走 stderr。

| 功能 | 工具 |
| --- | --- |
| 主机和执行 | `ssh_list_hosts`、`ssh_ping`、`ssh_exec` |
| 后台任务 | `ssh_job_start`、`ssh_job_status`、`ssh_job_output`、`ssh_job_cancel`、`ssh_job_list` |
| 文件和目录 | `ssh_list_dir`、`ssh_stat`、`ssh_read_file`、`ssh_write_file`、`ssh_upload`、`ssh_download`、`ssh_mkdir`、`ssh_rename`、`ssh_remove` |
| 交互会话 | `ssh_shell_open`、`ssh_shell_write`、`ssh_shell_read`、`ssh_shell_close` |
| 端口转发 | `ssh_forward_local`、`ssh_forward_remote`、`ssh_forward_dynamic`、`ssh_forward_list`、`ssh_forward_close` |

MCP 文件工具的 `local_path` 是 server 所在机器的路径，受 `policy.local_path_prefixes` 限制。任务和会话输出按字节使用 offset。会话缓冲丢弃旧数据时，返回 `discarded` 和首个可用的 `first_offset`。工具失败通过结构化结果的 `error_code` 返回，远程命令非零退出通过 `exit_code` 返回。

## 测试

`make test` 使用本地 SSH 和内存 SFTP 测试服务。Unix 终端集成测试使用 PTY，Windows 终端集成测试使用 ConPTY。Windows 测试可在 Windows 主机上使用 `go test ./...` 运行。

[MIT 许可证](LICENSE)
