# 交互式 SSH 会话

命令行直连和 TUI 共用 `internal/pool`。连接池负责主机密钥校验、认证、跳板和 SSH 传输复用。每次交互登录在传输上打开独立的 SSH session 并申请远程 PTY。

- **命令行直连**由 `internal/shell.Interactive` 管理本机终端的原始模式、标准流和窗口大小，远程退出码交给命令行调用方。
- **TUI** 由 `internal/tui` 持有 SSH session 和终端模拟器。每个已连接的别名拥有独立的模拟器、回滚缓冲和 PTY。Bubble Tea 按来源更新各自的屏幕，用户输入只交给当前焦点会话，终端查询应答发回产生查询的会话。双栏布局向两端分别报告可用尺寸，打开本地操作面板保留 PTY 尺寸。切换到主机、任务或转发页只改变当前视图，远程输出继续更新模拟器。远程退出或 TUI 关闭时释放 session 和连接租约。
- **MCP** 通过 `internal/shell.Manager` 持有供工具读写的 shell，按会话 ID 和字节偏移读取缓冲区。TUI 的交互会话由当前 TUI 进程独占。

使用方式见[命令行与终端界面](cli.md)。
