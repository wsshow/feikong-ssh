# 交互式 SSH 会话

命令行直连和 TUI 共用 `internal/pool`。连接池负责主机密钥校验、认证、跳板和 SSH 传输复用。每次交互登录在传输上打开独立的 SSH session 并申请远程 PTY。

- **命令行直连**由 `internal/shell.Interactive` 管理本机终端的原始模式、标准流和窗口大小，远程退出码交给命令行调用方。
- **TUI** 由 `internal/tui` 持有 SSH session 和终端模拟器。SSH 输出交给 Bubble Tea 的事件循环更新屏幕，键盘输入和终端查询应答通过 session 的标准输入发送。切换到主机、任务或转发页只改变当前视图，远程输出继续更新模拟器。远程退出或 TUI 关闭时释放 session 和连接租约。
- **MCP** 通过 `internal/shell.Manager` 持有供工具读写的 shell，按会话 ID 和字节偏移读取缓冲区。TUI 的交互会话由当前 TUI 进程独占。

使用方式见[命令行与终端界面](cli.md)。
