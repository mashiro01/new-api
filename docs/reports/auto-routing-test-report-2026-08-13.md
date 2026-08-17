# Auto 路由测试报告

日期：2026-08-13  
范围：`coding-auto`、vLLM Semantic Router v0.3.0、Claude 与 DeepSeek 编码/Agent 请求  
总体结论：**网关集成测试通过；语义路由接管和商业生产发布暂不通过**

## 1. 结论摘要

`coding-auto` 已能够通过以下三种客户端协议工作：

- Anthropic Messages；
- OpenAI Chat Completions；
- OpenAI Responses。

已验证非流式、SSE 流式、函数工具、并行工具、工具结果续传、上下文缓存
计量、协议转换以及物理模型身份隐藏。四个已配置物理模型均通过真实上游请求。

当前 vLLM Semantic Router 仅作为 Shadow 建议器，不参与最终执行决策。冻结公开
holdout 的接受率为 93.3%，未达到 99% 的接管门槛，因此不能为了上线而直接降低
置信度阈值，也不能让语义路由开始控制生产模型选择。

目前适合继续本地开发和受限用户试运行，但尚不能认定为公开商业 API 的生产就绪版本。

## 2. 被测系统

| 项目 | 配置 |
|---|---|
| 对外模型 | `coding-auto` |
| 语义路由 | vLLM Semantic Router `v0.3.0` |
| 工作模式 | Shadow，仅记录建议 |
| 隐私模式 | `managed-session` |
| Claude 候选 | Sonnet 5、Opus 4.8、Opus 4.6 |
| DeepSeek 候选 | DeepSeek V4 Flash |
| 客户端协议 | Anthropic Messages、OpenAI Chat、OpenAI Responses |
| 本地网关 | `127.0.0.1:3000` |
| 本地语义路由 | `127.0.0.1:18080` |
| 测试数据库 | `/tmp` 下的隔离 SQLite 数据库 |

候选模型和能力声明均为配置数据，不是写死在代码中的分支。后续增加或替换模型不需要
修改确定性规划器。

## 3. 自动化测试结果

| 检查项 | 结果 |
|---|---:|
| 根模块 Go 测试 | 89 个包，1,283 项通过 |
| 根模块 Go vet | 通过 |
| relaykit 测试 | 16 个包，318 项通过 |
| relaykit Go vet | 通过 |
| relaykit 独立构建（`GOWORK=off`） | 通过 |
| 前端生产构建 | 通过 |
| `git diff --check` | 通过 |
| 仓库内供应商密钥扫描 | 未发现本次提供的 Claude 密钥 |

relaykit 是独立 Go 模块，不包含在根模块的 `go test ./...` 中，因此单独执行并记录。

## 4. 真实上游与端到端测试

### 4.1 物理模型

| 上游 | 模型 | 基础推理 | 备注 |
|---|---|---:|---|
| Claude | Sonnet 5 | 通过 | 原生 Anthropic 接口 |
| Claude | Opus 4.8 | 通过 | 原生 Anthropic 接口 |
| Claude | Opus 4.6 | 通过 | 原生 Anthropic 接口 |
| DeepSeek | V4 Flash | 通过 | OpenAI 兼容接口 |

DeepSeek V4 Flash 还通过了以下真实请求：

- 强制函数工具调用；
- 两个并行函数工具调用；
- 严格 JSON Schema 结构化输出。

### 4.2 网关协议矩阵

| 入站协议与场景 | 实际上游系列 | 结果 |
|---|---|---:|
| Anthropic Messages，非流式文本 | Claude | 通过 |
| Anthropic Messages，SSE | Claude | 通过 |
| OpenAI Chat，非流式文本 | DeepSeek | 通过 |
| OpenAI Chat，强制工具调用 | Claude | 通过 |
| OpenAI Chat，并行工具 | Claude | 通过 |
| OpenAI Chat，工具结果续传 | Claude | 通过 |
| OpenAI Responses，非流式文本 | Claude | 通过 |
| OpenAI Responses，强制工具调用 | Claude | 通过 |
| OpenAI Responses，携带完整上下文的工具结果续传 | Claude | 通过 |
| OpenAI Responses，SSE 工具调用 | Claude | 通过 |

Anthropic 的缓存创建、缓存命中 token 已在跨协议请求中保留，并进入计费 usage。
对外响应只显示 `coding-auto`；物理模型名称仅存在于管理员审计信息中。

### 4.3 测试中发现并修复的问题

真实 E2E 测试发现了两个确定性缺陷：

1. Claude 适配器的 OpenAI Responses 请求转换仍是未实现占位，导致
   `500 convert_request_failed`。
2. Claude 返回 OpenAI Responses 时，非流式响应转换和 SSE 事件转换均未接通，
   流式客户端会收到空响应体。

上述问题已经修复。现在已有回归测试覆盖：

- Responses 请求进入 Claude 适配器；
- 非流式函数调用转换；
- Responses SSE 事件生成；
- 对外模型名称隐藏。

## 5. 语义路由测评

### 5.1 Seed 校准集

v3 配置在 20 条 seed 数据上取得：

- 接受率 100%；
- 接受结果的预期模型集合匹配率 100%；
- 分类延迟 p50/p95 为 95/116 ms。

这是参与过调参的数据，只能证明配置可以拟合校准集，不能作为上线依据。

### 5.2 冻结公开 Holdout

冻结信息：

- Router 配置 SHA-256：
  `ea48cc471b096b06290fdc444c1ef9403a57ea7ede96b5a6547d63e6999e71c4`；
- Holdout SHA-256：
  `d7275c84399fdc3d10218a907113f147f09f48511f3ff6b3407552b95d2305c9`；
- 数据量：30 条经过改写的公开 SWE-bench Verified、Terminal-Bench 任务。

| 指标 | 结果 | 门槛 | 判定 |
|---|---:|---:|---:|
| 被接受的建议 | 28/30，93.3% | 至少 99% | **失败** |
| 接受结果的预期集合匹配 | 28/28，100% | 至少 80% | 通过 |
| 分类延迟 p50 | 89 ms | 观察值 | 通过 |
| 分类延迟 p95 | 117 ms | 不超过 400 ms | 通过 |
| 无效或不存在的候选 | 0 | 0 | 通过 |

两条未接受结果推荐的模型本身是合理候选，只是置信度低于冻结阈值。不能用当前
holdout 反向降低阈值；正确做法是建立独立校准集，然后使用新的未触碰 holdout 验证。

### 5.3 本地 Shadow 流量

当前隔离 E2E 数据库包含 14 个去重后的 `coding-auto` 请求：

| 指标 | 结果 |
|---|---:|
| accepted | 7 |
| low_confidence | 6 |
| empty_prompt | 1 |
| 接受率 | 50% |
| 已知建议与确定性决策一致 | 7/7，100% |
| 平均置信度 | 0.4611 |
| 分类延迟 p50/p95 | 94/316 ms |
| 损坏的审计记录 | 0 |
| Prompt 截断 | 0 |

这 14 条请求主要用于覆盖协议和工具分支，不是随机生产样本，所以 50% 接受率不能用于
估计真实路由质量。

## 6. 已证明与未证明的能力

已证明：

