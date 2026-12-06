# New API Mhenwa 定制仓库

本仓库是 Mhenwa 中转站 New API 定制版的源码仓库。后续渠道状态页面、管理页、探测逻辑和其他定制功能都从本仓库的分支及工作树修改、测试和构建；不要在旧的 `.tmp-newapi-rc44`、`.tmp-newapi-rc47` 临时目录继续开发。

## 生产版本与发布规则

每个生产版本必须对应 `main` 第一父链上的一个明确提交。功能和上游升级在独立分支、工作树内开发和验证，先合入 `main`，再从该提交的干净 Git 源码快照构建 Linux/amd64 镜像。`origin` 为定制仓库，`upstream` 为官方仓库。

1. 构建时记录完整 `main` SHA、官方标签和 SHA、程序版本、构建时间、镜像标签和 config digest、容器内二进制 SHA256、交付归档 SHA256。将完整源码 SHA 写入镜像的 `org.opencontainers.image.revision`。
2. 上传前用 `git log --first-parent --format=%H main` 核对清单中的 SHA。替换节点前验证归档和镜像 digest。切换后逐节点核对实际运行镜像的 revision、digest、二进制以及 `/api/status` 返回的版本，将结果写入部署回执。
3. 本地验收与构建完成后归档候选。收到明确生产部署指令后，再备份数据库、上传镜像、逐节点摘流和替换、恢复入口流量。回退使用已核验的上一份生产清单及其对应的 `main` 提交。

### 2026-12-06 渠道状态探测客户端

- 版本 `v1.0.0-rc.52-mhenwa.20261206.1`：渠道状态设置的“模拟请求客户端”新增 `NewAPI-AvailabilityCheck/1.0`，选择后使用该 User-Agent 向上游探测，支持 Chat Completions 和 Responses。
- 新选项沿用默认探测请求体；原有客户端行为、内部探测识别校验和渠道自定义请求头的优先级保持不变。配置可保存并刷新回载。
- 发布使用当前入口配置生成临时摘流方案，完成后恢复其原始字节及节点权重。实际部署结果以独立发布回执为准。

### 2026-11-30 自动分组

- 版本 `v1.0.0-rc.52-mhenwa.20261130.2`：API 密钥提供固定与自动分组、自定义排序、首响应等待上限和请求关联间隔；失败后按序切组并从头完整补试一轮，覆盖原生 Claude `/v1/messages` HTTP 入口。
- 首响应说明覆盖流式正文、思考与工具调用、非流式完整响应和生图事件；初始状态与心跳不算业务响应。已输出或已提交计费后停止重放，任务和独立连接渠道明确限制自动模式。
- 新增令牌配置列默认 `0`，旧 Auto 行为在网页保存前保持兼容；跨节点关联使用独立 Redis 命名空间与并发更新保护。发布时先摘流升级 D 主节点并核验迁移，再将流量切到新 D、升级 B，最后恢复双节点。
- 不清空令牌缓存或覆盖运行中的业务数据。运行身份、备份和回退信息以本次独立生产回执为准。

### 2026-11-29 生图站集成发布

- 新增 GPT 生图站内嵌入口；按当前登录用户创建或复用 `playgroud/GPT生图站` 专用令牌，固定选择 `GPT 生图` 分组并验证用户可选分组权限。
- 通过校验来源和会话随机数的消息握手传递配置；生图站凭据仅在内存中使用，按中转站入口和账号隔离图片记录。
- 程序版本为 `v1.0.0-rc.52-mhenwa.20261129.1`，沿用官方 `v1.0.0-rc.52` 基线；部署身份和结果以本次生产回执为准。
- 生图站官方 `v0.9.8` 与已有定制存在冲突，本次未合并该升级。

### 2026-11-29 生图与公告交互修复

