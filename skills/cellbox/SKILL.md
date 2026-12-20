---
name: cellbox
description: 使用 Cellbox 管理 Box 和工作区，包括创建、执行、文件、服务预览及生命周期操作。
---

## 连接与选择 Box

确认要操作的 Cellbox Server 地址、客户端命名空间及目标 Box。Server 的 REST API 位于 `/v1`，原生 MCP 位于 `/mcp`。已有 MCP 连接时先发现它实际提供的工具和参数；REST 可使用发布包中的 `api/openapi.yaml`。客户端命名空间通过 `X-Cellbox-Client-ID` 指定，省略时使用服务端配置的默认值。该字段用于选择数据命名空间；如部署经过认证网关，还需使用网关提供的凭据。

优先用 `sandbox_list` 查找 Box，用 `sandbox_get_info` 核对状态、镜像、工作目录和 HOME 卷。需要运行代际或能力时，用 `GET /v1/boxes/{id}` 查询 `generation` 和 `capabilities`。Box 的工作目录、进程和网络属于该 Box，不能从 Agent 所在机器的路径或 `localhost` 推断。

## 创建和使用

- 用 `sandbox_create` 提交 OCI 镜像。临时 Box 默认保留 600 秒，可以设置 `timeout_seconds`。长期项目 Box 传 `owner_key`，省略 `timeout_seconds`、`metadata` 和 `extensions`。可传 `profile_id` 和 `id`。服务端将镜像引用解析为 digest。创建结果未知时，先用已指定的 ID 或项目 `owner_key` 查询状态。
- 保存返回的 `sandbox_id`，用 `sandbox_get_info` 检查运行状态。用 `sandbox_connect` 等待已有 Box 就绪。临时 Box 可用 `sandbox_renew` 从当前时间重新设置到期时间。
- 用 `command_run` 执行命令。设置 `background: true` 时保存返回的执行 ID，用 `command_get_status` 查询状态，用 `command_get_logs` 的 `cursor` 续读日志，用 `command_interrupt` 中断。
- 用 `file_read`、`file_write`、`file_search`、`file_move` 等操作文件。相对路径以 Box 的工作区为基准，文件访问使用 Box 内 Agent 的权限。需要工作区内的原始字节传输时，可用 REST 的 `GET` 或 `PUT /v1/boxes/{id}/files?path=...`。
- 访问 Box 内服务时，请求 `/v1/boxes/{id}/services/{port}/{path}`，检查应用实际响应。该入口是服务端转发；浏览器预览由提供浏览器入口的应用负责。

## Box 生命周期

根据 Box 返回的 `capabilities` 选择操作。支持 checkpoint 的 Box 可调用 `POST /v1/boxes/{id}:suspend` 和 `:resume`，并查询 operation。根据当前状态和需要传入 `expectedGeneration`。请求失败时读取错误和 Box 状态，再决定后续操作。

用 `sandbox_kill` 销毁运行环境。临时 Box 的 HOME 会随终止回收，长期 Box 的卷和归档会保留。确需删除长期卷时，先确认 Box 已销毁且卷没有其他引用，再调用 `DELETE /v1/volumes/{volumeId}` 并查询 operation。也可用 REST `POST /v1/boxes/{id}:destroy` 显式提交销毁。

## 可选：登记为 CoCell Project

为 CoCell Project 使用 Cellbox 时，以项目的完整设备和项目身份形成稳定的 `ownerKey`，格式为 `cocell:<device>/<project>`。使用已解析的实际设备身份；`ownerKey` 是持久归属标记，访问权限仍由 Cellbox 客户端命名空间和部署的认证机制控制。

在已配置的客户端命名空间中，用 `sandbox_list` 的 `filter.owner_key` 查询完整项目归属，配合 `page` 和 `page_size` 取完匹配结果。有一个匹配时核对状态和工作区并复用；有多个匹配时先核对实际目标。没有匹配时，用 `sandbox_create` 传入镜像和 `owner_key` 创建长期 Box。保存返回的 `sandbox_id`；请求中断后先用完整 `owner_key` 查询，避免重复创建。`owner_key` 不强制唯一。

需要通过 CoCell 发现 Box 中的工作区时，确认 Box 的实际 `workspace` 并准备项目目录。Box 镜像需要提供 CoCell CLI 和 `cocelld`。在 Box 内通过镜像入口或进程管理器持续运行 `cocelld`；需要接入中心时使用 `cocelld --server URL --pair`，按返回的链接完成设备配对。配对成功后重启 daemon 使用已保存的设备配置。运行中的 daemon 和 CLI 需使用同一用户及 HOME。

如果 `local-runsc` 挂载卷在创建 Connector 的 Unix socket 硬链接时返回 `ENOTSUP`，将 daemon 和 CLI 的 `XDG_CONFIG_HOME` 都指向同一个由 Agent 创建的私有 tmpfs 目录，例如用 `mktemp -d /tmp/cocell-config.XXXXXXXX` 创建一次并保存路径。项目目录留在 HOME 卷上。tmpfs 中的登记配置会随 Box 冷启动丢失。

在同一 Box 的另一个执行会话中登记已有目录：

```sh
cocell project add /实际项目目录 --name PROJECT
cocell list
```

从其他设备按 CoCell 返回的 `DEVICE/PROJECT` 访问。用 `cocell project inspect DEVICE/PROJECT` 查看项目状态，`cocell project complete DEVICE/PROJECT` 标记完成。项目完成 24 小时后自动归档，也可用 `cocell project archive DEVICE/PROJECT` 手动归档。归档项目列入归档列表，暂停该登记的执行和预览。用 `cocell project restore DEVICE/PROJECT` 在实际目录仍存在时恢复登记。

这些操作管理 CoCell 的登记状态。完成、归档、撤销登记或会话结束时保留项目 Box、目录、文件和卷，不自动回收。用 `cocell project remove PROJECT` 仅撤销登记。用户明确要求关闭、恢复或销毁 Box 时，使用上面的 Cellbox 生命周期操作。