- Auto 候选硬过滤和确定性选择可以工作；
- 候选模型可以通过配置增加或替换；
- 已测试的 Agent 请求形态可以完成协议转换；
- Chat、Responses 到 Claude 的函数工具和并行工具可以工作；
- Responses SSE 可以正确转换；
- Claude 缓存 usage 能穿过已测试的转换链；
- 对外响应不会泄露物理模型；
- 路由决策、转换链和 Shadow 结果可以被管理员审计；
- Semantic Router 超时或低置信度不会影响确定性执行。

尚未证明：

- 各物理模型执行完整 SWE-bench、Terminal-Bench 任务的真实质量；
- Semantic Router 可以安全接管模型选择；
- 生产并发、长连接、取消、重试和长上下文性能；
- 实际供应商账单与平台扣费完全一致；
- 新增日志与统计路径在 MySQL、PostgreSQL 上的集成行为；
- 多实例环境的会话亲和与缓存切换；
- 上游宕机、429、5xx、流中断时的行为；
- 恶意 Prompt、异常工具结果和滥用限流；
- 将 Prompt 发送给语义路由的生产隐私审批。

## 7. 发布判定

| 阶段 | 判定 |
|---|---|
| 本地开发与继续 Shadow 测试 | **可以** |
| 限定用户使用确定性 `coding-auto` | **有条件可以** |
| Semantic Router 控制模型选择 | **不可以** |
| 对外商业生产发布 | **不可以** |

限定用户试运行前至少需要：

- 轮换已在聊天中暴露的 Claude 密钥；
- 为当前无鉴权的 DeepSeek 地址增加鉴权或网络隔离；
- 将测试配置迁移到持久数据库；
- 明确试运行的用户、速率和额度限制。

## 8. 下一阶段测试

1. 建立独立的置信度校准集和新一版未触碰 holdout，保留当前 holdout 不再调参。
2. 使用真实 Claude Code、Codex、OpenCode 客户端做协议 E2E，包括取消、长上下文、
   并行工具、异常工具结果和断线。
3. 对非流式和 SSE 做确定性压力测试，记录网关延迟、首 token 延迟、错误率及 Router
   额外开销的 p50/p95/p99。
4. 注入候选超时、429、5xx、错误 SSE 和宕机，验证只有在客户端尚未收到输出前才能重试。
5. 对预扣、结算、缓存读取、缓存写入和供应商 usage 做账务对账。
6. 在 SQLite、MySQL、PostgreSQL 上跑渠道配置、日志聚合和迁移集成测试。
7. 积累经过隐私审批的生产 Shadow 流量，再讨论是否允许语义路由接管。

## 9. 证据文件

- `eval/semantic-router/holdout-v1-result.md`
- `eval/semantic-router/baseline-v030.md`
- `eval/semantic-router/coding-agent-holdout.jsonl`
- `docs/rfcs/0001-protocol-cache-correctness.md`
- `docs/rfcs/0002-commercial-auto-routing.md`
- `relay/channel/claude/adaptor_responses_test.go`
- `relay/common/model_identity_test.go`
- `service/route_compatibility_test.go`
- `service/auto_route_stats_test.go`

## 10. 2026-08-13 可复现 Harness 增量

- 新增 `eval/client-e2e` 实验契约、结果 schema、15 场景 HTTP runner，以及
  Claude Code、Codex CLI、OpenCode 的隔离 runner。
- Gate 1 在线运行 15/15 PASS：三协议非流式/流式、单工具、并行工具、工具结果续传；
  对外模型均为 `coding-auto`，无截断和物理模型泄漏。
- 客户端基础运行：Codex CLI 0.146.0 PASS；OpenCode 1.18.9 PASS；Claude Code
  2.1.220 FAIL。后续最小复现显示 7 次 503 `api_retry`、无 assistant/result 成功事件；
  同一 token 直连 Messages 为 200，而只记录路径和状态的本地反向代理收到 0 个 CLI
  请求。因此根因仍为 INCONCLUSIVE，但故障边界已缩小到 Claude Code 本地环境或
  base URL 解析，尚无证据表明是网关协议响应导致。
- 本次客户端运行发现并修复 Claude runner 在无 `allowed_tools` 时的 Bash 空数组错误，
  并将三套 runner 统一为只持久化脱敏摘要。
- HTTP 汇总证据：`eval/client-e2e/gate1-2026-08-13-summary.json`。

## 11. Gate 1 错误、审计和数据库增量

- 三协议验证错误 envelope 在线运行 3/3 PASS，均返回 400、包含 request ID，且未泄漏
  物理模型；证据为 `eval/client-e2e/gate1-errors-2026-08-13-summary.json`。
- 使用只读 SQLite 审计工具按 request ID 对齐 Gate 1 的 15 条请求：日志唯一性、
  `coding-auto`、usage/quota 非负、Auto 路由审计和 billing path 共十类检查全部通过；
  证据为 `eval/client-e2e/gate1-audit-2026-08-13-summary.json`。
- 新增 Auto 渠道数据库兼容集成测试，并在 SQLite、MySQL 8.0、PostgreSQL 15
  实际运行通过，覆盖候选配置 round-trip、校验、消费日志和审计 JSON 持久化。
- 发现重试安全缺口：原 `shouldRetry` 未显式检查客户端是否已经收到输出。现已增加
  硬保护，任何可见输出后禁止切换候选，并在 request attempt 中记录
  `output_started`。后续已补首事件前/后断流、畸形 SSE 与客户端取消测试；取消请求在
  输出前后均禁止继续切换候选，避免无消费者的上游支出。

## 12. 故障注入、exact-once 与 Claude Code 增量

- 确定性故障矩阵验证了输出前 429、502、空响应可重试；SSE 首事件前断流可切换
  候选；首事件后断流不重试，且不会拼接两个候选的输出。机器证据：
  `eval/client-e2e/fault-injection-2026-08-13-summary.json`。
- Gate 1 审计增加 attempt chain 和 `retry_after_output_zero` 两项检查，15/15 均通过。
- 修复计费重入缺陷：同一 `RelayInfo` 重复调用 `PreConsumeBilling` 不再替换 session
  并重复预扣，而是复用原 session，仅对更大的目标补充预扣正差。
- `SettleBilling` 现在在任何余额变化前拒绝负 actual quota 和 nil relay info。
  SQLite wallet + token + subscription 测试证明重复预扣、结算和退款均 exact-once，余额不产生负数或
  重复信用。机器证据：`eval/client-e2e/billing-exact-once-2026-08-13-summary.json`。
- 修复订阅退款的嵌套事务缺陷：订阅余额 delta 与预扣记录状态现在在同一事务内更新；
  强制 delta 失败时两者完整回滚，修复故障后可安全重试。两路同时竞争不足以支付两次
  的 wallet/token 额度时，原子条件更新只允许一个请求成功，最终余额保持非负。
- 故障矩阵补齐畸形 SSE 与客户端取消：畸形事件仅在尚未输出时可切候选；任何有效输出
  后不重试、不拼接。客户端取消无论发生在输出前还是输出后都不重试。
- Claude Code 2.1.220 的原始 503 根因已确认：自定义网关模式缺少
  `CLAUDE_CODE_USE_GATEWAY=1`。本批 Claude Code 与直接 Anthropic SSE 均在约 6 秒正常
  收到 `message_stop`、EOF 并退出，未复现此前偶发超时，因此根因仍为 INCONCLUSIVE；
  下一次失败需要安全 correlation ID 串联客户端与网关时间线。诊断证据：
  `docs/reports/claude-code-e2e-diagnosis-2026-08-13.md`。