- 版本 `v1.0.0-rc.52-mhenwa.20261129.2`：GPT 生图站提升为一级入口，放在游乐场和聊天之间；旧聊天链接兼容跳转，保留其他聊天预设 ID 和原权限开关。
- 生图内嵌页面首次访问才创建，站内切页仅隐藏，任务和结果保留；退出、切换账号或登录会话时销毁，正常访问令牌续期不重建。刷新、关闭页面及离开登录布局不属于此保留范围。
- 公告复用现有通知中心和公告详情 Dialog，沿用站点主题。关闭不自动已读，提供显式标记；已读在当前浏览器按用户和完整内容版本保存，新内容重新提示。
- UI 复用候选为现有 `components/notification-popover.tsx`、仪表盘 `announcement-detail-dialog.tsx` 和 `components/dialog.tsx`；新增 `NotificationCenter` 仅组合全局弹出与已读业务状态。生图保留容器位于路由动画外，不引入通用缓存框架。
- 前端单元测试、类型检查和生产构建完成后，使用隔离浏览器模拟账号、令牌和模型响应验证站内导航；不调用真实生图模型，不修改生产公告内容、分组或计费规则。运行身份和发布时间以独立生产回执为准。

### 2026-11-28 发布记录

- B、D 上一次发布回执为 `v1.0.0-rc.49-mhenwa.20261128`，源码 `9ed5b37704631ead97a7eaa46a1e93dbe861377b`。该提交现已纳入 `main`，镜像为 `local/new-api:rc49-vendors-9ed5b3770-20261128`，config digest 为 `sha256:e0c560d97767231be7211ea2964835eca367ed70c77676be875c0d627db91506`。
- 本轮本地候选基于官方 `v1.0.0-rc.52`（`04dfcbb7128982d78b63a2ecb15f6d20c7305f44`）。更新范围为状态页厂商选择卡片及管理员探测客户端配置。部署状态以同一提交的生产回执为准。

## 版本基线

- 当前整合版本：New API 官方标签 `v1.0.0-rc.52`，提交 `04dfcbb7128982d78b63a2ecb15f6d20c7305f44`。
- 本次升级承接 Mhenwa 定制提交 `9ed5b37704631ead97a7eaa46a1e93dbe861377b`，构建版本为 `v1.0.0-rc.52-mhenwa.20261128`。
- 2026-11-09 整合版本：New API 官方 `main` 提交 `bd6bb53019fb7e21804b31ab7365c9b2097f4b6c`（包含 `v1.0.0-rc.49` 及之后的官方更新）。
- 2026-11-09 定制基线：`d04056fdde6604d628517e9e5ba7b75ab98e3307`；本地构建版本标记为 `v1.0.0-rc.49-mhenwa.20261109`，不冒充精确的官方 RC49 发布构建。
- RC44 定制起点：上游标签 `v1.0.0-rc.44`，上游提交 `633b4c5`
- 定制代码包含提交：`8f3d5c5`、`2127ebf`
- Mhenwa 基线标签：`mhenwa-rc44-channel-status-20261028`
- RC44 已部署镜像：`local/new-api:rc44-group-status-20261028-96a7b6b`
- RC44 已部署镜像 ID：`sha256:abd1980d6dcdfcc3254e2cd9bdf6f4938948618d499ebdd3cd8180ac22a28e5e`
- RC44 部署源码归档 SHA256：`96a7b6b12b884f062c1f02f4f16d310bb978ba3883f967df8ee73d1ff6617f52`

建立本仓库时，已将 RC44 源码与实际部署构建冻结清单中的 2,648 个文件逐项比对，内容哈希全部一致。RC47 整合从该定制版本直接合并官方标签，未采用之前丢失部分状态功能的 RC47 试验分支；随后合入活跃请求租约、请求审计和失败 Responses 计费修复。

RC47 整合时的 `relay/responses_websocket.go` 冲突保留了 Mhenwa 的 `requestID` 观测关联，以及官方收集上游地址、生成错误信息和 WebSocket 写入预算的逻辑。

整合验证还补齐了两个测试环境：API Key 过期时间测试所需的路由上下文，以及 SQLite 测试连接的关闭清理；这两项均不修改产品行为。

2026-11-09 的官方更新合并保留全部 79 个原有定制文件。SSE scanner 采用官方精确匹配 `[DONE]` 的逻辑，并保留渠道状态观测与 relay audit；WebSocket 测试保留双方新增场景；七种语言合并双方翻译键。

失败 Responses 的既定规则继续保留：明确失败且缺少上游有效 usage 时，不以本地估算 token 向用户收费；上游有效 usage 的既有结算逻辑仍然单独验证。官方新增端到端测试中的 `failed-estimated-output` 预期按此定制规则调整，不更改生产计费实现。

