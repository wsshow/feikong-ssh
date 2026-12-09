# 主机配置与认证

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

## 登录与主机指纹

交互登录支持主机别名，也支持临时指定 `用户@主机[:端口]`。省略端口时使用匹配的配置或默认端口 22。直连成功后，输入别名并按 Enter 即可将主机保存到当前 fkssh 配置。下次打开 TUI 就能选中该别名连接。直接按 Enter 会跳过保存并进入远端终端。其他 CLI 子命令和 MCP 工具通过配置中的别名选择主机。fkssh 从自己的 `known_hosts` 和 OpenSSH 的 `known_hosts` 校验每一跳。首次连接时，可在终端或 TUI 核对并确认未知指纹。认证优先使用配置的密钥和 ssh-agent。CLI 和 TUI 可以在终端请求密码或私钥口令。

## 密码凭据

在 TUI 选中主机并按 Enter，或使用 `fkssh ssh <别名>` 通过密码登录后，在保存密码提示处输入 `y`，同一本地用户的 MCP 和 CLI 即可复用该密码。按 Enter 跳过保存。密码绑定到用户名、主机地址、端口及已验证的 SSH 主机指纹。修改远端密码后，可再次通过 CLI 登录并保存新密码。

密码凭据保存在 `~/.fkssh/credentials/`。Windows 使用当前用户的 DPAPI 加密；macOS 和 Linux 使用 AES-256-GCM，密钥也保存在该私有目录中，能读取整个目录的人可以解密密码。删除该目录即可清除全部已保存密码。

## 访问策略和审计

一旦设置远端路径前缀，SFTP 读写都受此前缀限制。空前缀只允许读取。全局或主机只读模式禁止文件写入、删除、重命名和远程转发。远程删除、远程转发和非 loopback 监听需要分别在 `[policy]` 中启用。下载会保护 OpenSSH 文件、配置的私钥和 fkssh 状态文件。命令过滤检查远端命令的词和命令位置。远端账户权限仍决定远端 shell 和命令实际能访问的资源。

审计写入 `~/.fkssh/logs/audit.log`，后台任务输出和元数据写入 `~/.fkssh/jobs/`。清除本地状态前请先备份仍需保留的主机配置和凭据。