本批尚未证明预扣后进程崩溃恢复以及供应商账单对账，也未解决 Claude Code 偶发超时的
精确关联观测缺口，不能据此宣称商业计费整体完成。

## 13. 崩溃边界、供应商对账与流终止观测

- subscription 预扣记录新增 `consumed → dispatched → settled/refunded` 持久状态。
  超过 15 分钟且仍为 `consumed` 的记录，表示 durable record 已创建但未跨过 upstream
  dispatch 边界；维护任务可在同一数据库事务内恢复 subscription 与 token 初始预扣。
  `dispatched` 表示上游可能已经观察请求，超时扫描不会自动退款，避免实际调用变成免费。
- live handler 明确失败时先把 `dispatched` 恢复为可退款状态，再走现有 exact-once
  refund；进程直接崩溃则保留 `dispatched` 供人工/供应商对账。cleanup 只删除终态
  `settled/refunded`，不会抹掉未决证据。settle 重试分别记忆 funding/token 调整，避免
  durable 终态写入失败时在同一进程内重复扣减。
- 这不是完整 crash recovery：token 初始扣减发生在 durable record 创建之前；追加
  `Reserve` 未写回 record；live 异步退款、跨进程 settle 仍存在部分完成窗口。因此 A3.2
  继续保持 BLOCKER，不能将本项描述为已完成。
- request-ID 审计工具新增 supplier reconciliation 摘要和
  `-require-supplier-reconciliation` 严格门禁。现有 attempt 缺少独立 supplier usage、
  cost、currency、upstream request ID 与不可变物理模型快照，特别是失败 fallback attempt
  无法按供应商发票汇总，结果会明确标记 `INCONCLUSIVE`，不会从用户 quota 反推成本。
- Claude native SSE 的 `stream_status` 新增 `terminal_event`、terminal flush 是否尝试/成功、
  handler 是否返回。继续使用服务端生成的 `X-Oneapi-Request-Id`，未引入第二套 ID；
  Claude Code 2.1.220 stream-json 不公开响应 header，CLI 侧精确关联仍是客户端 seam。

第五批组合验证为 857 项通过，聚焦 Race 验证为 43 项通过；`model` 全量 182 项、
`service` 全量 234 项通过。

## 14. BillingLedger 独立核心

- 新增独立的 durable current-state `BillingLedger`，将 wallet/subscription funding、token
  预扣和 ledger 状态放在同一数据库事务中。它支持 initial reserve、追加预扣、dispatch、
  known failure、settle、refund、reserved stale recovery 和终态清理。
- request ID replay 会校验原始身份与初始预扣额；追加预扣后重放原请求不会被误判冲突。
  settled/refunded 重放不重复改变余额。SQLite 锁竞争采用有限次完整事务重试。
- 保留现有可观察业务语义：wallet 最终结算可在 `MaxQuota` 边界内形成欠费；unlimited
  token 继续精确累计 used；playground 保留 TokenId 但完全跳过 token 额度变更；订阅
  actual 小于 reserved 时原子退回差额。
- 用户和 token quota 缓存增加短期 mutation fence，防止事务变更期间旧缓存快照重新发布。
- 文件 SQLite 关闭/重开、并发预扣和 Race 测试通过；dialect contract 已加入 CI 的
  SQLite、MySQL 8.0、PostgreSQL 15 job。本批组合测试 843 项、BillingLedger focused 5 项、
  focused Race 5 项、根模块全量 92 包 1359 项通过，`model` 全量 188 项通过；受影响包
  `go vet`、relaykit 独立构建和 `git diff --check` 均通过。

该核心尚未接入普通 relay、realtime、task submit/polling、MJ/违规扣费或 legacy
`PostConsume` 的生产路径，因此不能宣称商业计费已经具备完整崩溃恢复。下一步只迁移普通
relay，并以明确开关和停机迁移约束避免旧 batch accounting 与新 ledger 混跑；realtime、
task 与直接扣费旁路分别完成后再扩大范围。供应商发票对账和 consume log outbox 仍是
A3.2 BLOCKER。

## 15. 普通 relay 的 feature-gated BillingLedger 接入

- `BILLING_LEDGER_ENABLED` 默认关闭；开启后，OpenAI、Responses、Claude、Gemini 等普通
  同步 relay 的 `PreConsumeBilling → MarkDispatched/MarkFailed → Settle/Refund` 使用
  durable ledger。Task、Realtime、MJ、`ForcePreConsume` 和渠道测试明确保留旧路径。
- wallet/subscription preference、subscription-first/wallet-first 回退、信任额度、
  playground 和 unlimited token 语义保持不变。订阅由 ledger 事务内选择并锁定，避免先
  选择、后扣减之间的竞态；日志需要的订阅计划和用量快照继续同步到 `RelayInfo`。
- Auto 候选失败会执行 `dispatched → reserved`，下一候选发送前再次进入 dispatched；最终
  成功只按最终 actual quota 结算，已知失败退款幂等。15 分钟仍为 reserved 的记录由 master
  维护任务自动恢复，dispatched 未决记录继续 fail-closed。
- `BILLING_LEDGER_ENABLED` 与 `BATCH_UPDATE_ENABLED` 同时开启会在启动阶段直接失败，
  请求入口另有二次保护。上线前必须先停止旧实例并等待其 batch interval 完成，再以全量
  重启切换，禁止滚动混跑两种 accounting 模式。
- 新增普通 relay wallet、subscription、失败退款、候选重试、进程内状态丢失重建、维护
  恢复和模式隔离测试。受影响四包 813 项、focused Race 14 项、SQLite dialect 9 项及根
  模块 92 包 1373 项通过；全量 `go vet`、relaykit 独立构建和 diff check 通过。

本阶段只是默认关闭的可部署实现，尚未在真实网关进程上启用。实际 kill -9 恢复、真实
Redis 故障、MySQL/PostgreSQL 新增订阅选择用例的 CI 结果、供应商账单与失败 attempt 成本
仍需在开启任何商业流量前完成。

## 16. 实际进程终止、Redis 与三数据库验证

- 新增真实子进程测试：子进程在文件 SQLite 中完成 wallet/token/ledger 事务后阻塞，父进程
  使用 OS `Process.Kill` 强制终止。重启数据库后，pre-dispatch reserved 记录能精确恢复；
  dispatched 记录保持未决且不会自动退款。该场景连续运行 3 次共 9 项通过。
- 使用临时 Redis 7 容器验证真实 Lua/TTL/Hash 行为：预扣前建立的 user/token cache 被
  删除，mutation fence 阻止旧快照重新发布。模拟 Redis 断连时 settlement 在任何数据库
  变化前失败；恢复连接后同一结算重试成功且不重复扣费。CI database job 已加入 Redis 7
  服务和该 integration contract。
- 使用临时 MySQL 8.0 与 PostgreSQL 15 容器实际执行完整 dialect contract，包括订阅事务内
  选择与结算。第一次运行暴露 MySQL 1213 deadlock：两个请求竞争同一余额时，数据库会按
  设计中止一个事务。BillingLedger 现对 MySQL 1213/1205、PostgreSQL 40001/40P01 和
  SQLite busy 执行有限次完整事务重试，重新读取全部余额和状态；三数据库复测通过。

