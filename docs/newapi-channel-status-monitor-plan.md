# New API 分组模型状态监控实施计划

## 目标

在 New API `v1.0.0-rc.44` 增加登录用户可见的状态页，放在左侧“API 密钥”下方。监控维度固定为“分组 + 模型”，调用 New API 正常的分组路由；不按渠道逐条探测，也不宣称一个成功样本代表组内全部渠道健康。页面不显示缓存率。

## 安全边界

- 不使用管理员 API Key。管理员只负责创建、停用和调整专用普通用户及其 Key。
- 每个目标使用独立的普通用户 Key，Key 固定到目标分组，限制到目标模型，设置有限额度、有效期和 `127.0.0.1` 来源限制。
- 配置只保存 `probe_token_id`，不保存或返回 Key 明文。Key 不进入浏览器、响应 JSON、普通日志或计划文件。
- 空的 `CHANNEL_STATUS_MONITOR_TARGETS` 表示关闭主动探测；生产启用前先部署页面/API，再单独审核 Key、预算和目标配置。

## 行为契约

- 目标维度为 `group + model`，不配置渠道 ID；探测走正常分组路由和渠道选择。
- 真实用户请求优先作为观测数据。真实请求开始后，同目标的主动探测会被抑制；正在执行的探测会通过共享 Redis 的 owner 标记进行 best-effort 取消。
- 主动探测使用固定短提示词的流式请求，记录首个非空内容时间、总耗时和输出速度。每个目标可选择 Chat Completions 或 Responses，并设置 1–4096 的输出 Token 上限。
- 旧配置省略协议和输出上限时继续使用 Chat Completions / 8 Token；管理页新建目标默认 64 Token。思考模型可按目标提高预算，例如 `deepseek free` 使用 64；这只是请求上限，实际用量仍由模型返回。
- Responses 目标调用 `/v1/responses`，发送 `input` 和 `max_output_tokens`；Chat 目标调用 `/v1/chat/completions`，发送 `messages`、`max_tokens` 和 `stream_options.include_usage`。不自动切协议或重复请求。
- 每个目标可选择 `default`、`codex`、`claude_code`、`opencode` 或 `dsh` 模拟客户端，只改变请求体形态以复现该客户端的消息与字段约定（`dsh` 使用 `developer` 指令消息、`store:false`、Chat 侧 `max_completion_tokens`，Responses 侧输出上限不低于 16 Token）。`codex` 的指令文本使用 Codex 客户端提示词前缀：部分渠道的客户端门只放行带该前缀的请求，用通用探测指令会稳定收到 HTTP 403，无法反映渠道健康。上游 User-Agent 始终是监控标记，不会冒充真实客户端。
- Responses 必须同时收到正文增量和成功完成事件；失败、不完整、取消、流内错误、提前结束或仅思考内容不能被标为健康。
- 管理页支持拖动、上下按钮及键盘调整分组顺序；移动时同组模型保持在一起。保存后的目标数组顺序即服务状态卡片和表格的显示顺序，用户权限过滤只移除不可见目标，不另行按名称排序。
- 管理员可以在分组顺序列表中为整个分组填写厂商名称，留空即为未分配厂商。服务状态页从当前用户可见的监测目标提取厂商选项，筛选同时作用于状态概览、卡片和表格，分组保留配置中的相对顺序。
- 页面显示状态、来源、首 Token、总耗时、输出速度和最近观测时间，不显示缓存率、渠道 ID、Key、提示词或上游原始错误。
- 后端从当前登录用户计算可用分组，用户不能通过请求参数越权查看其它分组。

## 配置格式

```json
[
  {
    "group": "standard",
    "model": "your-model",
    "vendor": "示例厂商",
    "probe_token_id": 123,
    "probe_protocol": "responses",
    "max_output_tokens": 64,
    "interval_seconds": 300,
    "timeout_seconds": 30
  }
]
```

配置通过环境变量 `CHANNEL_STATUS_MONITOR_TARGETS` 提供。每个 `group + model` 和 `probe_token_id` 必须唯一；间隔限制为 60-3600 秒，超时限制为 5-120 秒。配置错误、Redis 不可用或探测 Key 校验失败时 fail closed，不发送探测请求。

同一分组的所有监测目标应填写相同的 `vendor`。厂商名称会去除两端空白，最多 64 个 Unicode 字符，禁止控制字符。厂商随现有监测目标配置同步，监测样本和路由继续按分组与模型识别。

当前实现也支持管理页面将目标数组保存到 `channel_status.targets` 数据库配置；有数据库配置时，完整覆盖环境 fallback，不合并两个列表。`probe_protocol` 只接受 `chat_completions`、`responses`，`max_output_tokens` 省略或 0 表示沿用旧默认 8；负值及大于 4096 的值会被拒绝。调整协议、预算及顺序通过既有配置同步机制生效，无需改变数据库表结构。

2026-11-27 的协议、预算与排序改动首先在本地分支验证；上述功能说明不代表已经更新生产容器或重新启用已移除的目标。

## 实施和验收

1. 在本地官方 `v1.0.0-rc.44` checkout 中完成后端、前端、Redis 状态存储、系统任务和测试。
2. 先以空配置部署页面/API，不创建生产探测 Key，不触发真实探测，不修改 B/D 容器、C 数据库、Redis 或 Nginx。
3. 审核目标分组、模型、Key ID、周期、超时、输出上限和预算后，再单独启用目标配置。
4. 验收登录权限过滤、Redis 标记生命周期、样本去重与过期、探测取消、SSE 终止事件、PAT 路由规则、前端无缓存率和刷新失败降级。

当前实现源码来自官方 tag `v1.0.0-rc.44`，生产环境尚未创建探测用户/Key，也尚未启用主动探测。
