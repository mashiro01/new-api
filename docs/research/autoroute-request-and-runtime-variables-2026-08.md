# AutoRoute 请求参数、模型能力与运行时变量调研

日期：2026-08-13  
资料范围：只使用 Anthropic、OpenAI、DeepSeek、vLLM 与 vLLM Semantic Router 的官方文档或官方仓库；所有网页均于 2026-08-13 访问。

## 结论

用户提到的两个变量应当先纠正命名和职责：

- `thinking` 是“是否/如何启用思考”的请求控制；
- 正式参数叫 `effort`，不是 `effect`。它是一次请求愿意投入多少推理、输出与工具调用资源的软控制；
- `effect` 更适合作为我们内部的**实际效果结果**，例如任务是否成功、补丁测试是否通过、工具参数是否有效、用户是否重试。它不能由客户端声明，也不能与 `effort` 混为一谈。

稳定的 AutoRoute 不能只有 `model + thinking + effort`。至少要分成三层：

1. **请求意图与硬约束：** 客户端协议、tools、结构化输出、thinking/effort、输入模态、上下文长度、最大输出、流式、会话连续性、缓存配置和延迟/价格偏好。
2. **候选能力档案：** 某个具体 `provider + channel + physical model + protocol + reasoning mode` 实际支持什么，包含 context、tools、schema、thinking/effort 档位、缓存语义、价格与协议损失。
3. **运行时状态：** 当前成功率、429/5xx、首 token 延迟、输出速度、并发/排队、cache hit、熔断状态和真实成本。

路由顺序应固定为：**硬能力过滤 → 会话/缓存亲和 → 健康与容量过滤 → 质量/成本/延迟排序 → 可审计的 fallback**。Semantic Router 负责产生语义信号和候选建议，不得越过 new-api 的硬约束、协议、计费和健康门禁。

## thinking、effort 与 effect 的准确含义

### thinking

不同供应商的 wire format 和默认值不同，不能把一个字段原样透传给所有模型：