这些证据把“模型层进程崩溃”和真实缓存/数据库行为从推断提升为实际验证，但仍不是完整
HTTP 网关 kill -9 测试，也没有模拟 Redis 服务关闭后重启、consume log outbox 或供应商
发票对账。因此商业流量 gate 继续保持关闭。

本批最终回归：根模块 92 包 1376 项、BillingLedger focused Race 22 项通过；全量
`go vet`、relaykit 独立构建、JSON 证据校验与 `git diff --check` 均通过。所有临时
Redis/MySQL/PostgreSQL 测试容器已删除。

## 17. 完整网关 SIGKILL、Redis 重启与 consume-log outbox

- 新增完整 HTTP 网关进程测试：构建并启动真实 `new-api` 可执行文件，以 Bearer token
  请求 `/v1/chat/completions`，经过鉴权、渠道选择、预扣和真实 HTTP upstream dispatch。
  假上游确认收到请求并阻塞后，测试对网关执行 OS `Process.Kill`；SQLite 中 ledger 保持
  `dispatched`、预扣余额保持不变。重启真实网关后该未决请求不退款、不重发，证明
  upstream outcome 不可判定区继续 fail-closed。
- 新增 Redis 7 服务生命周期测试，不再用“替换成死客户端”模拟。测试始终复用同一个
  go-redis client/连接池，实际执行 Docker stop/start；停机期间 settlement 在数据库事务
  前失败且余额不变，服务恢复后相同结算重复调用只生效一次，并重新建立 user/token
  mutation fence。CI 使用独立命名容器执行该契约并在 `always()` 步骤清理。
- 主库新增最小 `BillingLogOutbox`，只保留 `pending/delivered` 两态。普通同步
  BillingLedger 的成功结算现在把 wallet/subscription、token、ledger、user/channel 用量统计
  和完整 consume-log 快照放进同一个主库事务。enqueue 失败会回滚整个结算；请求重放通过
  稳定 event key 去重，不重复累计余额或统计。
- 提交后立即尝试投递，master 维护任务每分钟重试 pending 项并清理七天前 delivered 项。
  当主库与日志库相同时，日志插入和 outbox 状态同事务；日志库独立时，worker 持有主库
  outbox 行锁，崩溃后按 request ID + consume type 查询并补投，避免永久丢失和重复可见日志。
  ClickHouse 仍不能提供关系库唯一约束意义上的严格 exactly-once，属于稳定键驱动的幂等
  补偿语义。

本批验证：完整网关进程 kill integration 通过；真实 Redis shutdown/restart integration
通过；outbox 原子回滚、重放去重、最终投递测试通过，并在 SQLite、MySQL 8.0、
PostgreSQL 15 的 22 项 dialect contract 中实际复测。根模块 92 包 1378 项通过，focused
Race 24 项通过；全量 `go vet`、relaykit `GOWORK=off` 独立构建和 `git diff --check` 通过。
临时 Redis 容器已删除。

商业流量 gate 仍保持关闭：供应商 invoice/失败 attempt 成本对账、Realtime/Task/MJ/违规费
迁移、ClickHouse 严格幂等以及 `QuotaData` 导出的独立崩溃窗口尚未完成。

## 18. Supplier Attempt、模型档案与效果账本

> 2026-08-15 更新：本节记录的独立 ModelProfile、probe、商用审批和版本切换流程已删除，不再代表当前实现。Auto 已回到标准渠道范式：选择现有渠道/模型、保存、运行普通渠道检测；能力、健康、延迟和候选排除由后台自动管理。

- 主库新增 `SupplierRequestAttempt`。Auto 的每个候选在 transport 前先创建 prepared 记录，
  常规 HTTP transport 在 `client.Do` 前以条件更新进入 dispatched；账本写入失败时 fail closed，
  不向供应商发送无法追踪的请求。成功、失败和 conversion-ineligible 只允许一次终态更新，
  重放相同结果幂等，冲突结果被拒绝。
- attempt 固定保存 candidate、channel、physical model、profile/price revision、入口/目标协议、
  provider/dialect、时间边界、output_started、常见供应商 request ID，以及归一化的
  input/output/reasoning/cache read/cache write 5m/1h usage。供应商成本使用非负整数 micros，
  与用户 quota 完全分离；invoice reconciliation 仅能对 supplier 终态执行一次
  `pending → matched/mismatch` 更新。失败 attempt 因此可以作为平台成本对账，不会转嫁为
  用户的第二次结算。
- 上游 request ID 现在识别 gateway、Anthropic `request-id` 和 OpenAI `x-request-id`；每次
  retry 前清空 Gin context，避免 fallback 继承前一供应商 ID。candidate/profile/physical model
  均不进入用户可见的 request-attempt JSON，继续满足模型隐藏要求。
- 新增版本化 `ModelProfile` 与 append-only `ModelProfileEvidence`。identity hash 覆盖
  provider、channel、physical model、reasoning mode、protocol 和 dialect；生命周期为
  draft → probing → eligible/quarantined，终态资格只能由 required evidence 推导。能力、
  cache/privacy、probe/conversion/pricing version 和有效期均为结构化列。
- Auto candidate 可绑定 exact `profile_id`。`AUTO_MODEL_PROFILE_GATE=off|observe|enforce`
  默认 off；enforce 时批量读取 profile，missing/ineligible/stale/mismatch 均形成独立硬拒绝
  原因，且运行时能力只采用已验证 profile，配置 JSON 不能谎报 tools/context 等能力。
  commercial status 不是 `approved`、channel type 变化或 profile 过期时均 fail closed；P-1
  可延期补资料，但 unknown 不会被误当成可商用。
- 提供 `agent-contract-v1` probe suite 与执行器，覆盖基础请求、协议转换、显式 0/false、
  SSE terminal、single/parallel tool、structured output、reasoning 和 cache。执行中断会把
  probing 恢复为 draft；证据写入和终态决定同事务。真实 provider transport prober 与
  context/output 边界探测尚未接入，不能据此把候选批量标为 eligible。
- 新增 request-ID 唯一的 `AutoRouteEvaluation`，关联确定性计划、Semantic Shadow、实际
  fallback 成功候选、attempt chain、输出状态、错误和耗时。缺 experiment/router/taxonomy
  版本时强制标为 `inconclusive`，不把不完整样本算作质量证据；物理模型细节仍只留在内部
  supplier 账本。
- 安全复核后补齐三处边界：prepared 记录不再提前填写 dispatch 时间，本地 conversion
  failure 固定为 `not_dispatched` 且不能进入 invoice 对账；AWS SDK 与讯飞直连 transport
  增加显式 dispatch hook；Auto 的 physical model、attempt/protocol conversion 元数据全部
  移入 `admin_info`，普通用户日志 API 不再依赖前端隐藏。route-ineligible fallback 以实际
  attempt 数推进，避免不消耗 RetryTimes 时重复选择同一候选。
- profile probing 增加 stale recovery，required evidence 必须覆盖 profile 有效期；配置 hash
  现在来自规范化 Auto config，而不是 request-specific rejection 结果。Supplier/Evaluation
  幂等重放改为严格字段匹配，冲突审计不会静默吞掉。

