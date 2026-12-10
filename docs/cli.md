# 命令行与终端界面

以下示例使用已保存的主机别名 `prod`。主机、跳板和路径权限见[主机配置与认证](configuration.md)。

## 离线添加主机供 Agent 使用

在运行 fkssh MCP 的机器上，以同一本地用户和配置文件录入主机。下面的命令会提示输入 SSH 密码，输入时隐藏字符。将 `$HOST_FINGERPRINT` 替换为通过可信渠道核对的完整 `SHA256:…` 指纹。如果这台服务器已有可信的 `known_hosts` 记录，可以省略 `--fingerprint`。

```sh
fkssh hosts add prod deploy@prod.example.com:2222 --ask-password --fingerprint "$HOST_FINGERPRINT"
fkssh hosts check prod
```

`add` 只写本机配置和加密凭据，服务器离线时也能保存。使用私钥时改用 `-i ~/.ssh/prod_key`；使用 ssh-agent 时可以省略密码和私钥选项。`--jump bastion` 指定跳板，多跳按连接顺序填写，例如 `--jump entry,bastion`。

`check` 按 MCP 的方式逐跳校验主机密钥并完成 SSH 认证，不弹出提示或打开远程 shell。成功退出码为 0，失败返回非零；`--json` 在连接失败时也会输出 `connected`、`error_code` 和错误信息。全新服务器缺少信任记录时会返回 `host_key_unknown`，可以用 `hosts edit prod --fingerprint "$HOST_FINGERPRINT"` 补录已核对的指纹。**修改配置后重启已运行的 fkssh MCP 服务**，再让 Agent 调用 `ssh_ping` 检查该别名。

### 查看和维护

| 命令 | 用途 |
| --- | --- |
| `fkssh hosts` 或 `fkssh hosts list --json` | 查看已配置的别名 |
| `fkssh hosts show prod --json` | 查看配置来源、生效的地址、私钥路径、跳板、预置指纹、只读状态和远端路径限制 |
| `fkssh hosts edit prod -i ~/.ssh/new_key` | 只修改指定的字段。可选位置参数 `用户@主机[:端口]` 替换连接地址，省略端口时取 22。用 `--jump=` 清空跳板 |
| `fkssh hosts password set prod` | 通过隐藏输入设置或更换 SSH 密码。脚本可以让密码管理器将单行密码通过管道交给 `--password-stdin`，`hosts add` 也支持此选项 |
| `fkssh hosts password remove prod` | 删除当前使用的密码记录，保留主机。交互登录保存的旧式凭据由相同用户、地址、端口和指纹的别名共享。信任记录已丢失时，可传入旧的 `--fingerprint` 来定位该记录 |
| `fkssh hosts remove prod` | 删除 fkssh 配置项。有同名 OpenSSH 条目时恢复其原有设置。需要同时撤销密码时，先执行 `hosts password remove` |

### 批量导入

清单与 TUI 共用格式，每行填写 `别名 用户@地址[:端口] [SHA256:指纹]`。已有主机只填别名，或在别名后附上已核对的指纹。密码与清单分开录入。

```sh
fkssh hosts import hosts.txt --dry-run
fkssh hosts import hosts.txt
fkssh hosts import hosts.txt --ask-password
```

先用 `--dry-run` 预览，然后从后两种方式中选一种执行。默认保留已有认证，`--ask-password` 会在终端逐台提示输入密码，留空即可保留该主机原有的认证方式。脚本也可用 `hosts import -` 从标准输入读取清单。无效地址、指纹或重复别名会使整批失败，并报告行号。

## SSH、文件和转发