并行开发请使用独立 Git 工作树，分支本身无法隔离同一目录中的未提交修改。升级代码不等于部署；生产运行版本以实际镜像 revision 和部署回执为准。

## 渠道状态功能

- 用户侧渠道状态页、管理设置页和历史观测柱状图。
- 监控指定分组和模型，优先用真实请求形成观测；空闲达到配置间隔后再补流式探测。
- 活跃请求按进程实例隔离，每 30 秒续租；停止续租满 2 分钟后，调度器自动回收遗留标记，恢复空闲探测资格。租约使用 Redis 时钟，持续续租的长请求会保留；混跑期间旧格式标记仍保留原有 24 小时宽限。
- 状态数据由 Redis 保存并通过 API 提供；保留 RC44 定制及后续活跃请求租约修复。
- 状态卡片展示有效倍率；API Key 分组选择器展示分组状态和观测成功率，并提供状态页入口。
- 状态在弹窗打开时按 30 秒刷新，弹窗关闭后停止该查询。

## 自动分组

API 密钥编辑页提供“固定分组”和“自动分组”。自动模式复用分组排序编辑器，可自定义顺序或继承全局 Auto 顺序；默认首个有效响应等待上限为 60 秒、请求关联间隔为 300 秒，分别允许 1–3600 秒和 1–86400 秒。

- 独立请求从首组开始；同一用户、密钥、模型、接口和策略下，明确的会话 ID、缓存键或经校验的完整历史前缀可沿用最近成功的分组。仅有相同 system 消息或用户 ID 不建立关联。Redis 跨节点共享关联状态，缓存故障时从首组开始；不保存提示词或可用凭据。同组只提高上游缓存机会，不保证命中。
- 一组失败或在业务响应前超时后尝试下一组；到列表末尾后从首组完整补试一轮。每组每轮最多一个候选渠道，不叠加旧的组内重试预算。关联组在中间时，第一轮从该组向后尝试，第二轮从头开始。
- 初始流事件与上游响应头在有效内容前缓冲，切换时丢弃；连接心跳不算业务响应。超时取消当前 HTTP 请求并等待处理器退出后再切组。业务输出开始、回复插件已收到上游业务内容或计费已提交后停止自动重放；首响应时限不会截断已经输出的长回复。
- 全部失败返回英文原始安全错误和中文分类说明，包含最后配置分组及所有可用组失败的结果；任意供应商自定义错误叙述保留英文原文，不宣称逐字机器翻译。超时取消不构成供应商停止执行或停止收费的保证。
- 新策略适用于普通 HTTP 转发接口。Coze、Replicate、Dify、讯飞、AWS 原生 SDK 和 TaskPlugin 渠道在发起请求前跳过，并提示改用固定分组密钥；WebSocket、MJ、Suno 及独立任务提交接口返回明确的不支持提示。固定分组和旧 Auto 不受此支持范围变更影响。
- 旧密钥的两个新字段均为 `0` 时保留原 Auto 行为；在网页保存自动设置才升级。固定模式会清空自动顺序、两项时限和跨组重试开关。迁移必须兼容 SQLite、MySQL 和 PostgreSQL，既有令牌的额度与缓存增量不得改变。

## 异常扣费监测

API 密钥的“额度设置”在“无限配额”下方提供异常扣费监测。默认开启，最近请求数 `n=10`、允许超额次数 `k=4`、单次金额阈值 `s=1.5 USD`；金额按站点现有额度单位展示和换算，有限与无限配额密钥都适用。

- 按每个密钥最近 `n` 次完成请求的实际结算金额统计，单次金额严格大于 `s` 才计入；次数严格大于 `k` 时停用，因此默认在窗口中第 5 次超过 1.5 时触发。未扣费请求占用窗口位置，预扣费和上游重试不另计次数。
- 统计保存在主数据库，跨节点原子停用，不依赖消费日志开关、独立日志库或 Redis 缓存是否及时更新。自动停用、配置修改及恢复均保留现有额度计数。
- 触发请求收到 `abnormal_charge_detected` 和“异常扣费监测，已停用此key，可以在API密钥页面重新开启或关闭异常扣费监测功能”。非流式结果在结算后交付；流式正文照常输出，成功结束信号在检测后交付，触发时改发错误。已完成的实际费用按原有规则结算，停用不额外扣费或自动退款。
- 异步任务按完成或失败退款后的最终金额统计；同一任务的重复查询不重复计数。重新启用、修改监测规则或开关监测会重新开始窗口，旧在途请求不能重新触发新窗口。
- Realtime 以整条 WebSocket 连接计为一次请求，在连接最终结算后统计该连接实际发生的全部资金扣减；Responses WebSocket 按每次逻辑请求统计。监测状态或异步结算尚不能确认时返回 `charge_monitor_unavailable`，不提前交付成功结果。
- 旧密钥升级后默认启用；不回查升级前的历史消费。发布仍须遵循上述 `main` 来源与生产授权规则。