本批根模块全量 92 包 1398 项通过，受影响八包 884 项通过；新增契约定向 Race 21 项通过，
`go vet ./...`、relaykit 独立 318 项测试/vet/build、SQLite integration contract 和
`git diff --check` 均通过。一次宽范围六包 Race 运行发现 11 个既有测试失败，来源是并行
测试修改 Gin mode 与 task 全局状态；普通全量测试和本批定向 Race 均不复现，但该测试夹具
竞争需单独清理，不能把宽范围 Race 宣称为全绿。

商业流量 gate 仍关闭。下一步是把真实生产 relay probe transport、供应商 invoice importer、
工具费/失败流部分 usage 对账和 MySQL/PostgreSQL 新表 contract 跑通；P-1 Claude 商业授权按
当前决策延期处理，但在解决前不得将该订阅上游用于付费第三方流量。

## 19. Probe fencing 与效果账本统计切换

- ModelProfile probing 已补 profile 级 owner、60 秒 lease、续租与条件完成/中止。SystemTask
  的 batch lease 不再被误当作单 profile fencing；旧 worker 租约失效后无法中止新 worker，
  stale recovery 也只回收真正过期的 profile lease。
- Auto route stats 保持原管理 API 契约，分别从主库 Evaluation ledger 与日志库读取，再在
  Service 层按 request ID 合并。Evaluation 优先，旧 consume/error 日志只补迁移前历史和
  ledger 写入缺口；合并结果按时间倒序裁到 10,000 条，并显式报告 truncation。
- Evaluation 查询只投影统计字段、排除未启用 Semantic Shadow 的空 router status，并增加
  created_at 及 virtual_model+created_at 复合索引。统计不暴露 candidate、channel 或物理模型。
- 三数据库 CI 正则已加入 `TestAutoRoutingLedgerDialectContract`，避免新增 SupplierAttempt、
  ModelProfile/Evidence 和 AutoRouteEvaluation 只在 SQLite 路径被覆盖。
- Supplier reconciliation 的幂等比较不再要求调用方复用第一次 reconciled_at；相同金额、币种
  与状态的 invoice line 重跑保持幂等。完整 importer 仍需独立 invoice/line 唯一账本、严格
  request-line 匹配和 decimal/cost_nanos 精度，禁止把无 request ID 的聚合账单启发式摊销。

本批根模块全量 `go test ./...` 通过，profile fencing 与跨源 stats 定向 Race 通过，relaykit
在 `GOWORK=off` 下独立构建通过，`git diff --check` 通过。商业流量 gate 和 P-1 状态未改变。

## 20. AutoRoute 可靠性主线第一批

- ModelProfile revision 切换改为蓝绿双槽位：candidate 的 `profile_id` 保持当前 active，新增
  `pending_profile_id` 承载待 probe revision。Materialize 在事务内锁定 Auto/physical channel，
  创建 immutable draft 后以原 settings 文本做 CAS；Promote 仅接受 eligible、有效期内、商业状态
  approved 且完整能力快照匹配的 pending profile。失败不会影响当前 active，成功后 fresh-read 刷新本机缓存。
- candidate 快照补齐 reasoning mode 与 cache read/write 5m/1h，避免 materialize 丢失决定 Agent
  协议兼容性的能力。自动创建的 commercial status 固定 unknown，P-1 未完成时不能借此放行商业流量。
- Profile Probe 每个 case 增加 45 秒硬 timeout，并继续传播 batch/profile lease cancellation；取消测试
  证明阻塞 prober 会退出并将 profile 安全恢复为 draft。
- 修复 enforce profile gate 在物理渠道已删除时解引用 nil 的 panic，改为稳定的 profile mismatch /
  no eligible candidate。
- Auto fallback 候选数量与普通渠道全局 RetryTimes 解耦。默认 RetryTimes=0 时，明确可重试的 primary
  故障仍可进入 Auto fallback；规划后被禁用或删除的 target 会形成 route-ineligible、零 transport
  attempt 并继续，不再直接终止整条 route。
- Agent 三协议流式成功现在必须有协议终态：OpenAI Chat 需要 `[DONE]`，Responses 需要
  `response.completed/done`（明确 failed/incomplete/cancelled 也作为协议终态处理），Anthropic Messages
  需要 `message_stop`。裸 EOF 不再被结算为成功；首字节后异常仍禁止跨候选拼流。

本批根模块全量测试通过，关键 lease/CAS/stream termination 定向 Race 通过，relaykit 在
`GOWORK=off` 下独立全量测试与构建通过。下一可靠性批次依次处理独立首字节 deadline、Semantic
Router circuit breaker/并发隔离、Auto 专用低基数指标、kill switch 和自动停止线。

### 20.1 Deadline、Router 隔离与停止线信号

- Streaming HTTP transport 增加独立 response-header deadline，默认 60 秒。它只约束收到响应头
  之前的阶段；收到响应头后停止 timer，stream body 继续使用原取消链，并在 body close 时释放
  子 context。另增加默认 60 秒的首有效 SSE event timeout；空行/注释不能替 upstream 延长首事件
  预算，首事件后切换到原有 stream idle timeout。
- Semantic Router 改用独立 HTTP transport/连接池，不再与供应商 relay 争抢连接。增加默认 32
  并发的非阻塞 bulkhead、连续 5 次失败后打开 30 秒的 circuit breaker、单 half-open probe 和
  1,024 endpoint 状态上限；overload/open 时立即回退 deterministic shadow，不阻塞供应商请求。
- 新增 `AUTO_ROUTE_KILL_SWITCH=false` 运维总开关，触发后 fail closed，并将 planning failure 写入
  Evaluation ledger。无 Semantic Router 的确定性 Auto 也不再因空 router status 被统计查询排除。
- Auto 管理统计增加 gateway samples/success、fallback success、failure after output 和
  retry_after_output。后者从 immutable attempt chain 推导，生产停止线要求始终为 0；统计仅返回
  聚合值，不暴露 candidate、channel 或物理模型。

配置项：`RELAY_RESPONSE_HEADER_TIMEOUT`、`STREAMING_FIRST_EVENT_TIMEOUT`、
`AUTO_SEMANTIC_ROUTER_MAX_CONCURRENCY`、`AUTO_SEMANTIC_ROUTER_FAILURE_THRESHOLD`、
`AUTO_SEMANTIC_ROUTER_OPEN_SECONDS`、`AUTO_ROUTE_KILL_SWITCH`。

### 20.2 灰度 cohort 与自动停止线

- Auto channel 配置新增可选 `rollout.groups` 与 `rollout.token_ids`。空维度不限制；同时配置时
  必须全部命中。未命中请求在任何候选或 Semantic Router 调用前 fail closed，并以
  `rollout_denied` 进入 Evaluation ledger。
- Evaluation 将 `retry_after_output` 固化为独立字段。只要不可变 attempt chain 显示输出后又
  启动后续 attempt，就与 Evaluation 写入同一数据库事务触发该虚拟模型的 durable stopline。
