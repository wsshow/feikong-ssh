# 通过 MCP 访问 SSH 主机

在支持 stdio 的 MCP 客户端中配置 `fkssh` 和参数 `["mcp"]`。Streamable HTTP 使用无状态协议传输，连接、会话、后台任务和端口转发由同一个 server 进程持有。

```sh
fkssh mcp
fkssh mcp --http
fkssh mcp --http 127.0.0.1:8080
```

`--http` 使用 `[mcp].http_addr`。设置 `[mcp].token_env` 指定的环境变量后，客户端必须发送 `Authorization: Bearer <token>`。默认变量为 `FKSSH_MCP_TOKEN`。监听非 loopback 地址时必须配置 token。stdio 的诊断输出走 stderr。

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