### 2026-12-03 缓存命中率监测与返现记录

- 额度监测包含独立的金额与缓存命中率分支。缓存分支默认开启，最近 10 次有有效缓存数据的请求中，命中率低于 50% 的次数超过 4 次即满足该分支；金额分支默认关闭。两分支同时启用时须同时满足才停用密钥。
- 消费日志新增缓存命中率展示；没有上游缓存用量数据的请求显示为未知，不纳入缓存命中率监测窗口。
- 钱包推荐计划下方显示未来返现记录，含返现前后余额。历史日志不回填。A 服务器的 `settlement.py` 需与本版本同步更新；部署只更新记录字段，不运行扫描或结算。
- 程序版本为 `v1.0.0-rc.52-mhenwa.20261203.2`。生产镜像仍须从 `main` 第一父链上的精确提交构建，并记录独立部署回执。

## 开发和构建

后端使用仓库根目录的 Go module；前端使用 Bun。完整容器镜像通过仓库根目录的 Dockerfile 构建：

```powershell
docker build --platform linux/amd64 -t new-api-mhenwa:rc52-mhenwa-20261128 .
```

定向检查：

```powershell
go test ./pkg/channel_status ./controller
cd web
bun run test -- src/features/channel-status src/features/keys/components/__tests__/api-key-group-combobox.test.tsx src/features/keys/components/__tests__/api-keys-mutate-drawer.test.tsx
bun run typecheck
```

RC47 历史整合分支为 `integrate/rc47-preserve-rc44-channel-status`；2026-11-09 升级分支为 `codex/upstream-20261109-preserve-custom`。`upstream` 指向 New API 官方仓库，`origin` 指向 Mhenwa 定制仓库；升级时先在独立工作树评估和合并上游变更，验证通过后再合并回 `main`。构建或部署生产镜像前应先运行相关测试并核对目标版本。

## 请求故障审计与上游对账

`codex/relay-request-audit` 在现有日志中增加关联事实，不改变重试、超时、断连、余额、预扣费或结算规则。默认启用；`RELAY_AUDIT_ENABLED=false` 可关闭。无需开启 `DEBUG`，也不修改数据库结构。

- 管理员消费/错误日志的 `other.admin_info.relay_audit` 保存生成日志时的快照；普通用户看不到此管理员字段。现有 `upstream_request_id` 继续供详情页显示和查询。
- 应用日志中以 `relay_audit ` 开头的 JSON 事件记录收到上游响应头（`upstream_headers`）、上游传输结束（`upstream_end`）、处理器退出（`request_end`）。使用本地 `request_id` 关联。消费日志可能早于最后一帧写出，最终传输情况以 `request_end` 为准；`upstream_end` 本身不表示模型成功完成。
- 每次 HTTP 调用或 WebSocket 握手保留独立 attempt、渠道、上游 origin、状态、精确 UTC 观察时间、连接/首包耗时、响应 ID 头白名单、响应对象 ID、流结束原因和协议结果。失败尝试不会被后续重试覆盖。HTTP/2 内部重放另记 `transport_writes`；它不代表已拿到每个内部重放的独立供应商 ID。
- ID 头白名单为 `X-Oneapi-Request-Id`、`X-Request-Id`、`Request-Id`、`OpenAI-Request-Id`、`X-Goog-Request-Id`、`Apim-Request-Id`、`X-Amzn-RequestId`、`X-Amz-Request-Id`、`X-Correlation-Id`。保留头名称和值；超过现有 128 字符列上限的 ID 只完整保存于审计 JSON，不截断，不写入该列。`resp_...` 等响应对象 ID 单独保存，不能冒充上游后台 UUID。
- 区分下游请求读取/取消、下游写入/flush、DNS、连接、TLS、上游请求写入、响应读取、本地流超时与处理器错误。清理关闭 body 后的读取错误单独标记。只记录错误类型和分类，不记录原始错误消息、URL 查询、认证头、Cookie、请求正文或模型输出。
- 字节数是应用实际读取/成功交给 writer 的正文数量，并非客户端收到的字节或网络抓包流量；上游请求字节数包含内部重放。WebSocket 帧仅对成功的 `WriteMessage` 计数，失败帧可能已部分传输，因此不推定其实际送达量。
- 每请求最多保存 32 个 attempt，每层最多 32 个观察事件，超出有 dropped 计数。仅从不超过 512 KiB 的 JSON/SSE 事件提取响应对象 ID、终止类型和 usage 对象存在标记，不留存内容。usage 对象存在、HTTP 200、`completed` 或本地结算均不是供应商扣费凭据。