- `AUTO_ROUTE_AUTOSTOP_ENABLED=false` 默认关闭；开启后每次规划从主库检查 stopline，多实例与
  重启后保持一致。Root 运维 API `GET /api/auto_route/safety` 和
  `POST /api/auto_route/safety/reset` 可审计和人工复位，不暴露物理模型或渠道。
- 自动停止线当前覆盖必须为零的 `retry_after_output` 硬违规，以及带最小样本量的窗口失败率和
  p99 延迟。成本偏差仍依赖供应商 invoice 数据，不能将本批描述为完整成本自动回滚系统。

### 20.3 单候选健康隔离

- 每个物理候选渠道建立持久化 circuit：连续 provider/transport failure 达阈值后打开；open
  期间在计费准备和 transport 前形成 route-ineligible、零 transport attempt，并继续下一候选。
- open 到期后使用数据库锁和 owner lease 只允许一个 half-open probe。probe 成功关闭 circuit；
  失败重新打开；过期/旧 owner 的完成结果不能覆盖新 probe，适用于多实例和重启恢复。
- request-invalid、conversion-ineligible 和内部本地错误不计入供应商失败；晚到的普通成功也不能
  错误关闭已被其他请求打开的 circuit。
- Root 运维 API 增加候选状态查看与人工复位：`GET /api/auto_route/safety/candidates`、
  `POST /api/auto_route/safety/candidates/reset`。
- 默认参数：连续失败 3 次、open 30 秒、half-open lease 30 秒。窗口停止线默认 5 分钟、最少
  100 样本、失败率 10%、p99 120 秒；只有 `AUTO_ROUTE_AUTOSTOP_ENABLED=true` 时窗口阈值生效。

### 21. 可用性与效率热路径修正

- Semantic Router Shadow 改为与 supplier 请求并行执行。确定性计划完成后立即进入候选请求，不再
  等待 Router 的 400ms timeout；Router 仍受原 bulkhead、circuit 和 request cancellation 约束。
  Evaluation 在请求完成时非阻塞读取结果，未完成标记为 `pending`，不会反向延迟用户响应。
- `AUTO_CANDIDATE_HEALTH_ENABLED=false` 与 `AUTO_SUPPLIER_ATTEMPT_LEDGER_ENABLED=false` 默认关闭，
  当前可用性/效率测评不再为每个 attempt 增加候选健康和供应商明细账本事务。开启商业化运维 Gate
  时可分别启用，durable billing ledger 本身不受影响。
- 路由硬约束补齐 cache read、ephemeral 5m write、ephemeral 1h write。能力同时来自 candidate
  配置与 enforce profile；不支持的候选在 transport 前排除。原 relayconvert preflight 仍负责验证
  cache_control / prompt_cache_* 在协议转换中的 preserve/drop/reject 语义。
- 上下文边界继续使用 `input_tokens + requested_max_output <= context_window`，并新增组合超限回归；
  tools、parallel tools、structured output、reasoning、streaming、privacy 与协议兼容约束保持不变。
- Apple M3 Max / darwin arm64 上，64 候选确定性 planner 五次基准为 8.49–8.67 µs/op、
  28,336 B/op、72 allocs/op。该结果只覆盖纯 planner；完整网关 TTFT 与真实 Agent 可用性仍需下一步
  对照执行，不能用微基准替代端到端结论。
- Client E2E harness 升级为 v2，区分 response headers、first byte/TTFT 与完整 duration，并记录
  request/response bytes 及 cache read/create token。默认矩阵新增三协议显式缓存和 64 KiB 合成上下文；
  合成内容不会写入结果。当前本机 new-api 可访问，但未配置 `NEW_API_E2E_TOKEN`，因此本批只完成
  harness/契约测试，真实 fixed-vs-Auto 对照仍为 BLOCKED，不能伪造在线结果。

### 22. 动态候选池与虚拟模型契约覆盖

- 首批 Sonnet 5、Opus 4.8、Opus 4.6、DeepSeek V4 Flash 明确降级为测试样本，不构成生产拓扑；
  Auto 候选池由配置驱动，可在 1–64 个候选内增删、替换或调整排序，公共模型名和路由实现不变。
- `contract.minimum_ready_candidates` 在存在虚拟模型契约时默认归一化为 1；运营方可提高到 2 或更多，
  作为每类请求都必须保留的可用候选下限。
- 保存配置时不再只比较最低副本数和候选总数。现在会对契约公开的 thinking × effort 请求形态逐一
  检查 context/output、tools、parallel tools、structured output、streaming、cache 和 reasoning 覆盖，
  覆盖数不足时拒绝保存，避免在客户请求到达后才发现契约不可兑现。
- 运行时仍以真实渠道状态、profile、协议转换兼容性、健康 circuit 和请求大小重新过滤，并对过滤后的
  ready candidates 执行同一最低副本门槛；保存时的静态覆盖不能替代运行时健康判断。
- 新增 1、4、6、12 候选池回归，候选使用任意模型名，验证扩缩容和模型替换不依赖首批四个模型。

本批验证：relaykit DTO 100 tests 通过，根模块 routeplan/service/controller/model 710 tests 通过；
relaykit `GOWORK=off` 独立构建、根模块构建、定向 `go vet` 和 `git diff --check` 均通过。

### 23. 动态 Profile Probe 与真实 Agent 契约基线

- Profile probe suite 升级为 `agent-contract-v2`，探测项由 Profile 声明动态生成，不依赖供应商、
  模型名称或固定候选数量。固定必测项为基础请求、协议转换、显式 `0/false` 和输出上限；stream、
  single/parallel tool、tool continuation、structured output、cache read/write、thinking on/off 及每个
  effort 档位仅在候选声明相应能力时加入 required cases。
- thinking variant 被明确区分：`off` Profile 即使不声明 reasoning output，也必须证明禁用请求可用；
  `on` Profile 必须提供 reasoning token 或协议中的 reasoning/thinking 证据。每个 effort 档位使用独立
  probe case，不能用一个笼统 reasoning 请求替代。
- 新增协议原生 Probe Request 构造模块，支持 Anthropic Messages、OpenAI Chat Completions 和 OpenAI
  Responses。构造结果携带响应断言：最少 tool call 数、结构化 JSON、thinking 证据、cache-read usage、
  stream 终态及 cache-read 的两次执行要求。工具续接 fixture 同时覆盖 Claude tool_use/tool_result、
  Chat tool_calls/tool 以及 Responses function_call/function_call_output；Chat fixture 保留
  `reasoning_content`，用于验证 DeepSeek 类 Agent continuation。
- 新增 gateway executor adapter，复用真实渠道的映射、转换、transport、响应适配和 usage 路径；
  Profile probe 不向系统日志写响应正文，失败返回 fail evidence，不能晋升。
- 使用本地 `coding-auto` 专用 Token 完成 21 个真实 E2E 场景：三种协议各 7/7，总计 21/21；覆盖
  text/stream、single/parallel tools、tool continuation、显式缓存以及 64 KiB 上下文。平均 TTFT
  8,337 ms，最大 TTFT 42,309 ms；平均总时延 8,414 ms，最大 42,310 ms。功能基线通过，但该延迟
  尚不能视为效率达标。
- 本轮 21 个 Auto 请求的管理员审计均显示 `selected_candidate=sonnet5`。因此它只证明虚拟模型默认
  路径和三协议转换可用，不能外推为其余三个物理模型通过。其余候选必须由新增的 direct Profile
  executor 分别探测，生成各自不可变证据后才可进入候选池。