```sh
fkssh hosts
fkssh prod
fkssh ssh prod
fkssh ssh deploy@prod.example.com
fkssh ssh deploy@prod.example.com:2222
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

## TUI 主机管理

运行 `fkssh tui`。主机页顶部显示筛选条件和匹配数，底部保留操作栏。用 PgUp / PgDn 翻页，Home / End 跳到首尾。宽屏会在主机列表旁显示选中主机的连接详情，窄屏按 `d` 查看。用 `h`、`w`、`j`、`f` 切换主机、活动会话、任务和转发，按 `?` 查看当前页面的快捷键。

| 主机页按键 | 操作 |
| --- | --- |
| `a` | 新增主机，填写别名、`用户@主机[:端口]` 和可选的私钥路径 |
| `b` | 批量新增主机，或为已有别名离线录入 SSH 密码 |
| `e` | 编辑选中主机的连接地址、用户、端口和私钥 |
| `D` 或 Delete | 删除选中主机的 fkssh 配置，按 `y` 确认，按 Esc 取消 |
| `/` | 按别名、用户或地址筛选，Enter 应用，筛选框内按 Esc 清空 |
| ↑ / ↓、Enter | 选择主机并连接 |
| `d` | 查看来源、跳板和路径限制 |

批量录入时，主机地址和密码分开输入，保存时无需连接服务器。格式和首次连接的指纹校验见[批量录入说明](tui-batch.md)。

表单中用 Tab / Shift+Tab 切换字段，按 Ctrl+S 或在最后一项按 Enter 保存，Esc 取消。保存立即写入当前使用的 TOML 文件（默认为 `~/.fkssh/config.toml`，也支持 `--config` 和 `FKSSH_CONFIG`），之后可用 `fkssh ssh 别名` 连接。编辑 OpenSSH 导入的主机会在 fkssh 配置中创建覆盖项，删除该覆盖项会恢复导入值。纯 OpenSSH 条目由其源文件管理。

### 在 SSH 会话中切换工作区

从主机页按 Enter 后，远程 shell 显示在 TUI 内，底栏标明主机别名。输入、方向键、粘贴和 Ctrl+C 交给远程终端，调整窗口大小会同步远程 PTY。

| 按键或操作 | 效果 |
| --- | --- |
| 普通 shell 中按 Ctrl+PgUp / Ctrl+PgDn | 向上或向下翻看终端输出历史，Esc 回到实时画面。全屏程序自行处理翻页 |
| 远程终端中按 Ctrl+] | 返回工作区，shell 保持连接并继续接收输出 |
| 工作区中按 `j` 或 `f` | 查看任务或管理转发。主机页的 `l`、`s`、`R` 可为选中的主机创建转发 |
| 工作区中按 `t`，或在原主机上按 Enter | 回到同一个 shell，保留工作目录和屏幕内容 |
| 连按两次 Ctrl+] | 将一个 Ctrl+] 发送给远端程序 |
| 在 shell 中执行 `exit` | 结束会话，回到工作区，可以继续连接其他主机 |

同一个 TUI 可以同时连接多台主机，每个别名保留一个交互 shell。主机列表中 `●` 表示已有会话，按 Enter 可回到它。切换页面会保留主机筛选条件和选中位置。

- **并排操作**　在工作区按 `w` 打开会话列表，选中另一台主机，按 `v` 与当前会话并排。带 `▶` 的底栏标明接收输入的主机。终端至少需要 81 列、4 行才能并排显示，缩窄后仅显示当前会话，放宽后自动恢复。按 Ctrl+] 再按 Tab 可直接切换输入，Ctrl+] 再按 `z` 放大或还原。
- **会话操作**　在 shell 中按 Ctrl+]，再按空格打开当前主机的操作面板。`Tab` 在比较的两台主机间切换输入，`z` 放大或还原，`v` 结束比较。Esc 返回 shell。
- **查输出与建转发**　在面板按 `/` 搜索当前会话已收到的非空终端行，结果按从新到旧排列，用 ↑ / ↓ 浏览。搜索期间新输出继续进入终端，重新打开搜索即可刷新。按 `l`、`s`、`R` 分别为面板标题中的主机建立本地、SOCKS5 或远程转发。

当前 shell 结束后回到工作区，其余会话继续运行。也可以在会话列表选中一个连接，按 `x` 确认断开。在工作区按 `q`，确认后断开全部会话并退出 fkssh。需要直接使用本机终端时，可以运行 `fkssh 别名`。

## 后台任务

```sh
fkssh job start prod -- 'sleep 30; printf "done\\n"'
fkssh job list
fkssh job status JOB_ID
fkssh job output JOB_ID --stdout-offset 0 --stderr-offset 0
fkssh job cancel JOB_ID
```

CLI 启动的任务由脱离终端的监督进程持有。MCP 启动的任务由 MCP 进程持有。两者共享任务目录，可互相查询和取消。任务取消请求通过元数据传递。任务持有进程消失后，仍标为 `running` 的任务会在下次查询时更新成 `lost`。
