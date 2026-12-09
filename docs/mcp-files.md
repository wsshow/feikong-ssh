# MCP 文件传输目录

`ssh_upload` 从 MCP 服务所在机器读取文件，`ssh_download` 把远端文件保存到这台机器。默认允许的本地目录为运行服务的用户主目录下的 `~/.fkssh/files/`。例如，下载时可以把 `local_path` 设为 `~/.fkssh/files/report.csv`，也可以直接指定 `~/.fkssh/files/` 以保留远端文件名。

要修改允许的目录，在正在使用的 fkssh 配置的 `[policy]` 段中设置：

```toml
[policy]
local_path_prefixes = ["~/ssh-transfer"]
```

MCP 启动时会创建列表中缺失的目录。自定义列表会替换默认值，可填写多个绝对路径，也支持 `~/` 开头的路径。上传和下载共用这份列表。单文件下载到更深的子目录时，该子目录需要已经存在。

旧配置如果显式设置了 `local_path_prefixes = ["~/.fkssh"]`，升级后仍使用该值。要采用新默认值，可删除这项设置，或将其改为 `["~/.fkssh/files"]`，然后重启 MCP 服务。