本批新增/调整的定向 Probe 测试 25 tests 通过；随后 routeplan/service/controller/model 731 tests、
根模块构建和定向 `go vet` 通过。商业授权状态和 Profile promotion gate 未放宽。

### 24. Semantic Router 与网关的职责拆分

- Semantic Router 负责从请求内容提取任务意图、领域和复杂度等语义类别，并输出置信度；它可以参与
  shadow 对照和离线评测，但不直接获得渠道凭据，也不决定计费或调用哪个供应商。
- 每个 Auto candidate 可配置最多 16 个 `semantic_categories`。类别在保存时统一为小写并拒绝重复；
  候选数量和模型名称仍完全由配置决定，不与首批四个测试模型绑定。
- Semantic Shadow 的 category 只映射到已经通过协议、上下文、工具、缓存、thinking/effort、隐私、
  Profile 和健康检查的候选；多个候选命中时保持确定性计划顺序。这样 Router 无法绕过任何硬约束。
- v0.3 返回的 `recommended_model` 暂时保留为兼容回退，新的稳定接口以业务类别而非物理模型名耦合。
  当前仍为 shadow，尚未改变生产执行顺序。
- new-api 继续负责虚拟模型完整契约、协议转换、缓存与会话连续性、运行时健康/容量、retry 边界、
  幂等计费和物理模型隐藏。上述职责不能下放给语义分类器。

本批新增 category-to-eligible-pool 回归与配置归一化测试；routeplan/service/controller/model 732 tests、
relaykit DTO 测试和独立构建、前端 typecheck、`git diff --check` 均通过。

### 25. Semantic Shadow 决策证据

- vLLM v0.3 `/api/v1/classify/intent` 返回的 `routing_decision`、
  `decision_result.decision_name/matched_rules` 和 `matched_signals` 已进入 Shadow。管理员日志现在可查看
  decision、首个 complexity、信号类型/名称、命中规则和可选 replay ID；Prompt、渠道与物理模型仍不进入
  这些字段。
- 信号最多保存 64 个、命中规则最多 32 个、单值最多 128 bytes；超限元数据被丢弃，Router 不能用合法
  1 MiB 响应制造无界日志和数据库增长。
- 并行 Router 在日志生成时已完成则写入完整 Shadow；仍运行时明确记录 `pending`，不会等待它或增加客户
  TTFT。不可用、低置信度和类别未命中仍走确定性基线。
- Evaluation ledger 新增 decision、complexity、signals、matched rules 与 replay ID，保持 request-ID 幂等
  冲突检测；字段采用跨 SQLite/MySQL/PostgreSQL 的普通 varchar/text，不依赖 JSON 数据库类型。
- 官方 v0.3 classify 响应没有暴露 modelRef 的 thinking/effort，也不会自行创建 Router Replay。当前实现
  不根据 complexity 猜测 thinking/effort；只有收到明确 `x-vsr-replay-id` 才记录 replay ID。下一阶段需要
  版本化 advice 接口，不能把不存在的字段伪装成已经接入。

本批 routeplan/service/controller/model 735 tests、SQLite integration dialect contract、根模块 build/vet、
前端 typecheck、涉及文件 lint/format、七语言 i18n sync 与 `git diff --check` 均通过。

### 26. RouterAdvice v1 显式映射

- Auto Semantic Router 配置新增 `advice_version: decision-map-v1` 与 `decision_advice`。VSR 继续输出自己的
  decision；new-api 通过管理员显式配置将其映射为 candidate category、thinking mode 和 effort，不从
  complexity 或 decision 名称猜测参数，也不要求 fork VSR。
- 保存配置时统一 decision/category/thinking/effort 大小写，拒绝重复 decision、未知版本、空 advice、
  不存在的 category、虚拟模型契约之外的 thinking/effort，以及没有相应能力候选的映射。
- 运行时 advice category 只能选择本次请求已经通过硬门禁的 target，并再次检查 reasoning、thinking
  variant 和 effort 能力；旧 `recommended_model` 兼容回退也不能绕过这些检查。
- Advice version/category/thinking/effort 已进入管理员日志和不可变 Evaluation ledger，并在七语言管理
  界面展示。本阶段仍为 Shadow：不会改写客户显式参数、不会改变 supplier request，也不会接管计费。

本批 relaykit DTO 108 tests 与独立构建、routeplan/service/controller/model 736 tests、SQLite integration
dialect contract、根模块 build/vet、Auto channel 前端 3 tests、typecheck、涉及文件 lint/format、七语言
i18n sync 和 `git diff --check` 均通过。

### 27. RouterAdvice 聚合可用性指标

- `/api/log/auto_route/stat` 的不可变 Evaluation ledger 聚合新增 `advice`，分别按虚拟模型、decision、
  thinking mode 和 effort 输出；结果不包含 candidate、channel ID 或物理模型名。
- `coverage_rate` 统计可接受 Router decision 中有显式 `decision-map-v1` 映射的比例；
  `executable_rate` 统计已覆盖建议中确实存在满足能力门禁候选的比例。`unknown_model` 会进入覆盖率分母，
  从而直接暴露“有建议但当前候选池无法执行”的配置缺口。
- 对可执行建议额外统计网关成功率，以及请求成功时实际路由与建议路由的一致率。后者只比较不可变账本中的
  内部标识并输出计数/比例，不向统计 API 返回标识本身。
- 网关成功率是稳定性指标，不等价于模型回答质量，也不能被解释为 RouterAdvice 的因果效果。质量效果仍需
  后续接入公开基准和抽样评审标签；在此之前不以该指标自动切换生产流量。
- decision 聚合键最多 256 个，历史配置或异常 Router 产生的额外键归入 `__other__`，避免统计响应出现
  无界基数。已有 decision 但没有 advice 字段的旧记录继续作为未覆盖样本兼容聚合。

本批根模块全量 tests/build/vet、RouterAdvice 统计 race tests、relaykit `GOWORK=off` 独立构建和
`git diff --check` 均通过。全量 service race 暴露两个既有问题：logger 全局状态并发访问，以及视频任务测试
并发读取被 GORM 更新的 Task；均不在本批统计路径，已单独记录，不能把全量 race 宣称为通过。

### 28. RouterAdvice Active 与 Shadow

- Semantic Router 配置使用 `mode: active|shadow`，默认 `active`。Active 必须配置 `decision-map-v1`、至少一个
  decision advice，并为每条 advice 显式指定 candidate category，不能用 Router 返回的物理模型名直接接管请求。
- Active 对每个请求同步分析和选模；Shadow 只用于新分类器或新策略的旁路评估。Router 不可用或建议不可执行时，
  保留已经完成硬约束过滤的确定性计划，不能绕过协议、上下文、工具、缓存、隐私、Profile 或健康门禁。
- Router policy hash 包含虚拟模型契约、候选池、URL、timeout、confidence、prompt disclosure 和 decision map，
  但排除 `mode`。因此 Active 与 Shadow 的策略证据可比较；改变候选、映射或 Router 地址会形成新的证据集。
