# 主机配置与认证

## 通过跳板连接 prod 并用 MCP 传文件

假设 MCP 服务机可以访问跳板机 `bastion`，跳板机可以访问内网目标机 `prod`。SSH 连接由运行 fkssh 的机器发起，两把私钥都放在这台机器上。以下域名、账号和路径均为示例。

### 1. 填写配置

在将要运行 fkssh 的用户账号下执行 `fkssh hosts`，首次运行会创建 `~/.fkssh/config.toml`。下面是一份完整的示例配置，其余设置使用默认值。已有配置时，把字段合并到对应的表中，每个表头只保留一份。也可以用 `fkssh --config <配置文件路径> hosts` 或环境变量 `FKSSH_CONFIG` 指定已有文件。

```toml
[hosts.bastion]
hostname = "bastion.example.com"      # 从 MCP 服务机能访问的跳板机
port = 22
user = "ops"
identity_file = "~/.ssh/bastion_key"

[hosts.prod]
hostname = "prod.internal.example"    # 从跳板机能访问的目标机
port = 22
user = "deploy"
identity_file = "~/.ssh/prod_key"
jump = ["bastion"]
remote_path_prefixes = ["/home/deploy/uploads"]

[policy]
local_path_prefixes = ["~/.fkssh/files"]

[mcp]
http_addr = "127.0.0.1:8080"         # 同机客户端可以直接使用
token_env = "FKSSH_MCP_TOKEN"
token = ""
```

- 直连时省略 `jump`；多跳按连接顺序填写，例如 `jump = ["entry", "bastion"]`，并配置对应别名。默认也会读取 `~/.ssh/config` 中的 `Host`、`HostName`、`User`、`Port`、`IdentityFile`、`Include` 和 `ProxyJump`，fkssh 配置中明确填写的字段优先。
- 将两台主机的地址、端口、用户名和私钥路径替换成实际值。使用 ssh-agent 或密码的那一跳可省略 `identity_file`。首次交互登录可以逐跳确认指纹、输入密码，并在成功后选择保存密码供 MCP 复用。
- `local_path_prefixes` 指定 MCP 服务机上的收发目录；`remote_path_prefixes` 指定目标机上的 SFTP 目录。设置远端前缀后，列目录、下载和上传都限于这些目录。上传还要求 `deploy` 对目录有写权限，且全局和主机的 `readonly` 均为 `false`（默认）。跳板机需允许转发到目标 SSH 端口，目标 SSH 服务需启用 SFTP 子系统。

### 2. 验证 SSH 和远端目录

以运行 MCP 的同一用户执行 `fkssh hosts`，应看到 `prod` 的跳板为 `bastion`。执行 `fkssh ssh prod`，核对每一跳的指纹并登录。在 **prod 的 SSH 会话**里准备目录，再退出：

```sh
mkdir -p /home/deploy/uploads
exit
```

回到服务机执行 `fkssh ls prod:/home/deploy/uploads`。目录为空时，命令成功退出即可。

### 3. 接入 MCP 并验证文件传输

在服务机执行 `fkssh mcp --http`，同机客户端选择 **Streamable HTTP**，连接 `http://127.0.0.1:8080/`。若客户端在另一台机器上，将 `http_addr` 改成服务机实际的局域网地址和端口，再启动服务；客户端 URL 使用同一地址。非回环监听首次可自动生成并保存 token，认证优先级见 [MCP 接入说明](mcp.md)。

在客户端调用 `ssh_ping`，参数填 `{"host":"prod"}`。成功后，按[上传和下载示例](mcp-files.md#验证上传和下载)用同一个测试文件完成往返。编辑配置后重启 MCP 服务，使新配置生效。

## 登录与主机指纹

交互登录支持主机别名，也支持临时指定 `用户@主机[:端口]`。省略端口时使用匹配的配置或默认端口 22。直连成功后，输入别名并按 Enter 即可将主机保存到当前 fkssh 配置。下次打开 TUI 就能选中该别名连接。直接按 Enter 会跳过保存并进入远端终端。其他 CLI 子命令和 MCP 工具通过配置中的别名选择主机。fkssh 从自己的 `known_hosts` 和 OpenSSH 的 `known_hosts` 校验每一跳。首次连接时，可在终端或 TUI 核对并确认未知指纹。认证优先使用配置的密钥和 ssh-agent。CLI 和 TUI 可以在终端请求密码或私钥口令。

## 密码凭据

要提前为 Agent 准备凭据，可以用 `fkssh hosts add <别名> <用户@地址> --ask-password` 离线添加，或用 `fkssh hosts password set <别名>` 给已有主机设置密码。首次无人值守连接还需已核对的主机指纹或现有信任记录。[离线录入与验证](cli.md#离线添加主机供-agent-使用)

在 TUI 选中主机并按 Enter，或使用 `fkssh ssh <别名>` 通过密码登录后，在保存密码提示处输入 `y`，同一本地用户的 MCP 和 CLI 即可复用该密码。按 Enter 跳过保存。密码绑定到用户名、主机地址、端口及已验证的 SSH 主机指纹。修改远端密码后，可再次通过 CLI 登录并保存新密码。

密码凭据保存在 `~/.fkssh/credentials/`。Windows 使用当前用户的 DPAPI 加密；macOS 和 Linux 使用 AES-256-GCM，密钥也保存在该私有目录中，能读取整个目录的人可以解密密码。删除该目录即可清除全部已保存密码。

## 访问策略和审计

一旦设置远端路径前缀，SFTP 读写都受此前缀限制。空前缀只允许读取。全局或主机只读模式禁止文件写入、删除、重命名和远程转发。SFTP 删除、SSH 远程端口转发，以及 SSH 转发的非回环监听分别受 `[policy]` 对应开关控制。下载会保护 OpenSSH 文件、配置的私钥和 fkssh 状态文件。命令过滤检查远端命令的词和命令位置。远端账户权限仍决定远端 shell 和命令实际能访问的资源。

审计写入 `~/.fkssh/logs/audit.log`，后台任务输出和元数据写入 `~/.fkssh/jobs/`。清除本地状态前请先备份仍需保留的主机配置和凭据。