普通 HTTP 的公共 `doRequest`、SSE scanner、Responses WebSocket 的逻辑请求和复用连接已接入。Responses WebSocket 同一连接的每条 `response.create` 有独立 `-ws-N` 本地 ID，复用握手不会伪造新的供应商 UUID；Realtime WebSocket 当前仅覆盖握手。绕过公共传输的 AWS SDK、个别专有适配器及插件请求不保证具有同样的完整上游证据。

需要上游随响应返回其后台可查询的 ID。供应商只在后台内部生成且不返回的 UUID 无法由本程序还原；需对方提供可关联字段。收到响应头前即失败也可能拿不到 ID。对账时同时使用 ID、渠道/账户、UTC 时间与请求协议，在上游账单中独立确认是否扣费。

### 入口 Nginx 配合（示例，尚未部署）

应用看到的下游可能是 A/HK 或 stream guard。`client_gone` 只能证明直接下游 context 被取消，不能独自证明顾客主动退出。要区分链路各跳，还需每个入口的 access/error 日志；极近事件的观察先后也不等于因果。

在 Nginx `http` 块定义专用格式：

```nginx
log_format newapi_relay_audit escape=json
    '{"time":"$time_iso8601","node":"$hostname",'
    '"edge_request_id":"$request_id","incoming_id":"$http_x_request_id",'
    '"app_request_id":"$upstream_http_x_oneapi_request_id",'
    '"connection":"$connection","connection_requests":"$connection_requests",'
    '"method":"$request_method","uri":"$uri","status":$status,'
    '"request_completion":"$request_completion","request_time":"$request_time",'
    '"request_length":"$request_length","bytes_sent":"$bytes_sent",'
    '"upstream_addr":"$upstream_addr","upstream_status":"$upstream_status",'
    '"upstream_connect_time":"$upstream_connect_time",'
    '"upstream_header_time":"$upstream_header_time",'
    '"upstream_response_time":"$upstream_response_time",'
    '"upstream_bytes_sent":"$upstream_bytes_sent",'
    '"upstream_bytes_received":"$upstream_bytes_received"}';
```

在对应代理 `location` 加入（保留该 location 已有的其他 `proxy_set_header`、流式和 Upgrade 配置）：

```nginx
proxy_set_header X-Request-Id $request_id;
access_log /var/log/nginx/newapi-relay-audit.log newapi_relay_audit;
```

每跳生成自己的 ID，记录传入 ID 与返回的应用 ID；应用审计中的 `edge_request_id_untrusted` 与最近一跳发送的 ID 对应。该字段仅用于关联，不用于认证。中间代理必须传递此头才能关联；未收到应用响应头时，仍可按逐跳 ID 追溯。Nginx WebSocket access 日志在连接关闭后生成，只描述连接；多条逻辑请求仍应查应用 `-ws-N` 记录。按磁盘空间配置轮转和保留期限，不开启包含请求正文的调试日志。

本地验证使用 `httptest` HTTP/HTTP2/WebSocket 服务，覆盖失败后重试不串 ID、握手成功/拒绝、请求体重放、真正上游读失败与 cleanup 区分、完成/取消竞态、WebSocket 逻辑请求隔离与末尾写失败、字节计数、flush/deadline、隐私过滤和停用开关。没有调用收费上游。
