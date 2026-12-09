# 命令行与终端界面

以下示例使用已保存的主机别名 `prod`。主机、跳板和路径权限见[主机配置与认证](configuration.md)。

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

批量录入时，主机地址和密码分开输入，保存时无需连接服务器。格式和首次连接的指纹校验见[批量录入说明](tui-batch.md)。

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
