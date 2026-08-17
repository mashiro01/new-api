# 商业 Auto 路由下一阶段方向调研

日期：2026-08-13  
资料范围：只使用 vLLM Semantic Router、OpenRouter、Anthropic、OpenAI、OpenTelemetry 的官方文档或官方仓库；所有网页均于 2026-08-13 访问。

## 结论

当前不应继续堆路由规则，也不应让 Semantic Router 立刻接管生产选择。仓库已经完成普通同步 relay 的确定性 Auto、协议转换、输出后禁止重试、durable BillingLedger、真实网关 SIGKILL、Redis 重启和 consume-log outbox；现在的主要风险已经从“请求能否转发”转为“路由是否真的更好、每次上游尝试到底花了多少钱、长会话切换是否破坏缓存、如何安全放量”。

建议按以下优先级推进：

1. **P-1：立即替换 Claude subscription 上游。** 它不能用于把第三方商业流量路由到订阅额度；这是高于代码完成度的上线 blocker。
2. **P0：上游 attempt 成本账本与供应商对账。** 这是商业收费的硬门槛。
3. **P0（可并行）：版本化模型档案、真实 capability probes、效果账本。** 这是新增或替换模型仍然安全的基础。
4. **P1：面向 Agent 会话的模型/渠道亲和与缓存测量。** 在路由目标里显式优化整段会话，而不是逐请求贪心。
5. **P1：用真实编码 Agent 结果训练和校准路由。** vLLM Semantic Router 保持分类/重排组件，new-api 继续掌握硬过滤、协议、计费和最终放行。
6. **P2：Shadow → 受限确定性 Auto → 1% Semantic canary → 5% → 25% 的逐级 rollout。** 任一阶段没有质量、成本或延迟收益就停止。

换句话说，下一批最值得写的代码不是新的分类器，而是 `attempt ledger + model profile/probe + evaluation ledger`。三者建立后，路由才不是黑盒。

## 最高优先级商业合规 blocker