- Anthropic 当前模型使用 `thinking.type = adaptive | disabled`；Claude Opus 4.8、Opus 4.6 在未显式启用时默认不思考，而 Claude Sonnet 5 默认启用 adaptive thinking。手工 `enabled + budget_tokens` 在 Sonnet 5、Opus 4.8 不受支持，在 Opus 4.6 已废弃。[Anthropic Thinking](https://platform.claude.com/docs/en/about-claude/models/extended-thinking-models)、[Extended thinking compatibility](https://platform.claude.com/docs/en/build-with-claude/extended-thinking)
- DeepSeek V4 使用 `thinking.type = enabled | disabled`，默认 `enabled`；思考模式下 `temperature`、`top_p`、`presence_penalty`、`frequency_penalty` 不生效。[DeepSeek Thinking Mode](https://api-docs.deepseek.com/guides/thinking_mode)
- OpenAI Responses API 的主要控制是 `reasoning.effort`；具体是否支持 reasoning、支持哪些档位，是模型能力的一部分，不能仅根据协议名称推断。[OpenAI model guidance](https://developers.openai.com/api/docs/guides/latest-model)、[OpenAI model comparison](https://developers.openai.com/api/docs/models/compare)

因此内部应使用归一化的 `thinking_mode = auto | on | off`，再由 provider adapter 根据**已验证的模型档案**翻译；不支持的组合在发往上游前就应被硬过滤或按明确策略降级，不能依赖上游 400 来试错。

### effort

`effort` 是软提示，不是 token 上限：

- Anthropic 的 `output_config.effort` 影响文字、工具调用参数以及启用时的 thinking；档位为 `low / medium / high / xhigh / max` 的子集，且支持范围因模型而异。默认 `high`；真正的硬上限仍是 `max_tokens`。修改 effort 会改变渲染后的 prompt，并使既有 prompt-cache prefix 失效。[Anthropic Effort](https://platform.claude.com/docs/en/build-with-claude/effort)
- OpenAI 使用 `reasoning.effort`，档位依模型而变化；官方明确建议对具体工作负载做 effort sweep，而不是总选最高档。[OpenAI model guidance](https://developers.openai.com/api/docs/guides/latest-model)
- DeepSeek V4 对外声明原生档位只有 `high / max`；兼容请求中的 `low / medium` 映射到 `high`，`xhigh` 映射到 `max`。它还会为 Claude Code、OpenCode 等复杂 Agent 请求自动选择 `max`。[DeepSeek Thinking Mode](https://api-docs.deepseek.com/guides/thinking_mode)、[DeepSeek Chat Completion](https://api-docs.deepseek.com/api/create-chat-completion)

归一化层可以接受 `low / medium / high / xhigh / max`，但必须同时记录 `requested_effort`、`resolved_effort` 和 `resolution_reason`。映射、提升或降级都应对内部审计可见；除非产品契约明确，不应悄悄改变客户端显式值。

### effect

官方 API 中没有跨供应商通用的 `effect` 请求参数。我们的 `effect` 应当是执行后的观测结果，至少包括：

- 任务结果：测试通过、补丁可应用、问题解决、用户继续/重试/放弃；
- 工具结果：tool call JSON/schema 有效、工具闭环完成、重复/无效调用次数；
- 协议结果：SSE 正常终止、结构化输出合规、reasoning/tool 状态可无损续传；
- 效率结果：总 turns、TTFT、TPOT、总时延、输入/输出/reasoning tokens、cache read/write；
- 商业结果：供应商成本、用户收入、毛利、失败 attempt 成本。

`effect` 只能用于离线评测、shadow 校准和有保护的在线反馈，不能让当前请求以自己的结果参与当前选择，也不能直接覆盖硬能力和健康门禁。

## 首批四个测试模型的控制矩阵

这四个模型只是当前可用、便于建立首批基线的测试池，不是 Auto
路由的固定拓扑。候选池应允许以后替换模型或调整为任意受支持数量；
每次变化都通过相同的 profile probe、契约覆盖校验和回归评测进入生产。
以下是**官方模型能力先验**；当前实际渠道仍需 capability probe，代理或兼容层可能不完整实现官方接口。

| 模型 | thinking 默认/控制 | effort | 上下文/输出 | 关键路由注意事项 |
| --- | --- | --- | --- | --- |
| Claude Sonnet 5 | 默认 adaptive；可按模型规则关闭 | `low/medium/high/xhigh/max` | 1M / 128k | 非默认 sampling 参数会返回 400；不支持手工 `budget_tokens`；Priority Tier 不可用 |
| Claude Opus 4.8 | 默认关闭；`adaptive` 开启 | `low/medium/high/xhigh/max` | 1M / 128k | thinking/effort 改变会破坏 cache prefix；适合高难度 Agent，但必须以真实 outcome 证明收益 |
| Claude Opus 4.6 | 默认关闭；推荐 `adaptive`，手工模式已废弃 | `low/medium/high/max`，不含 `xhigh` | 1M；最大输出以当前渠道 probe 为准 | 不可把 Opus 4.8 的档位集合直接复制过来 |
| DeepSeek V4 Flash | 默认 enabled；可 enabled/disabled | 原生 `high/max`；兼容值会折叠映射 | 1M / 384k | thinking 与 non-thinking 必须作为不同候选形态；Agent tool loop 必须完整回传 `reasoning_content` |

Claude Sonnet 5、Opus 4.8 的规格来自 Anthropic [Models overview](https://platform.claude.com/docs/en/about-claude/models/overview) 与 [Sonnet 5 changes](https://platform.claude.com/docs/en/about-claude/models/whats-new-sonnet-5)；Opus 4.6 的 1M context 来自 [Context windows](https://platform.claude.com/docs/en/build-with-claude/context-windows)；thinking/effort 档位来自 [Adaptive thinking](https://platform.claude.com/docs/en/build-with-claude/adaptive-thinking) 和 [Effort](https://platform.claude.com/docs/en/build-with-claude/effort)。DeepSeek 规格来自官方 [Models & Pricing](https://api-docs.deepseek.com/quick_start/pricing) 与 [Thinking Mode](https://api-docs.deepseek.com/guides/thinking_mode)。

这张表直接说明：当前把 DeepSeek `flash` 和 `flash-thinking` 配成完全相同请求是不正确的。它们应解析为同一物理模型的两个 profile variant，至少在 `thinking_mode`、effort 映射、sampling 兼容性、reasoning usage、tool continuation probe 和效果评分上不同。

## 第一层：从请求中提取什么

### A. 必须硬过滤的协议与能力约束

以下变量不应进入模糊总分；不满足就是不可选：

| 变量 | 请求来源 | 候选必须满足的条件 |
| --- | --- | --- |
| Client protocol | `/v1/messages`、Chat Completions、Responses | 存在已验证的原生或无损转换路径；流事件、usage、error、tool continuation 可正确往返 |
| Endpoint semantics | chat、responses、messages、FIM 等 | 候选支持该 endpoint；不能把 chat 能力推断成 Responses/FIM 能力 |
| Input modality | text、image、document/audio 等 | 模型、channel、adapter 三者都支持 |
| Tools | `tools` 是否存在、数量、schema 大小 | 支持 tools、所需 `tool_choice`、并行调用和后续 tool result continuation |
| Structured output | JSON object / JSON Schema / strict tool | 支持客户端要求的严格程度；不能用“提示模型输出 JSON”冒充 schema contract |
| Thinking | auto/on/off | 模型支持目标模式，adapter 能正确翻译并保留 thinking/reasoning 状态 |
| Effort | 客户端显式值或平台策略 | 档位可原生支持或存在产品允许的确定性映射 |
| Context | 估算输入 + tools + 预留输出 | 小于候选的实测安全上限，并保留输出与工具循环 headroom |
| Max output | `max_tokens` 等 | 不超过 profile 上限；thinking token 是否共享上限必须按供应商语义计算 |
| Streaming | `stream` | 流事件能转换，且存在可验证的协议终止条件 |
| Data/commercial policy | tenant、地区、ZDR/保留策略 | channel 满足合同、地域、数据和商业使用资格 |

工具不是普通文本特征。Anthropic 将工具定义和 tool use 定义为结构化契约，[How tool use works](https://platform.claude.com/docs/en/agents-and-tools/tool-use/how-tool-use-works)；DeepSeek 的 strict tool calling 只在 beta endpoint 且 JSON Schema 子集受限，[DeepSeek Tool Calls](https://api-docs.deepseek.com/guides/tool_calls)；OpenAI Responses 的 `text.format.type=json_schema` 才是相应 Structured Outputs 契约，[Responses API reference](https://platform.openai.com/docs/api-reference/responses-streaming/response/refusal/delta?lang=curl)。因此 `has_tools=true` 或 `wants_json=true` 还不够，必须保存工具和 schema 的具体需求。

### B. 用于语义路由的任务信号

这些信号可以用于排序，但不能突破硬约束：

- 任务域：coding、debug、review、refactor、test、research、general；
- 复杂度：单文件小改、多文件修改、架构设计、长时 Agent；
- 结构：问题数量、约束密度、步骤/计划特征、是否多轮；
- 工具形态：无工具、单次工具、依赖型 tool loop、并行工具、side-effecting tool；
- 风险：只读/生成建议、可逆修改、外部副作用、高价值或高风险请求；
- 输出要求：简短回答、代码/补丁、长文、严格 schema；
- 用户偏好：quality-first、balanced、latency-first、cost-first，但要受产品级 SLO 和价格策略限制。

vLLM Semantic Router 的官方 canonical config 已支持 keyword、embedding、domain、language、context、structure、complexity、modality、conversation、tool definition 等信号，并可在 model reference 上设置 `use_reasoning`、`reasoning_effort` 与 weight。[官方 canonical config](https://github.com/vllm-project/semantic-router/blob/main/config/config.yaml) 这适合做“请求需要什么”的分类，不适合代替实时健康、账务和协议资格。

### C. 会话、缓存与连续性信号

Agent 客户端最容易因逐请求切换模型而体验恶化。至少提取：

- 稳定的 tenant-scoped session/conversation key；
- 是否为同一 tool loop、是否携带上轮 reasoning/thinking block；
- 当前消息数、累计输入 token、剩余 context headroom；
- system/tools/message prefix 的稳定性；
- 上一成功 profile/channel、其 cache TTL 与最近成功时间；
- 本次 thinking/effort/tools/system 配置是否变化，变化是否会破坏 cache；
- 客户端 compaction、resume、`previous_response_id` 等连续性语义。

Anthropic prompt cache 按 `tools → system → messages` 的前缀工作，默认 ephemeral TTL 为 5 分钟，也提供 1 小时缓存；响应以 `cache_creation_input_tokens` 和 `cache_read_input_tokens` 显示结果。[Anthropic Prompt caching](https://platform.claude.com/docs/en/build-with-claude/prompt-caching) DeepSeek 对相同的起始 token prefix 自动缓存，并返回 `prompt_cache_hit_tokens` / `prompt_cache_miss_tokens`。[DeepSeek Context Caching](https://api-docs.deepseek.com/news/news0802/) 这些语义都意味着：模型、channel、thinking、effort 和稳定前缀共同组成缓存亲和键，不能只粘模型名。

DeepSeek thinking tool loop 还有更强的连续性约束：发生 tool call 的 assistant turn 必须在后续请求完整回传 `reasoning_content`，否则上游返回 400。[DeepSeek Thinking Tool Calls](https://api-docs.deepseek.com/guides/thinking_mode) Anthropic 同样要求 tool result 回合完整、原样回传 thinking blocks。[Anthropic Thinking with tools](https://platform.claude.com/docs/en/about-claude/models/extended-thinking-models) 因此跨供应商 fallback 不能在 tool loop 中无条件发生。

### D. 产品策略与预算

客户端可声明偏好，但平台必须拥有最终边界：

- quality/latency/cost 优先级；
- 最大预计供应商成本、最大输出与最大 Agent turns；
- 交互式 TTFT SLO 与后台任务总耗时 SLO；
- 是否允许跨模型 fallback、是否允许 effort 映射或自动提升；
- 是否要求 priority/flex 等服务等级；
- tenant/token/group 的允许模型、地区、价格档位与灰度策略。

OpenAI `service_tier` 可请求 `auto/default/flex/priority`，而响应会返回实际使用的 tier，可能与请求值不同；它应当是 provider/service profile 的一部分并以响应值审计，而不是质量标签。[OpenAI Responses API reference](https://platform.openai.com/docs/api-reference/responses-streaming/response/refusal/delta?lang=curl) Anthropic Sonnet 5 官方明确不支持 Priority Tier，再次说明 tier 不能作为所有模型通用字段盲传。[Claude Sonnet 5 changes](https://platform.claude.com/docs/en/about-claude/models/whats-new-sonnet-5)

## 第二层：候选 profile 必须保存什么

建议 profile 主键保持为：

`provider + channel + physical_model_snapshot + protocol + thinking_variant + profile_revision`

不要只为“Claude Opus 4.8”建立一个全局分数。一个模型经不同渠道、协议转换、thinking/effort、缓存和服务等级后，行为与成本可能不同。

### 静态声明与 capability probe

- canonical/pinned model ID、供应商和 endpoint；
- 支持协议与转换版本；
- context window、max output、tokenizer/version；
- 输入/输出 modality；
- tools、forced tool choice、parallel tools、strict schema、tool continuation；
- thinking mode、effort 档位、默认值、映射规则、reasoning usage 字段；
- sampling 参数兼容矩阵；
- stream 与正确终止事件；
- cache 自动/显式、prefix 规则、最小长度、TTL、usage 字段、读写价格；
- service tier、地区、数据保留和商业使用资格；
- input/output/reasoning/cache/tool 价格与生效版本；
- probe 的时间、请求样例 hash、结果与过期时间。

模型 ID 也必须版本化。Anthropic 明确说明 4.6 及以后看似无日期的 model ID 也是固定 snapshot，不是 evergreen alias，但 serving infrastructure 仍可能更新并导致细微行为变化。[Anthropic Model IDs and versioning](https://platform.claude.com/docs/en/about-claude/models/model-ids-and-versions) 因此固定 model ID 不能免除持续 probe 和效果漂移监控。

### 多维效果评级

效果不要压成一个永久 `quality_score`。至少按以下维度和 workload bucket 存评分、样本量、置信区间、评测版本与时效：

- code generation / edit correctness；
- debug/root-cause；
- code review precision/recall；
- instruction/constraint following；
- tool selection、tool argument/schema、multi-turn tool completion；
- structured output adherence；
- long-context retrieval 与 instruction retention；
- reasoning-intensive coding；
- latency、token efficiency、supplier cost；
- protocol conversion fidelity；
- failure recovery 与用户重试率。

`thinking` 和每个 `resolved_effort` 都应视为独立 variant 评测。官方资料明确 effort 会改变 token、tool call 和 cache 行为；旧 effort sweep 也不应直接继承到新模型。[Anthropic Effort](https://platform.claude.com/docs/en/build-with-claude/effort)、[OpenAI model guidance](https://developers.openai.com/api/docs/guides/latest-model)

## 第三层：运行时必须反馈什么

运行时信号需要短窗口和长窗口并存，并按 `channel + physical model + profile variant` 隔离：

| 类别 | 推荐信号 | 路由用途 |
| --- | --- | --- |
| 可用性 | enabled、probe state、熔断 open/half-open、最后成功时间 | fail closed、故障隔离 |
| 错误 | connect/TLS/header timeout、429、明确 5xx、协议终止失败、pre-output/mid-stream failure | 决定候选资格与是否可安全 fallback |
| 延迟 | queue、connect、response header、TTFT、TPOT/inter-token、E2E p50/p95/p99 | 交互式体验与 SLO 排序 |
| 容量 | in-flight、pending、并发上限、rate-limit headroom、Retry-After | 避免惊群和已饱和候选 |
| 缓存 | cache read/write tokens、hit ratio、prefix/KV cache usage、切换造成的 cache loss | 会话亲和与整段会话成本 |
| 用量 | prompt/output/reasoning tokens、tool calls、turns | 预算、成本和效果解释 |
| 商业 | estimated/reconciled supplier cost、用户收费、毛利、unknown exposure | 成本门禁与停止线 |
| 质量 | tool/schema failure、任务 success、用户重试/取消、人工/自动 eval | 离线更新效果先验，不直接追逐单次噪声 |

vLLM 官方把 `num_requests_running`、KV/prefix cache、成功 finish reason、TTFT、inter-token latency、E2E latency、prefill/decode latency列为生产指标。[vLLM Metrics](https://github.com/vllm-project/vllm/blob/main/docs/design/metrics.md) vLLM production router 还提供每实例 QPS、TTFT、pending/running/finished 和主动 backend health check。[vLLM Production Router](https://github.com/vllm-project/production-stack/blob/main/src/vllm_router/README.md) 这些是健康与容量信号，不应由 Semantic Router 的 prompt confidence 代替。

Semantic Router 自身应记录命中/未命中的 signal、confidence、decision、selected model、router latency、config version、cache status 与 replay ID。官方 CLI 的 `eval` 已展示 used/matched/unmatched signals 和各 signal confidence，并提供 Prometheus、Jaeger 和 router replay。[vLLM Semantic Router runtime README](https://github.com/vllm-project/semantic-router/blob/main/src/vllm-sr/README.md)

## 推荐的决策流程

1. **Normalize：** 解析 Claude Messages、OpenAI Chat/Responses 等协议，但保留客户端显式零值、tool/reasoning continuity 与原始意图。
2. **Build requirements：** 生成 hard requirements、soft preferences、session/cache state 和平台 policy ceiling。
3. **Hard filter：** 用已提升为 eligible 的 profile revision 过滤协议、tools、schema、thinking/effort、context、modality、商业/地区资格。
4. **Continuity filter：** tool loop 或 provider-specific reasoning state 不可移植时锁定原 profile；有健康的 session/cache affinity 时优先复用。
5. **Health/capacity filter：** 剔除熔断、过载、429 风险、近期协议失败和 headroom 不足的渠道。
6. **Semantic rank：** vLLM Semantic Router 根据 domain、complexity、context、structure、tools 等输出建议及置信度。
7. **Multi-objective rank：** 在合格集合中组合 bucket-specific effect prior、实时 SLO、整段会话预计成本和集中度；不要使用不可解释的单一黑盒分数。
8. **Resolve controls：** 选择 physical model/channel 后再解析 `thinking_mode`、`resolved_effort`、service tier、max output 与 cache 策略，并记录每一步原因。
9. **Execute safely：** 只有首输出前、错误白名单允许时才 fallback；tool loop、side-effecting 请求和首输出后的错误不得透明跨模型重放。
10. **Observe and learn：** 保存 requirements snapshot、candidate snapshot、profile/router/config/eval version、attempt、usage、cache、effect 和最终收费；效果更新先进入 shadow/offline，再通过版本化发布进入生产。

## 与当前代码的明确差距

当前实现已经有正确骨架，但还没有表达完整变量：

- `service/routeplan.Requirements` 目前只有 `Reasoning bool`，会把 `thinking on/off/auto`、客户端 effort 档位以及“仅声明 reasoning 但显式关闭 thinking”压成同一个布尔值；应拆出规范化模式与 requested/resolved effort。
- `ExtractRequirements` 已识别 tools、parallel tools、structured output、cache 和 context/output budget，但 `ClaudeRequest.Thinking != nil` 只能表示字段存在，无法表达 adaptive/disabled，也没有提取 `output_config.effort`；OpenAI/DeepSeek 的 effort 映射也未形成统一、可审计结果。
- `ModelProfile` 已包含 `ReasoningMode`、context/output、tools、structured、stream 与 cache 能力，且 identity 已纳入 reasoning mode；这是良好基础。但还缺 effort 支持集合/映射、thinking 默认值、sampling 参数兼容、tool-choice/strict-schema 细项、实际 cache semantics/service tier/speed 和 effect priors。
- `AutoCandidateConfig` 与 `routeplan.Capabilities` 仍以 `SupportsReasoning bool` 表示 reasoning，无法阻止“同一 DeepSeek Flash、两条候选、实际请求完全一致”的重复候选。
- deterministic planner 已执行 context、tools、structured、reasoning、stream、cache 与 privacy 硬过滤；新增 thinking/effort 后应继续在这里 fail closed，而不是先交给 Semantic Router 打分。
- `PlanAutoChannel` 当前没有把 session/cache affinity 填入 `routeplan.Request.AffinityCandidate`，因此虽然 planner 类型已经预留亲和字段，实际 Agent 长会话还不能稳定复用 model + channel + thinking + effort。
- supplier attempt 已有 cache read/write token 字段；当前 Active 路由已从 immutable ledger 聚合跨实例五分钟/一小时 success、429/5xx、TTFT/E2E、streaming TPOT、throughput 与 cache-read evidence，并以进程内状态补充 in-flight，在规划前排除已知 open circuit。TPOT 只使用流式且至少两个 output token 的终态请求，并要求独立短/长窗样本门槛。显式 `max_concurrency` 与 Redis 活动租约提供跨实例 capacity headroom 和原子 admission；未声明容量或 Redis 不可用时保持 unknown。真实供应商成本仍待 reconciliation 覆盖，成本未知不会当成零。

因此下一步不需要推倒现有 routeplan，而应沿着现有三个对象补齐：扩展 `Requirements` 表达请求控制，扩展版本化 `ModelProfile` 表达 capability variant，再新增隔离的 runtime snapshot 供 planner 排序。不要把这些字段重新塞回一个候选 JSON 总分。

## 稳定性与客户体验保证

客户“用得舒服”的保证不是永远选最强模型，而是行为稳定、延迟可预期、错误可解释、长会话不丢状态：

- 对同一 Agent 会话保持 model + channel + thinking + effort 亲和；健康失败才切换；
- 默认 effort 按任务桶选择，并在一个可缓存会话中保持稳定；
- 客户显式指定 thinking/effort 时，产品允许范围内优先尊重，并返回内部可观测的 resolved 值；
- 上下文接近边界时，在请求前做 token budget 与安全 headroom 判断，不把上游 context overflow 当正常 fallback；
- `tools`、schema、reasoning continuation 和 SSE 终止必须通过真实 probe 才能进入 Auto；
- 记录 TTFT/TPOT，而不是只记录总耗时；流式 Agent 对首 token 与中途停顿更敏感；
- 用滚动窗口、最小样本、迟滞和熔断控制健康权重，避免每次请求随瞬时指标抖动；
- 为 deterministic baseline、Semantic shadow、canary 分别保留稳定 cohort；任何未知 profile、协议违规、首输出后重试或供应商成本不明都触发停止线。

## 建议实施优先级

### P0：先把变量定义正确

- [ ] 将内部概念明确拆成 `thinking_mode`、`requested_effort`、`resolved_effort`、`effect/outcome`。
- [ ] DeepSeek Flash 建立 thinking on/off 两个真实 profile variant，补齐请求差异和 capability probes。
- [ ] 为四个模型建立 thinking/effort/sampling/tools/schema/context/cache 的版本化能力矩阵。
- [ ] hard filter 在 Semantic Router 之前执行；未知能力 fail closed。
- [ ] tool/reasoning continuation 和会话/cache affinity 纳入路由输入。

### P0：补运行时可靠性

- [ ] 分离 connect、response-header、首事件、stream idle timeout。
- [ ] 建立 pre-output/mid-stream/protocol-terminal 错误分类和固定 fallback 白名单。
- [ ] 采集每候选 TTFT、TPOT、E2E、429、5xx、in-flight、cache hit、usage、supplier cost。
- [ ] 建立 per-profile 熔断、并发上限、短/长窗口健康分和集中度保护。

### P1：效果校准

- [ ] 以 quick edit、debug、review、multi-file agent、long-context、tool loop、structured output 分桶。
- [ ] 每个模型的 thinking/effort variant 独立评测，不继承另一 variant 的效果。
- [ ] effect ledger 记录任务成功、测试、tool/schema、turns、延迟、cache 和成本。
- [ ] Semantic Router 只在 shadow 中比较 deterministic baseline，达到预设 non-inferiority 和稳定性停止线后再 canary。

## 最小推荐变量集

如果下一阶段只实现一版最小但不偷工减料的输入，建议为：

```text
RequestRequirements
  protocol, endpoint, modalities
  tools_required, tool_choice_mode, parallel_tools, strict_schema
  thinking_mode, requested_effort
  estimated_input_tokens, reserved_output_tokens, context_headroom
  stream, session_key, tool_loop_state, prior_profile
  cache_prefix_hash, cache_policy, continuity_required
  latency_slo, cost_ceiling, quality_floor, data/commercial_policy

CandidateProfile
  provider, channel, physical_model, snapshot, protocol, revision
  capabilities, context_limit, output_limit
  thinking_modes, effort_levels, effort_mapping, defaults
  tool/schema/stream/cache/service_tier semantics
  price_version, commercial_policy, probe_status, effect_priors

RuntimeState
  circuit_state, in_flight, rate_limit_headroom
  rolling_success, 429, 5xx, pre_output_failure, mid_stream_failure
  ttft, tpot, e2e, cache_hit, supplier_cost, concentration
```

这三个对象必须分开版本化和审计。请求说明“需要什么”，profile 说明“理论且实测能做什么”，runtime 说明“此刻是否适合做”；任何一个都不能被另一个对象中的高分覆盖。
