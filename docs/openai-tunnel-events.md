# OpenAI Secure MCP Tunnel 与 MCP Events

Issue #44。两部分彼此独立：Tunnel 是可选入口，Events 是 webhook 事件
适配层。两者默认都不改变现有行为。

## 1. OpenAI Secure MCP Tunnel（可选入口）

Tunnel 本身不需要改 Reinor 代码：它是 OpenAI 发布的外部进程
`tunnel-client`，从网内向 OpenAI 长轮询取活，把 JSON-RPC 本地转发
到 Reinor 的一个 loopback MCP 入口，不开入站端口。

### 1.1 配置

在网关环境里加一行（未配置即不启动该监听）：

```sh
REINOR_OPENAI_TUNNEL='{"origin":"https://tunnel.internal.example","listen":"127.0.0.1:18891"}'
```

- `origin` 是部署者自有的内部标识，须为合法 HTTPS origin，不得伪造
  公网域名；它成为该入口独立的 OAuth 签发域与资源，客户端须为它
  单独注册与授权（与多入口的规则相同，见 `docs/multi-entry.md`）。
- `listen` 必须是 `127.0.0.1:<数字端口>`，与主监听和其他入口不重复。
- 该监听不要求 `X-Forwarded-Proto: https`：对端是本地的
  `tunnel-client` 进程，不是 TLS 终结代理；`/mcp` 仍由该入口自己的
  OAuth 保护。主入口的 owner bearer 令牌在该入口上不被接受——
  这是多入口的既有规则，不是 Tunnel 的特例。
- 监听失败只记日志，不影响主入口（与副监听相同的语义）。

### 1.2 Runbook

1. 在 OpenAI Platform 的 Tunnel 设置里建隧道，取 `tunnel_id`；把
   隧道关联到目标 ChatGPT workspace（只关联 Platform 组织不够）。
2. 取一个 Tunnels Read+Use 的受限运行时 key（建/改隧道另需
   Read+Manage，由组织 owner 或 RBAC 管理员授予）。密钥走安全通道，
   不进聊天、不进仓库。
3. 在能连到网关 loopback 监听的主机上跑：

```sh
tunnel-client init --tunnel-id <tunnel_id> --mcp-server-url http://127.0.0.1:18891/mcp
tunnel-client doctor --profile <name> --explain
tunnel-client run --profile <name>
```

4. 在 ChatGPT 里 Plugins → Add custom MCP server → Connection 选
   Tunnel，建插件；先做一次只读工具调用验证。
5. 故障恢复：重启 `tunnel-client`；检查隧道与 workspace 的关联；
   检查 key 的权限；隧道故障不影响直连公网入口。

### 1.3 限额（官方默认）

600 请求/分钟（同一 tunnel_id 与调用应用共享）；单请求/响应
10 MiB；单请求绝对期限 120 秒（含排队）；待处理队列每隧道 1,000
请求；每 workspace/组织 1,000 条隧道。

### 1.4 未验证

Reinor `/mcp` 的 OAuth 授权在经 `tunnel-client` 转发时如何完成
（ChatGPT 插件认证配置与 Reinor 动态注册/owner 审批的配合方式），
官方文档未直接说明，**尚未实测**。先以 loopback 直连验证，再以
隧道验证；若 OAuth 经隧道不可行，须如实记录并给出受限替代方案，
**不得绕过授权**。Dot 的触发亦未验证（见第 2.5 节）。

## 2. MCP Events（webhook 投递）

ChatGPT 侧的 MCP Events 只支持 webhook 投递与回调验证，不支持
polling、streaming，以及 draft 的 `gap` 与 `terminated`。三个方法
与工具在同一已认证 `/mcp` 端点上：`events/list`、
`events/subscribe`、`events/unsubscribe`。

### 2.1 能力宣告——已知限制

go-sdk v1.8.0 的 `ServerCapabilities` 类型没有顶层 `events` 字段，
无法发出 ChatGPT 文档所写的 `"capabilities": {"events": {}}`。本
实现改为通过 `extensions["io.modelcontextprotocol/events"]`（SEP-3415
Beta 规范的位置）宣告，`initialize` 与 `server/discover` 均可看到：

```json
"capabilities": {"extensions": {"io.modelcontextprotocol/events": {}}, "logging": {}, "tools": {"listChanged": true}}
```

**ChatGPT 是否从该 extension 键发现事件，尚未实测。** 若实测发现
ChatGPT 只认顶层 `events` 键，则须升级 go-sdk（或等其 events 支持）
后再议，不得在本期假装已支持。

### 2.2 事件目录

| 事件 | 来源 | payload 摘要字段 |
|---|---|---|
| `device.online` | hub.register | device_id, os |
| `device.offline` | hub.remove | device_id, reason |
| `task.completed` | runTask 终态 Succeeded | task_id, device_id, status, exit_code |
| `task.failed` | runTask 终态 Failed/Cancelled/TimedOut | task_id, device_id, status |
| `service.unhealthy` | 心跳失败跳变，或 30 秒无心跳（每设备 30 秒防抖） | device_id, state, reason |
| `experiment.completed` | 无真实来源；仅模型与手动/测试触发 | experiment_id, status |
| `agent.message` | 无真实来源；仅模型与手动/测试触发 | device_id, summary |

`experiment.completed` 与 `agent.message` 在 Reinor 中没有对应
的实体或信道，本期只提供事件模型与 `events.Publish()` 测试入口，
不虚构数据源。任务终态为 Unknown（结果未知）时不发事件。