- 接管只会重排已经通过协议、上下文、工具、缓存、隐私、Profile 与健康门禁的候选。建议的 thinking/effort
  只填充客户未显式指定的控制；冲突时保留客户参数和确定性计划。过滤后的候选不足虚拟模型
  `minimum_ready_candidates` 时同样不接管。
- `advice_applied` 与原因进入管理员日志和 Evaluation ledger；聚合 API 新增 applied 数、接管率、接管流量
  网关样本与成功率，仍不返回物理模型或渠道标识。
- Root 管理员可调用
  `GET /api/auto_route/safety/semantic/readiness?channel_id=<id>&model_name=<virtual-model>` 查看策略证据与运行状态。
  报告分别返回策略证据、Router 实时健康、自动止损、全局 kill switch、当前阈值与稳定 reason code；只含
  聚合指标和 policy hash，不泄露 Router URL、物理候选或渠道凭据。

本批根模块全量 tests/build/vet、Active/Shadow 与聚合定向 race tests、relaykit 全量 tests 与 `GOWORK=off`
独立构建、Auto 前端测试与 typecheck、涉及文件 oxlint/oxfmt、七语言 i18n sync 和 `git diff --check`
均通过。仓库级前端 lint 仍有本批之外的既有错误，因此这里只声明涉及文件通过。

### 29. Active 客户侧效率与 Agent 请求观测

- Evaluation ledger 新增 nullable `first_response_ms`。仅流式请求确实写出首响应时记录，非流式、未输出和旧记录
  保持 NULL；不会把未知 TTFT 伪造成 0。已有 `duration_ms` 明确作为从网关请求起点计算的总 elapsed。
- Semantic readiness 的 `operational` 同时返回实际应用 RouterAdvice 的 Applied cohort 和同 policy 的 Shadow/确定性
  Control cohort：网关成功率、总耗时 p50/p95/p99、TTFT p50/p95/p99、fallback、additional attempts、
  transport retry，以及工具和结构化输出请求的网关成功率。工具与结构化 cohort 可以重叠。
- `AttemptCount > 1` 不再被含混地称为“供应商重试”：成功 attempt index 大于 0 是 fallback，额外候选 attempt
  单独计数；只有单个 attempt 的 `transport_calls > 1` 才计入 transport retry。
- Readiness 查询现在先在数据库按 virtual model 与 Router policy hash 过滤，再应用 10,000 行上限；旧 policy
  的高流量记录不会把当前 policy 证据挤出查询窗口。查询继续使用 GORM 参数化条件，兼容 SQLite/MySQL/PostgreSQL。
- 当前账本只能证明工具/结构化请求的网关结果，不能证明工具语义正确或 schema 内容正确。成本与 cache usage
  在下一批按 request ID 接入；证据不足时仍必须返回 `partial`/`inconclusive`，暂不进入自动停止线。

### 30. Request-ID 收费、供应商成本与缓存证据

- Readiness 以当前 policy 的 Evaluation request ID 为集合，在主库分批读取 BillingLedger、SupplierRequestAttempt
  和 BillingLogOutbox，并在 Go 内关联；不执行跨主库/日志库 JOIN，也不依赖数据库 JSON 运算。
- Customer charge 只读取 `BillingLedger.status=settled` 的 `actual_quota`，单独报告 settled coverage 和 quota 总量。
  它是客户最终收费，不是 USD，也不会被当作供应商成本或毛利。
- Supplier cost 汇总请求所有已发出的 attempt，包括失败但可能产生费用的 attempt。只有每个 dispatched attempt 都是
  matched/mismatch reconciliation 且具有时间、三位币种时，该 request 才计入 fully reconciled；不同币种分别汇总，
  mismatch 单独计数。缺失、pending、溢出或异常值不会当作零成本。
- Cache usage 优先读取与结算同事务写入的 BillingLogOutbox，pending/delivered 都代表同一快照。只有已知的 upstream、
  OpenAI、Anthropic、Gemini 非 estimated billing usage 计入 authoritative samples；local/estimated 单独计数，未知路径拒绝。
  `cache_read_tokens > 0` 才定义为 hit；
  write token 按 5m/1h split → normalized total → creation fallback 的顺序读取，避免重复相加。
- Applied 与 Control 分别返回 customer charge、supplier cost 和 cache coverage；总 `cost_status` 只代表供应商成本证据，
  不会用客户 quota 代替。当前生产代码尚无供应商 invoice reconciliation 写入调用方，因此真实流量成本状态预计仍为
  `inconclusive`，这是数据缺口的正确呈现，不是免费。

### 31. 上下文、输出利用率与 Router critical path

- Readiness 的 Applied/Control cohort 新增 `router_efficiency`。所有 accepted advice 都统计 Router classifier latency；只有
  readiness-approved Canary 同步接管请求进入 critical-path latency。Shadow 分类与供应商请求并行，critical-path samples
  必须为零，不能把 Router 服务耗时伪称为客户等待时间。
- 同步 Canary 同时输出 Router critical-path latency 占 gateway elapsed 的均值。Router latency 为负、超过非零 gateway
  elapsed 或其他不可能组合会进入 anomaly，不能污染 share 分母。
- `context_efficiency` 使用公开虚拟模型 contract 的 context window。每个请求统计 `estimated input + requested output` 预留，
  输出峰值预留量、峰值利用率、达到 90% 的请求数，以及任何预留越界。
- 实际 input/output 只接受已知的非 estimated upstream usage。显式 `input_tokens_total` 优先；Anthropic semantic 按 uncached
  prompt + cache read + cache write 重建实际 input，其他协议使用归一化 prompt tokens，避免跨协议重复计算 cache。
- 输出实际 context/output 利用率、可信/estimated coverage，以及 context window 和 requested max output violation。证据不全
  保持 `partial`/`inconclusive`；这些 violation 是观测到的契约问题，不会因为 coverage 状态而被隐藏。
- 本批新增/更新的 service contract tests 覆盖显式 normalized input、Anthropic cache 重建、Shadow/Canary critical-path
  区分、上下文与输出越界、unknown usage path 和聚合溢出。根模块 `go test ./...` 为 92 个包、1502 项通过，定向
  race、`go vet ./...`、根模块 build、relaykit `GOWORK=off go build ./...` 与 `git diff --check` 均通过。

### 32. Agent 请求多维 Applied/Control 分段

- Readiness `operational.segments` 按六个固定维度拆分：effective thinking、effective effort、ingress protocol、tools、
  structured output 和 cache requirement。每条请求在每个维度只进入一个互斥 value，因此同一 dimension 内样本可加总，
  不会因同时启用多个能力而重复计数。
- 每个 segment 独立返回 Applied/Control 的 samples、gateway success、p50/p95 gateway elapsed、p50/p95 TTFT、fallback
  和 transport retry。没有 TTFT 的非流式/无首包请求不会进入 TTFT 分母。
- thinking、effort 和 ingress protocol 均使用 allowlist；未知值归并为 `other`，旧记录缺值归并为 `unspecified`。工具、
  structured output 使用 required/not_required，cache 使用 none/read/write_5m/write_1h/write_5m_1h。报告不会把任意请求值、
  candidate、物理模型、渠道或 request ID 变成维度。
- Evaluation stats 的既有窄投影增加 `ingress_protocol`，仍使用固定列、GORM 参数化过滤和当前 policy-before-LIMIT 查询，
  不新增表或迁移。
