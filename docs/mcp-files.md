# MCP 文件传输目录

`ssh_upload` 从 MCP 服务所在机器读取文件，`ssh_download` 把远端文件保存到这台机器。默认允许的本地目录为运行服务的用户主目录下的 `~/.fkssh/files/`。例如，下载时可以把 `local_path` 设为 `~/.fkssh/files/report.csv`，也可以直接指定 `~/.fkssh/files/` 以保留远端文件名。

要修改允许的目录，在正在使用的 fkssh 配置的 `[policy]` 段中设置：

```toml
[policy]
local_path_prefixes = ["~/ssh-transfer"]
```

MCP 启动时会创建列表中缺失的目录。自定义列表会替换默认值，可填写多个绝对路径，也支持 `~/` 开头的路径。上传和下载共用这份列表。单文件下载到更深的子目录时，该子目录需要已经存在。

旧配置如果显式设置了 `local_path_prefixes = ["~/.fkssh"]`，升级后仍使用该值。要采用新默认值，可删除这项设置，或将其改为 `["~/.fkssh/files"]`，然后重启 MCP 服务。

## 验证上传和下载

以下操作沿用[完整配置示例](configuration.md#通过跳板连接-prod-并用-mcp-传文件)中的 `prod` 别名和目录。先确认示例文件名在两端都未占用，或换成自己的测试文件名。然后在 **MCP 服务机**的 `~/.fkssh/files/` 中创建 `fkssh-test.txt`，写入任意测试文字。

在 MCP 客户端调用 `ssh_upload`，将测试文件传到 prod：

```json
{
  "host": "prod",
  "local_path": "~/.fkssh/files/fkssh-test.txt",
  "remote_path": "/home/deploy/uploads/fkssh-test.txt"
}
```

再调用 `ssh_download`，把文件保存回服务机：

```json
{
  "host": "prod",
  "remote_path": "/home/deploy/uploads/fkssh-test.txt",
  "local_path": "~/.fkssh/files/fkssh-test-copy.txt"
}
```

在服务机打开两个文件，内容应相同。如果返回 `path_denied`，分别核对服务机和目标机的目录前缀；如果返回 `readonly`，检查全局和 `prod` 的只读设置。远端账号还需要有相应的文件系统权限。
