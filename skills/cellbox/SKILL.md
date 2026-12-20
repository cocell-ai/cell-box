---
name: cellbox
description: 使用 Cellbox 管理 Box 和工作区，包括创建、执行、文件、服务预览及生命周期操作。
---

## 连接与选择 Box

确认要操作的 Cellbox Server 地址、客户端命名空间及目标 Box。Server 的 REST API 位于 `/v1`，原生 MCP 位于 `/mcp`。已有 MCP 连接时先发现它实际提供的工具和参数；REST 可使用发布包中的 `api/openapi.yaml`。客户端命名空间通过 `X-Cellbox-Client-ID` 指定，省略时使用服务端配置的默认值。该字段用于选择数据命名空间；如部署经过认证网关，还需使用网关提供的凭据。

用 `GET /v1/boxes` 查找 Box，用 `GET /v1/boxes/{id}` 检查 `phase`、`generation`、`workspace`、`image`、`capabilities` 和卷。Box 的工作目录、进程和网络属于该 Box，不能从 Agent 所在机器的路径或 `localhost` 推断。

## 创建和使用

- 提交 `POST /v1/boxes`，JSON 至少包含 `image` 和 `ownerKey`。根据服务端配置传入 `profileId`，或使用默认 profile；需要指定 Box ID 时传入 `id`。服务端将镜像引用解析为 digest。仅将用户期望的镜像和存储用于创建。
- 创建和生命周期请求返回 HTTP 202 及 operation。保存 operation `id` 和 `targetId`，通过 `GET /v1/operations/{id}?waitMs=1000` 查询，直到状态为 `succeeded` 或 `failed`。完成后用 `GET /v1/boxes/{targetId}` 核对 Box 状态和实际镜像。请求中断或超时后先检查已有 operation 和 Box；不要盲目重发有副作用的请求。
- 运行命令时，先读取 Box 当前 `generation`，再提交 `POST /v1/boxes/{id}/execs`，例如 `{"argv":["/bin/pwd"],"expectedGeneration":1}`。首个参数为绝对可执行路径；管道和重定向需要明确使用镜像内可用的 shell。operation 成功后用 `result.execId` 查询 `GET /v1/execs/{execId}`，检查 `result.exitCode`、`stdout`、`stderr` 和 `truncated`。这是有时间限制的一次性执行，默认 30 秒，最长 300 秒。
- 文件路径相对于 Box 的 `workspace`。用 `GET /v1/boxes/{id}/files?path=...` 读取文件，`list=1` 列出目录；用 `PUT` 同一路径写入原始字节。对路径做 URL 编码。文件操作遵循工作区边界。
- 访问 Box 内服务时，请求 `/v1/boxes/{id}/services/{port}/{path}`，检查应用实际响应。该入口是服务端转发；浏览器预览由提供浏览器入口的应用负责。

## Box 生命周期

根据 Box 返回的 `capabilities` 选择操作。支持 checkpoint 的 Box 可调用 `POST /v1/boxes/{id}:suspend` 和 `:resume`，并查询 operation。根据当前状态和需要传入 `expectedGeneration`。请求失败时读取错误和 Box 状态，再决定后续操作。

`POST /v1/boxes/{id}:destroy` 销毁 Box 运行环境，保留独立卷和归档。确认用户的存储保留意图；确需删除卷时，先确认卷不再被 Box 引用，再调用 `DELETE /v1/volumes/{volumeId}` 并查询 operation。

## 可选：登记为 CoCell Project

为 CoCell Project 使用 Cellbox 时，以项目的完整设备和项目身份形成稳定的 `ownerKey`，格式为 `cocell:<device>/<project>`。使用已解析的实际设备身份；`ownerKey` 是持久归属标记，访问权限仍由 Cellbox 客户端命名空间和部署的认证机制控制。

在已配置的客户端命名空间中，用 `GET /v1/boxes?ownerKey=...` 或原生 MCP 的 `list_boxes` 查询完整 `ownerKey`。有分页时用 `limit` 和 `offset` 取完匹配结果。REST 的查询值需要做 URL 编码。有一个匹配时核对状态和实际工作区并复用；有多个匹配时先核对并确定目标。没有匹配时，确认没有创建结果尚未明确的操作或并发创建，再用 `POST /v1/boxes` 和 `{"image":"<镜像>","ownerKey":"cocell:<device>/<project>"}` 创建持久项目 Box，省略 `id`，保存服务端生成的 Box ID 和 operation ID。创建结果未知时先查询并对账，避免重复创建。`ownerKey` 不强制唯一。

需要通过 CoCell 发现 Box 中的工作区时，确认 Box 的实际 `workspace` 并准备项目目录。Box 镜像需要提供 CoCell CLI 和 `cocelld`。在 Box 内通过镜像入口或进程管理器持续运行 `cocelld`；需要接入中心时使用 `cocelld --server URL --pair`，按返回的链接完成设备配对。配对成功后重启 daemon 使用已保存的设备配置。运行中的 daemon 和 CLI 需使用同一用户及 HOME。

如果 `local-runsc` 挂载卷在创建 Connector 的 Unix socket 硬链接时返回 `ENOTSUP`，将 daemon 和 CLI 的 `XDG_CONFIG_HOME` 都指向同一个由 Agent 创建的私有 tmpfs 目录，例如用 `mktemp -d /tmp/cocell-config.XXXXXXXX` 创建一次并保存路径。项目目录留在 HOME 卷上。tmpfs 中的登记配置会随 Box 冷启动丢失。

在同一 Box 的另一个执行会话中登记已有目录：

```sh
cocell project add /实际项目目录 --name PROJECT
cocell list
```

从其他设备按 CoCell 返回的 `DEVICE/PROJECT` 访问。用 `cocell project inspect DEVICE/PROJECT` 查看项目状态，`cocell project complete DEVICE/PROJECT` 标记完成。项目完成 24 小时后自动归档，也可用 `cocell project archive DEVICE/PROJECT` 手动归档。归档项目列入归档列表，暂停该登记的执行和预览。用 `cocell project restore DEVICE/PROJECT` 在实际目录仍存在时恢复登记。

这些操作管理 CoCell 的登记状态。完成、归档、撤销登记或会话结束时保留项目 Box、目录、文件和卷，不自动回收。用 `cocell project remove PROJECT` 仅撤销登记。用户明确要求关闭、恢复或销毁 Box 时，使用上面的 Cellbox 生命周期操作。