Anthropic 在 2026-05-19 发布的官方说明中明确区分 subscription 和 API：Free/Pro/Max/Team/Enterprise 的订阅额度仅供订阅者以及 Claude 原生应用、Claude Code 的普通使用；构建给他人使用的产品、应用或工具，应使用 Claude Console API key 或受支持的云提供商。把第三方流量路由到 subscription limits 被明确禁止。[Anthropic：Log in to your Claude account](https://support.claude.com/en/articles/13189465-log-in-to-your-claude-account)

因此，此前用于测试的 Claude subscription 地址只能保留为隔离研发证据，不能成为对外收费 API 的生产上游。如果该地址底层确为订阅 OAuth/额度转发，则必须在任何商业 canary 前完成：

- 换成 Claude Console 商业 API key，或 AWS Bedrock / Google Vertex 等受支持云商；
- 单独建立生产 workspace/API key、额度、账单和 Usage & Cost API 对账；
- 禁止生产 fallback 回到 subscription 渠道；
- 对现有测试凭证执行轮换并确认日志、配置和产物无残留。

在此项完成前，结论不是“可以小流量试收费”，而是**只能继续本地/隔离 Shadow 与工程验证**。

## 一手资料给出的约束

### 1. Semantic Router 是决策组件，不是商业网关的事实来源

vLLM Semantic Router 官方定位是基于复杂度、任务和工具语义，在预定义模型池中选择模型；它还提供 `/api/v1/eval` 查看命中的 signals、置信度和 routing decision，以及 model cards、Prometheus、Jaeger 和 router replay。[官方仓库](https://github.com/vllm-project/semantic-router)、[官方 CLI/运行时说明](https://github.com/vllm-project/semantic-router/blob/main/src/vllm-sr/README.md)

2026-06-05 发布的 v0.3 Themis 将决策流程扩展为 Signals → Projections → Decisions → Algorithms → Models，并把 session-aware agentic routing、tool-loop lock、provider-state portability、switch economics、prefix locality、replay 和协议 translation loss 纳入正式能力面。[v0.3 Themis release](https://vllm.ai/blog/2026-06-05-v0.3-vllm-sr-themis-release)、[v0.3 configuration](https://vllm-sr.ai/docs/installation/configuration/)

官方模型评测流程会用 MMLU-Pro/ARC 生成按领域的 `model_scores`，并明确称生成配置只是 evaluation scaffold，生产部署仍需审查 provider、backend、价格和策略配置。[Model Performance Evaluation](https://vllm-sr.ai/docs/training/model-performance-eval/)

因此：

- 继续采用 vLLM Semantic Router，但只让它在 new-api 已经完成协议、能力、隐私、额度硬过滤的候选集合内给出建议或重排。
- 不把 Router 的 model card、分类置信度或 MMLU 分数直接当成可售能力或 Agent 成功率。
- new-api 保存最终决策、候选快照、Router 版本/config hash 和每次 attempt；Router 挂掉、超时、返回未知模型时回退确定性顺序。
- 当前 new-api Shadow 仍调用 `/api/v1/classify/intent`。下一步应增加对 v0.3 `/api/v1/eval` 的 multi-turn/full-policy contract probe，并在验证响应 schema、信号、decision、algorithm、模型、plugin 和 config version 都可稳定审计后再迁移 Shadow。官方 `eval --messages` 支持多轮输入，但不能据此假定服务端已经替我们保存完整 session state；跨 turn state、tool-loop lock、provider state 和 replay 都必须单独探测。

### 2. 模型档案必须是“声明 + 实测”，且必须版本化

OpenRouter 的官方 Models API 展示了可自动同步的静态字段：canonical model、输入/输出模态、context length、最大输出、supported parameters、价格、缓存读写价格、过期日期等。[Models API](https://openrouter.ai/docs/api/api-reference/models/get-models)、[Models 字段说明](https://openrouter.ai/docs/guides/overview/models)

其 provider routing 还提供 `require_parameters`，用于只选择支持请求参数的 provider。这说明“模型支持 tools”并不等于某个渠道、协议和请求形态都支持；参数兼容必须落到具体 endpoint/provider。[Provider routing](https://openrouter.ai/docs/guides/routing/provider-selection)

建议模型档案的稳定主键至少包含：

`provider + channel + physical_model_snapshot + reasoning_mode + protocol`。

每个版本记录：

- Chat / Responses / Messages 方言和转换路径；
- context、max output、stream、tools、parallel tools、tool continuation、structured output/JSON Schema；
- reasoning 模式及 usage 字段；
- prompt cache 的启用方式、最小长度、TTL、读写价格和 usage 映射；
- 输入/输出价格、额外工具费、地区、数据保留、额度和生效时间；
- 官方声明来源、抓取时间、probe 时间、probe 结果和失效原因。

官方声明只能生成 `declared` 状态。候选进入 Auto 前必须通过真实、低成本、确定性的 capability probes：三协议基础文本、SSE 完整终止、单/并行工具、工具结果续传、JSON Schema、显式零值、上下文/输出边界、cache write/read。声明和实测冲突时以实测为门禁，并把候选标记为 `quarantined`，而不是在请求现场试错。

### 3. 效果评测应测完整 Agent outcome，而非只测分类标签

官方 Semantic Router 评测能回答“prompt 被分到了哪个领域”和“各模型在 MMLU 类别中的分数”，但我们的商业目标是 Claude Code、Codex、OpenCode 的编码与 Agent 请求。分类准确并不自动等于工具闭环、补丁正确、测试通过或更低成本。

建议建立两层评测：

1. **Router 层：** intended bucket、实际 decision、confidence、hard-filter violations、接受率、ECE/Brier、分类延迟。
2. **Execution 层：** 同一任务对多个合格候选做反事实执行，记录测试是否通过、工具闭环、schema、人工复核、总 turns、TTFT/TPOT、总时延、cache、用户收入和供应商成本。

只用 execution 证据形成模型在 `quick edit / general coding / code review / complex agent / formal reasoning` 及 `tool loop / long context / cache sensitive / protocol conversion / failure` 交叉桶中的评级。每次模型、reasoning mode、系统提示、工具集或协议转换发生变化，都产生新 profile/eval version，旧成绩不自动继承。

vLLM 官方评测生成的 model scores 可以作为冷启动先验，不作为生产验收结果。[Model Performance Evaluation](https://vllm-sr.ai/docs/training/model-performance-eval/)

### 4. 失败 attempt 可能产生真实供应商成本，不能只记录最终响应

OpenRouter 官方错误文档明确指出，即使没有输出内容，上游有时仍可能收取 prompt processing 成本；流式请求在 HTTP 200 后仍可能出现错误，首 token 之后不能透明切换 provider。[Errors and Debugging](https://openrouter.ai/docs/api/reference/errors-and-debugging)

OpenRouter 的 fallback 文档说明用户请求按最终使用的模型定价，但 generation metadata 同时暴露实际 provider、upstream ID、tokens、total cost 和 upstream inference cost。这证明“用户定价”和“内部供应商成本”应是两套独立账本。[Model fallbacks](https://openrouter.ai/docs/guides/routing/model-fallbacks)、[Generation metadata API](https://openrouter.ai/docs/api/api-reference/generations/get-generation)

Anthropic 官方 Usage & Cost API 用于准确 usage tracking 和财务对账，可按 API key、workspace、model、service tier、context window 等聚合；token 类型包含未缓存输入、5 分钟/1 小时 cache write、cache read 和 output。[Usage and Cost API](https://platform.claude.com/docs/en/manage-claude/usage-cost-api)、[Cost report reference](https://platform.claude.com/docs/en/api/admin/cost_report)

因此每次实际发往上游的 attempt 都要创建不可变记录：

- request ID、attempt index、候选/渠道/profile version、协议转换 version；
- dispatch 时间、首字节/首 token/终止时间、是否产生客户端可见输出；
- provider request/upstream ID、HTTP/原生错误、可否安全 fallback；
- input/output/reasoning/cache-write-5m/cache-write-1h/cache-read/tool usage；
- estimated supplier cost、最终 reconciled cost、currency、price version、reconciliation status。

商业策略建议：用户仍只按公开 Auto 产品的成功结果计费；失败 attempt 的供应商成本先由平台承担并进入毛利和路由风险分数，除非产品条款明确设计了请求费。任何缺少 usage 或 invoice 证据的 attempt 都标记 `unknown`，不能用最终成功模型的 token 反推，也不能重复向用户收费。

对账采用两级：请求级优先使用 provider/upstream ID 和 provider 返回的 usage/cost；每日用 Anthropic/OpenAI 管理 API或聚合账单按独立 workspace/API key/model/time bucket 做守恒校验。聚合差额超过阈值时自动隔离渠道或触发 Semantic Active 止损。

### 5. Agent 会话必须保持“模型 + provider/channel”亲和

OpenRouter Auto Router 官方实现会话粘性：显式 `session_id` 在第一次成功响应后即固定模型和 provider；无显式 ID 时才从开场消息派生；连续成功会刷新 5 分钟 inactivity TTL，失败不更新粘性状态。[Auto Router session stickiness](https://openrouter.ai/docs/guides/routing/routers/auto-router)

OpenRouter 的 prompt caching 文档进一步说明，粘性粒度是 account + model + conversation；使用 router model 时同时固定 resolved model 和 provider，provider 不可用才 fallback。[Prompt caching and provider stickiness](https://openrouter.ai/docs/guides/best-practices/prompt-caching)

这对 Agent 很重要，因为缓存不是跨模型、跨 provider 的通用资产：

- Anthropic 缓存的是 `tools → system → messages` 的完整前缀，默认 5 分钟，可选 1 小时；usage 必须按 `cache_read_input_tokens + cache_creation_input_tokens + input_tokens` 计算总输入。[Anthropic prompt caching](https://platform.claude.com/docs/en/build-with-claude/prompt-caching)
- OpenAI 对合格请求自动缓存精确 prompt prefix，并通过 `cached_tokens`（新模型还包括 `cache_write_tokens`）暴露效果；`prompt_cache_key` 用于把相似请求稳定路由到缓存所在机器。[OpenAI prompt caching](https://developers.openai.com/api/docs/guides/prompt-caching)、[Responses API fields](https://platform.openai.com/docs/api-reference/responses-streaming/response/refusal/delta?lang=curl)

建议 new-api 接受 `x-session-id` 和协议原生 session/conversation 标识，但内部仅保存 `HMAC(tenant, public_auto_model, client_session_id)`，不保存原始 ID。亲和记录保存 resolved profile + channel，TTL 从 5 分钟起步并允许按模型档案调整：

- 首次成功才建立；成功续期；失败不覆盖；
- 原候选健康且仍满足硬能力时优先复用；
- 只有连接前/首输出前的已知失败才允许 fallback，并重新建立亲和；
- 模型退役、能力 probe 失败、价格/隐私策略变化或上下文超限时显式失效；
- 记录 cache creation/read、命中率、节省成本和因切换损失的缓存价值。

路由目标应从“这一请求最便宜”升级为“整段会话预期总成本最低且成功率达标”。否则便宜模型切换造成的 cache miss、重复长上下文和 Agent 行为漂移会反而更贵。

### 6. 可观测性要围绕 attempt 和 conversation，而非记录原始 Prompt

OpenTelemetry GenAI semantic conventions 已定义 conversation ID、request/response model、provider、输入/输出/reasoning/cache creation/cache read usage 等属性，同时明确 prompt、system instruction、tool arguments/results 可能包含敏感内容。[GenAI attributes](https://opentelemetry.io/docs/specs/semconv/registry/attributes/gen-ai/)

建议复用其命名映射指标，但当前 GenAI conventions 仍处于 development/migration 状态，不把它当数据库 schema。默认只记录哈希/枚举/计数和版本，不记录原始 prompt、system prompt、tool 参数或结果；需要 replay 时进入单独审批、短保留期和严格访问控制的实验存储。

## 推荐实施顺序

### 阶段 0：替换不可商用上游（立即，P-1）

- 用 Claude Console API 或受支持云商替换 subscription/OAuth 转发渠道。
- 创建生产专用 workspace、API key 和财务对账权限；开发、评测、生产完全隔离。
- 在渠道资格门禁中记录 `commercial_use_allowed` 及证据版本，缺失时不得进入商业 Auto。

完成定义：生产候选中不存在 subscription-backed Claude 渠道，供应商条款、凭证、账单和对账链均适用于向第三方提供收费服务。

### 阶段 A：商业证据底座（下一批，P0）

可并行三条线：

1. **Attempt ledger 与 reconciliation worker**
   - 把现有 request attempt 审计升级为持久、不可变、逐上游 dispatch 的成本记录。
   - 接入最终 usage、mid-stream error、unknown outcome 和供应商 request ID。
   - 建 provider reconciliation adapter；先实现当前 Claude/DeepSeek 渠道，再扩展。
   - 管理端展示 user charge、estimated supplier cost、reconciled supplier cost、gross margin 和 unknown exposure。

2. **Model profile registry 与 capability probe runner**
   - profile 为版本化快照，不覆盖历史版本。
   - 新模型先 `draft → probing → eligible`；probe 或价格/隐私校验失败进入 `quarantined`。
   - Auto 候选只能引用 eligible profile version。

3. **Evaluation ledger**
   - 把现有 client E2E、holdout、Router shadow 和 attempt/outcome 串到同一 experiment ID。
   - 为 v0.3 `/api/v1/eval` 增加 multi-turn/full-policy contract probe，验证后再替代现有 `/api/v1/classify/intent` Shadow。
   - 固化 candidate/profile/router/harness/data hash；缺任何版本字段判 INCONCLUSIVE。
   - 先形成当前四个候选的可比较基线，再允许添加更多模型。

完成定义：任一成功、已知失败、取消、mid-stream failure 和 fallback 请求，都能从 customer request 追到每个 supplier attempt、最终用户收费和日账单差异；任一候选都能回答“为什么有资格服务这类请求”。

### 阶段 B：会话亲和与真实 Agent 评测（P1）

- 实现租户隔离的 session affinity，覆盖 Claude Code、Codex、OpenCode 的 resume、compaction、tool loop 和 previous response 语义。
- 对相同任务执行 deterministic baseline 与候选反事实运行，统计任务成功、缓存命中、总成本和延迟。
- 生成新的 calibration v2；冻结 Router/config 后再生成 untouched holdout v2。当前 holdout v1 继续保留，不通过降低阈值“修好”。
- 仅在每个目标桶样本量和置信区间达到预先声明要求后更新 production model scores。

完成定义：Semantic 建议相对确定性 baseline 在任务成功率上满足预设 non-inferiority，并在成本或延迟至少一项产生可重复收益；模型切换造成的 cache 损失已进入评估。

### 阶段 C：生产 rollout（P2）

1. **Shadow：** 100% 记录建议，0% 改变执行；持续验证未知候选、硬能力违规、Router 超时和隐私策略均为零或在停止线内。
2. **受限 deterministic Auto：** 仅白名单 token/group，Semantic 不改顺序，验证真实账务与 session affinity。
3. **1% Semantic canary：** 以 tenant/token 一致哈希分桶，保留固定 control；禁止逐请求随机分流导致同一会话跨组。
4. **5% → 25%：** 每级至少完成一个完整业务周期和供应商账单对账后再升级。
5. **更高比例：** 只有质量不劣、成本/延迟有收益、unknown supplier exposure 为零且 kill switch 演练通过才允许。

每级停止线至少包括：任务成功率、工具/schema 成功、5xx/429、首输出后重试数（必须为 0）、TTFT/p95/p99、cache hit、每成功任务供应商成本、毛利、unknown/reconciliation 差额和单渠道集中度。

## 暂时不要做

- 不自己重写 Semantic Router 的分类器、embedding router 或 dashboard。
- 不把厂商宣传 benchmark、模型描述或一次 probe 直接变成永久路由权重。
- 不允许未 probe 的新模型因“配置里写了 tools/context”直接加入候选。
- 不用最终成功 response 的 usage 覆盖失败 attempt，也不从用户 quota 反推供应商成本。
- 不按单次请求频繁切模型；不把 cache hit 当成偶然观测而忽略会话级经济性。
- 不在完成供应商对账、真实 Agent outcome 和 session affinity 前开启大比例 Semantic production routing。

## 最小下一批交付清单

- [ ] 用商业 API/受支持云商替换 Claude subscription 渠道，并轮换现有凭证。
- [ ] 渠道 profile 增加 commercial-use 资格证据；商业 Auto 对未知/禁止状态 fail closed。
- [ ] `supplier_attempt` 持久 schema、状态与唯一键。
- [ ] Claude/DeepSeek attempt usage、upstream ID、错误和 cost capture。
- [ ] 每日 provider reconciliation job、差额告警和管理端摘要。
- [ ] 版本化 `model_profile` 与 `model_profile_evidence`。
- [ ] 三协议/stream/tool/schema/cache capability probe runner。
- [ ] Auto 候选只引用 eligible profile version 的硬门禁。
- [ ] experiment/effect ledger 串联 Router suggestion、actual route、attempt 和 outcome。
- [ ] `/api/v1/eval` multi-turn/full-policy contract probe 与 Shadow 迁移验证。
- [ ] session affinity RFC：ID 提取、HMAC key、TTL、失效、fallback、租户隔离。
- [ ] 新 calibration/holdout 的抽样和 power calculation 方案。

这批完成后，才进入 session affinity 实现与新一轮真实 Agent counterfactual eval；不是继续增加 Auto 配置字段。
