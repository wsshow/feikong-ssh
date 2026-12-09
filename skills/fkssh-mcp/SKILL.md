---
name: fkssh-mcp
description: 通过已连接的 fkssh MCP 服务操作配置好的 SSH 主机。用户要在 fkssh 主机别名上检查状态、运行远程命令或后台任务、通过跳板传文件，或管理交互会话与端口转发时使用。
---

# 使用 fkssh MCP

## 选定目标

从客户端发现已连接的 fkssh 服务及其工具。客户端可能给工具名添加服务前缀，调用时使用实际名称和输入 schema。若当前没有这些工具，说明需要先接入 fkssh MCP。HTTP Bearer token 配在客户端连接设置里，SSH 凭据由服务机管理。

用户给出的主机别名直接作为 `host`。别名不明确时，用 `ssh_list_hosts` 的 `{}` 查询；有多个匹配时让用户选择。跳板链由服务端配置解析，访问经跳板连接的 `prod` 只需传 `{"host":"prod"}`。验证连通性时用 `ssh_ping`，它会执行 SSH 握手并返回已验证的指纹。

## 选择操作并判断结果

| 用户要做什么 | 工具与判断依据 |
| --- | --- |
| 运行一次命令 | `ssh_exec` 接收 `host`、`command`，可传 `cwd` 和形如 `30s` 的 `timeout`。检查 `exit_code`、`stderr` 及两个输出截断标记。 |
| 运行耗时任务 | `ssh_job_start` 返回 `job_id`。用同一 ID 调 `ssh_job_status` 和 `ssh_job_output`；下一次读取沿用返回的 `stdout_offset` 和 `stderr_offset` 字节位置。 |
| 查看远端目录或文件 | 用 `ssh_list_dir`、`ssh_stat` 或 `ssh_read_file`，参数为 `host` 和 `path`。读文件时按返回的 `encoding` 解释内容。 |
| 需要连续的终端状态 | `ssh_shell_open` 返回 `session_id`；用它调用 `ssh_shell_write` 和 `ssh_shell_read`。按返回的 `offset` 续读，`discarded` 表示早先的输出已被丢弃。临时会话用完调用 `ssh_shell_close`。 |
| 建立端口转发 | 按用户指定的方向选择 `ssh_forward_local`、`ssh_forward_remote` 或 `ssh_forward_dynamic`。本地与动态转发监听在 MCP 服务机上。记录返回的 `listen` 和 `forward_id`，按用户要求的时长保留，需要结束时调用 `ssh_forward_close`。 |

区分工具错误的 `error_code` 和远程程序的 `exit_code`。启动任务、写文件等操作若因连接中断而结果不明，先用 `ssh_job_list`、`ssh_stat` 等核对已有状态；仍无法判断时报告不确定性，避免重复执行。

## 在服务机与目标机之间传文件

`ssh_upload` 从 MCP 服务机的 `local_path` 读取，写入目标主机的 `remote_path`；`ssh_download` 方向相反。两者都是单文件操作。服务机和 Agent 工作区可能在不同机器上。上传前确定源文件位于服务机允许的收发目录；若文件只在用户电脑上，说明需要先把它放到服务机的哪个目录。下载后告诉用户文件落在哪台机器、哪个路径。

例如，用户要求把 `prod` 上的报告下载到 MCP 服务机时，可调用 `ssh_download`，将路径替换为该任务对应的值：

```json
{"host":"prod","remote_path":"/srv/reports/summary.csv","local_path":"~/.fkssh/files/summary.csv"}
```

`local_path` 受 `policy.local_path_prefixes` 限制，默认目录为 `~/.fkssh/files/`。远端写入需要该主机配置 `remote_path_prefixes`，远端账号也须有写权限。遇到 `path_denied` 或 `readonly` 时，按返回信息说明涉及哪一端、哪个限制，保持原有策略。

## 认证问题

HTTP 401 时核对 MCP 客户端的 Bearer token 设置。SSH 的 `auth_failed` 则涉及服务机上对应主机或跳板的账号、私钥、ssh-agent 或已保存的密码。`host_key_unknown` 或 `host_key_mismatch` 需要用户通过可信渠道核对相应主机的指纹。首次信任和密码输入可由用户在服务机执行 `fkssh ssh <目标别名>` 时完成。向用户报告别名和错误原因，凭据留在本机输入。
