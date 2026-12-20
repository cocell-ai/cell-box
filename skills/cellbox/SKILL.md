---
name: cellbox
description: 在当前项目的 Cellbox 沙箱中执行命令、读写文件、管理后台进程和验证服务。
---

## 执行命令与操作文件

通过环境提供的 Cellbox MCP 操作当前项目的沙箱，调用时指定 `sandbox_id="project"`。工具按需加载时可搜索 `cellbox` 或 `command_run`。

- 用 `command_run` 执行命令。首次执行 `pwd` 时省略 `working_directory`，后续使用沙箱实际返回的路径。Agent 和沙箱各有自己的 HOME、进程、已安装工具和网络。
- 用 `file_read`、`file_write` 等工具操作沙箱中的文件，路径以沙箱文件系统为准。
- 检查前台命令返回的 `exit_code` 和 `error`。连接中断时，先核对执行结果，再决定是否重跑有副作用的命令。工具不可用时报告具体错误，避免把任务误跑到 Agent 本机。

## 后台进程与服务

- 使用 `command_run` 并设置 `background: true` 启动后台命令。保留返回的 `id`，在后续调用中用作 `execution_id`。断开后可重连查询，沙箱或执行服务重启后需重新确认进程状态。
- 用 `command_get_status` 查看状态，`command_get_logs` 读取日志并按返回的 `cursor` 续读。用 `command_interrupt` 停止指定命令，再确认它已结束。
- 验证服务时，在沙箱内访问实际端口和路径，检查响应。沙箱的 `localhost` 只用于确认沙箱内可达。环境提供浏览器预览入口时，再通过该入口验证浏览器可达性。
