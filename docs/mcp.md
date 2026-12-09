# 通过 MCP 访问 SSH 主机

在支持 stdio 的 MCP 客户端中配置 `fkssh` 和参数 `["mcp"]`。Streamable HTTP 使用无状态协议传输，连接、会话、后台任务和端口转发由同一个 server 进程持有。

```sh
fkssh mcp
fkssh mcp --http
fkssh mcp --http 127.0.0.1:8080
```

单独传入 `--http` 时使用配置文件中的 `[mcp].http_addr`。同机客户端可连接 `http://127.0.0.1:8080/`（默认地址）。如需在受信任的局域网中提供服务，可在命令行指定监听地址。下面的 `192.0.2.10` 是文档示例地址，使用前请替换为服务机实际的网卡地址：

```sh
fkssh mcp --http 192.0.2.10:8080
```

首次监听非回环地址时，如果环境变量和 `[mcp].token` 都为空，fkssh 会生成 token 并写入当前配置文件（默认 `~/.fkssh/config.toml`）。在启动终端复制 `MCP HTTP Bearer token:` 后的值，填入客户端的 Bearer Token 字段。传输方式选 Streamable HTTP，地址填 `http://192.0.2.10:8080/`。服务重启后继续使用同一个 token。stderr 重定向到文件或管道时，启动提示只显示配置文件路径。

若已设置 `[mcp].token_env` 指定的环境变量（默认 `FKSSH_MCP_TOKEN`），服务优先使用其值。使用自定义请求头的客户端应发送 `Authorization: Bearer <token>`。回环监听在环境变量和配置 token 都为空时免认证。stdio 的诊断输出走 stderr。

带跳板机的可用配置和首次连接步骤见[完整配置示例](configuration.md#通过跳板连接-prod-并用-mcp-传文件)。

## 工具参考

| 功能 | 工具 |
| --- | --- |
| 主机和执行 | `ssh_list_hosts`、`ssh_ping`、`ssh_exec` |
| 后台任务 | `ssh_job_start`、`ssh_job_status`、`ssh_job_output`、`ssh_job_cancel`、`ssh_job_list` |
| 文件和目录 | `ssh_list_dir`、`ssh_stat`、`ssh_read_file`、`ssh_write_file`、`ssh_upload`、`ssh_download`、`ssh_mkdir`、`ssh_rename`、`ssh_remove` |
| 交互会话 | `ssh_shell_open`、`ssh_shell_write`、`ssh_shell_read`、`ssh_shell_close` |
| 端口转发 | `ssh_forward_local`、`ssh_forward_remote`、`ssh_forward_dynamic`、`ssh_forward_list`、`ssh_forward_close` |

MCP 文件工具的 `local_path` 是 server 所在机器的路径，受 `policy.local_path_prefixes` 限制。任务和会话输出按字节使用 offset。会话缓冲丢弃旧数据时，返回 `discarded` 和首个可用的 `first_offset`。工具失败通过结构化结果的 `error_code` 返回，远程命令非零退出通过 `exit_code` 返回。

文件传输的本地目录和请求日志分别见 [MCP 文件传输目录](mcp-files.md)和 [MCP 请求日志](mcp-logging.md)。