过滤参数只用最小标识（`device_id` / `task_id` / `experiment_id`）。
payload 只含事实摘要：**不含命令全文、stdout/stderr 全文、凭据、
设备敏感数据，不含指示模型如何行为的指令文本**。大记录只发摘要，
详情用现有读工具（如 `get_task`）取。

### 2.3 订阅

`events/subscribe` 参数：`name`、`arguments`（过滤器）、
`delivery: {mode: "webhook", url, secret}`、`ttlMs`、`cursor`。

- 校验顺序：事件名与参数 → `whsec_` 密钥（base64 解后 24–64 字节）
  → 回调 URL（HTTPS、解析后屏蔽私有/本地地址、不跟随重定向）
  → 验证挑战 → 幂等存储。
- 订阅 ID 由 owner + 事件名 + 回调 URL + canonical JSON 参数确定
  性派生；同一身份重复订阅更新已有订阅，不产生重复（键序不同亦然）。
- `ttlMs` 省略用服务器默认 24 小时；`ttlMs: null` 请求不过期，
  仅在批准时返回 `refreshBefore: null`；上限 7 天。
- 订阅激活前先发一次性签名的验证请求
  `{type: "verification", challenge}`，对方须 2xx 回显同一
  challenge（常数时间比较）；失败报 JSON-RPC `-32015`
  （`CallbackEndpointError`），`data.reason` 为
  `challenge_failed` 或 `timeout`。同一 URL 与密钥的成功验证
  可缓存 10 分钟，避免刷新时重复挑战。
- 订阅持久化在 `<joinDB>.events`（0600，含签名密钥材料，永不记
  日志），跨重启保留。`events/unsubscribe` 按原事件名+参数+回调
  URL 匹配，幂等；成功返回空 result。
- 订阅期内复查访问权限：投递时若过滤的 `device_id` 已不在网关
  的已知设备中，跳过投递并记状态。Reinor 为单主者工具，所有订阅
  归 owner 所有，不按客户端区分。

### 2.4 投递

- 每个事件一个 POST，体 ≤256 KiB；字段 `eventId`（唯一，跨重试
  保留）、`name`、`timestamp`（ISO 8601）、`data`、`cursor`
  （本期无 replay，恒为 null）。头：`webhook-id`（= `eventId`）、
  `webhook-timestamp`、`webhook-signature`（Standard Webhooks
  v1 HMAC，覆盖 `eventId.时间戳.精确 body 字节`）、
  `X-MCP-Subscription-Id`。
- 去重：同一事件对同一订阅只成功投递一次（2xx）为止；重试保留
  同一 `eventId` 与 body 字节，每次重签只换时间戳与签名；去重
  记录随订阅持久化，跨重启有效。
- 重试：瞬时失败指数退避、有界 5 次（1s/2s/4s/8s/16s）；**410 /
  413 不重试**；超次记为 `failed`，保留事件与订阅。
- 订阅过期停发；ChatGPT 在 `refreshBefore` 前重调 subscribe 刷新；
  换密钥时短暂双签窗口（Standard Webhooks 空格分隔多签名）。
- 投递状态持久化在同一事件存储中（订阅 ID、事件 ID、状态、
  尝试次数、末次状态码、末次错误、更新时间），日志只记
  eventID/订阅 ID/状态码，**不记回调 URL、密钥、payload 全文**。
  状态可通过存储文件检查；不另造未授权的管理接口。

### 2.5 Dot 与未验证项

- 官方 MCP Events 页只说事件“及 dots”可用，未给 Dot 专属的订阅/
  触发接口文档；**不得声称已验证 Dot 触发**。验收点“至少一种
  测试事件实际触发 Dot”须在用户提供有 Dot 权限的 ChatGPT
  workspace/账号后实测。
- 事件投递 ≠ 任意对话消息注入、≠ 额度绕过。payload 只含事实摘要，
  不含指令。
- SEP-3415 Beta 规范另有 `events/poll` 与 `events/stream` 两种
  投递，本期不实现；适配层与投递方式解耦，日后可接，不假装三种
  都已支持。

## 3. 配置表

| 配置 | 默认 | 说明 |
|---|---|---|
| `REINOR_OPENAI_TUNNEL` | 未设 | JSON 对象 `{origin, listen}`，Tunnel 专属 loopback 监听 |
| 事件存储 | `<joinDB>.events` | 订阅、投递状态与去重记录，0600 |

## 4. 测试

- `go test ./internal/events/`：定义、订阅 ID 确定性、密钥校验、
  回调 URL 校验、订阅幂等与验证缓存、挑战失败 `-32015`、
  ttlMs null、去重（含跨重启）、重试（500 后成功、410 不重试、
  退避间隔）、过滤器、过期停发、unsubscribe 幂等、签名验签、
  payload 最小化、存储持久化。
- `go test ./cmd/gateway/`（events 相关）：initialize 宣告
  extension 键、events/list 返回 7 个定义、subscribe/unsubscribe
  往返、hub 上线/下线事件投递、Tunnel 配置解析。
- 冒烟（2026-12-26，本地）：网关起于 127.0.0.1:18889，Tunnel
  监听 127.0.0.1:18891，双 `/healthz` 均为 ok；主入口 initialize
  见 `extensions.io.modelcontextprotocol/events`；主入口
  events/list 返回 7 个事件；坏密钥订阅报 `-32602`。Tunnel 入口
  用主入口 owner bearer 访问被拒——符合多入口规则（各入口独立
  签发域，须为该入口单独注册授权），须以该入口的 OAuth 令牌
  重测。
