# 混合语义路由：资料调研与 new-api 落地建议

> 调研日期：2026-08-12。资料只采用项目仓库、官方文档和第一方 API 文档。

## 结论

实现评审后采用更贴合现有管理方式的抽象：**Auto 是一种没有上游凭据的逻辑渠道**。管理员像配置普通渠道一样为它声明公开模型，并在其设置中列出允许选择的物理渠道和模型。它在请求解析后展开为真实渠道，再复用现有协议转换、重试、计费和日志链路。

本文后续出现的 `RouteProfile`、独立版本表等内容是早期方案记录，不属于当前实现。当前设计以 [RFC 0002](../rfcs/0002-commercial-auto-routing.md) 为准。

这把两个不同问题分开：

1. **模型路由**：这个请求应该由哪个模型处理？依据任务、难度、模态、工具、上下文、成本、延迟、合规等信号。
2. **渠道路由**：同一个真实模型应该走哪个供应商端点？依据可用性、渠道优先级、权重、亲和和重试。

OpenRouter 也明确呈现了这种双层结构：Auto Router 做模型选择，Provider Routing 在同一模型的端点之间按价格、吞吐、延迟和可用性调度；模型 fallback 则是独立的第二层容灾。[Auto Router](https://openrouter.ai/docs/guides/routing/routers/auto-router) [Provider Routing](https://openrouter.ai/docs/guides/routing/provider-selection) [Model Fallbacks](https://openrouter.ai/docs/guides/routing/model-fallbacks)

建议先交付一个可解释、可评测的规则/信号路由 MVP，再引入 embedding、在线反馈和语义响应缓存。不要从第一版就训练一个黑盒“万能路由模型”。

## 三个参考实现分别解决了什么

### aurelio-labs/semantic-router：轻量意图分类组件

Aurelio 的核心不是完整 AI Gateway，而是一个嵌入应用的 Python 路由库。管理员为每条 Route 提供示例 utterances；请求经过 dense encoder，与索引中的 utterance 向量做相似度匹配，低于阈值时返回 `None`。它支持全局/逐路由阈值、检索多个候选，以及用标注数据 `fit` 每条路由的阈值。[项目 README](https://github.com/aurelio-labs/semantic-router) [SemanticRouter 指南](https://docs.aurelio.ai/semantic-router/user-guide/guides/semantic-router) [阈值优化](https://docs.aurelio.ai/semantic-router/user-guide/features/threshold-optimization)

它还有 HybridRouter：dense embedding 负责语义，sparse embedding 负责关键词，`alpha` 控制两者权重；这对于型号名、语言、工具名、业务术语等精确 token 很重要。[Router 文档](https://docs.aurelio.ai/semantic-router/user-guide/components/routers) Dynamic Route 则在路由命中后调用 LLM，从输入中抽取函数参数；因此其“快路由”和“慢参数生成”是分开的。[Dynamic Routes](https://docs.aurelio.ai/semantic-router/user-guide/features/dynamic-routes)

可本地使用 Hugging Face encoder 和 Llama.cpp，也可调用 OpenAI/Cohere，并支持 Pinecone/Qdrant 索引；但它本身不提供渠道健康、供应商 fallback、统一协议、计费和完整的网关观测面。[项目 README](https://github.com/aurelio-labs/semantic-router) [Introduction](https://docs.aurelio.ai/semantic-router/get-started/introduction)

**可借鉴：**用少量样例定义可理解的业务路由；保留“不确定/不命中”；按路由校准阈值；dense + sparse，而不是只做关键词或只做向量。

**不宜直接照搬：**把 Route 直接等同于模型。实际 route 应先表达“代码调试”“低延迟闲聊”“隐私请求”等意图/策略，再由候选集选择算法决定真实模型。

### vLLM Semantic Router：完整的信号—决策—模型控制平面

vLLM Semantic Router 作为 Envoy `ext_proc` 位于客户端和模型后端之间。当前架构把流程显式拆成 Signals → Projections → Decisions → Plugins + Model Dispatch：信号覆盖关键词、语言、结构、复杂度、领域、embedding、模态、PII、jailbreak、用户偏好、上下文等；projection 负责消解冲突或组合弱信号；decision 用 AND/OR 规则匹配路由。[官方介绍](https://vllm-sr.ai/docs/intro/) [Projection 文档](https://vllm-sr.ai/docs/tutorials/projection/overview/) [Decision 文档](https://vllm-sr.ai/docs/tutorials/decision/overview/)

当一个 decision 有多个 `modelRefs`，独立的 algorithm 再选择或编排模型。当前文档列出静态、RouterDC、AutoMix、Hybrid、KNN/KMeans/SVM/MLP、Latency Aware、Multi Factor 等单模型选择算法，以及 Confidence/Fusion/Router Flow/Ratings/ReMoM 等多模型编排算法。Multi Factor 把质量、延迟、成本和负载归一化加权，并可先用 SLO 上限淘汰候选。[算法总览](https://vllm-sr.ai/docs/tutorials/algorithm/overview/) [Multi Factor](https://vllm-sr.ai/docs/tutorials/algorithm/selection/multi-factor/)

缓存是 route-local plugin，不是所有请求默认共享：每条路由可配置相似度阈值与 TTL，共享底层 memory、Redis 或 Milvus 向量存储。该项目也把 session stability、prefix-cache evidence、切换成本、工具循环等跨请求状态放进 Router Learning，而不污染 request-local 的语义 decision。[Semantic Cache](https://vllm-sr.ai/docs/tutorials/plugin/semantic-cache/) [Router Learning](https://vllm-sr.ai/docs/tutorials/learning/overview/) [缓存后端](https://vllm-sr.ai/docs/installation/k8s/operator/)

协议面目前以 OpenAI Chat Completions 为主要入口，也接受 OpenAI Responses（内部翻译到 Chat Completions）；上游可走 OpenAI-compatible、Anthropic Messages（含工具转换）和 vLLM Omni。其自身还专门暴露了 translation-loss 指标，说明协议转换不是“转换成功即完全等价”，而需要可观测的有损语义。[Router API](https://vllm-sr.ai/docs/api/router/) [API 与观测](https://vllm-sr.ai/docs/tutorials/global/api-and-observability/)

部署并不轻：本地流程依赖 Docker，首次约下载 1.5 GB 分类模型；生产路径包括 Envoy、router、可选 Redis/Postgres/Prometheus/Grafana，并支持 Helm/Operator。它能在 CPU 上运行，但新增了模型文件、配置、服务和运维面。[Quickstart](https://vllm-sr.ai/docs/installation/) [Kubernetes Operator](https://vllm-sr.ai/docs/installation/k8s/operator/)

**可借鉴：**信号、决策、候选选择、插件相互解耦；硬约束先过滤，软目标后打分；路由决定与配置可回放；缓存和会话稳定性是一等策略。

**不宜第一版照搬：**16 类信号、多个训练算法、多模型 looper、独立 Envoy sidecar 和完整 DSL。new-api 已经是 gateway，直接嵌入一个小而深的 Go 路由模块更自然。

### OpenRouter Auto：产品化的两级路由与市场反馈

OpenRouter Auto 当前流程是：轻量分类器将 prompt 分到约 30 种任务类型；按该任务近 7 天真实消费份额排序模型；应用 `cost_tier`；再结合账户/供应商限制、ZDR、允许模型和输出模态产生主模型与 fallbacks。分类或排行不可用时退化到默认模型集，而不是让路由基础设施故障导致请求失败。响应 `model` 返回真实执行模型，并可通过 router metadata 查看 task type。[Auto Router](https://openrouter.ai/docs/guides/routing/routers/auto-router)

多轮对话会偏好上一次选中的模型，但仍会在每轮重新排名；只有旧模型仍处于新请求的头部候选才继续使用。会话可由显式 `session_id` 或消息指纹识别。Provider sticky routing 同时保持供应商端点，从而提升 provider prompt cache 命中；端点不可用时仍可 fallback。[Auto Router 会话粘性](https://openrouter.ai/docs/guides/routing/routers/auto-router#session-stickiness) [Prompt Caching](https://openrouter.ai/docs/guides/best-practices/prompt-caching)

Provider Routing 先过滤参数、数据策略、ZDR、量化、价格等资格，然后默认优先最近 30 秒无显著故障的端点，在低价候选中按价格平方倒数加权，剩余端点作为 fallback；也可显式按 price、throughput 或 latency 排序。吞吐/延迟偏好使用滚动 5 分钟 p50/p75/p90/p99 指标。[Provider Routing](https://openrouter.ai/docs/guides/routing/provider-selection)

OpenRouter 区分三种缓存：供应商 prompt/prefix cache、供应商粘性，以及网关层“完全相同请求”的 response cache。后者 key 包含 API key、真实 model、endpoint、stream mode 和完整 body；不做并发请求合并，ZDR 账户不可使用，而且 stochastic 请求命中后也会原样复用旧结果。[Prompt Caching](https://openrouter.ai/docs/guides/best-practices/prompt-caching) [Response Caching](https://openrouter.ai/docs/guides/features/response-caching)

其 context-compression 插件会优先找足够长上下文的模型，仍过长时删除/截断 prompt 中部；官方明确定位于“不要求完美召回”的场景。因此这应是显式策略，而不是混合路由的默认行为。[Message Transforms](https://openrouter.ai/docs/guides/features/message-transforms)

**可借鉴：**返回真实模型；候选限制可由调用者/管理员控制；模型粘性与供应商粘性分开；市场/线上反馈更新慢于单请求、快于人工发布；路由失败有确定性默认路径。

**限制：**Auto 的具体质量评估和候选排行由托管平台掌控；消费份额是“大家选择了什么”，不等同于某个租户数据上的正确率。模型 fallback 会增加尾延迟，而且只有发生特定错误后才触发；实际计费取最终执行模型。[Model Fallbacks](https://openrouter.ai/docs/guides/routing/model-fallbacks) [Latency and Performance](https://openrouter.ai/docs/guides/best-practices/latency-and-performance)

## 建议的 new-api 领域模型

### 1. `RouteProfile`：请求面对的虚拟模型

建议新增独立配置实体，不把它塞进 `Channel`：

```text
RouteProfile
  name: "auto"
  entry_models: ["new-api/auto"]
  candidate_models: [...]
  default_model: "..."
  rules/signals: [...]
  selection_policy: static | weighted_score | semantic
  fallback_policy: [...]
  context_policy: reject | select_larger | explicit_compress
  cache_policy: off | provider_affinity | exact_response | semantic_response
```

现有 [`middleware/distributor.go`](../../middleware/distributor.go) 先从 body/path 读请求模型，再直接调用 [`service/channel_select.go`](../../service/channel_select.go) 按该模型选择渠道。新 seam 应位于两者之间：

```text
解析原协议与虚拟模型
  → 构造 RoutingRequest
  → 解析 RouteProfile 并选择真实模型
  → 将 virtual_model / selected_model / route_decision 写入 context
  → 复用现有 CacheGetRandomSatisfiedChannel(selected_model)
  → 复用 relay adapter 做上游协议转换
```

这样渠道健康、优先级、自动分组、亲和、重试和 provider adapter 都无需被新路由器重新实现。

### 2. `RoutingRequest`：一次性规范化，保留原始请求

路由器只需要稳定的、协议无关的元数据，不应过早把完整 body 重写成某个供应商协议：

```text
virtual model, endpoint/relay mode, input/output modalities
last user turn + bounded conversation summary/features
estimated input tokens / requested output tokens
tools, tool_choice, JSON/schema constraints, reasoning request
streaming, language, tenant/group, session id
cost ceiling, latency SLO, privacy/ZDR/region constraints
```

完整消息仍交给现有 relay adapter。路由层只写入真实模型和决定元数据；adapter 继续负责 OpenAI、Claude、Gemini 等协议差异。这也避免分类器看到供应商转换后的伪造 system message，或因有损转换改变路由结果。

### 3. `ModelCapability`：先做资格过滤

每个候选真实模型都应有可机器判断的能力卡：

- 支持的 relay mode / endpoint；
- 输入和输出模态；
- context window 与最大输出；
- tools、parallel tools、structured output、reasoning、streaming；
- 可用协议 adapter 及已知有损项；
- prompt cache 能力、缓存价格与供应商约束；
- 价格、质量基线、区域/数据政策。

执行顺序必须是：**授权与硬约束过滤 → route 命中 → 候选打分 → 真实模型 → 真实渠道**。不支持 tools、schema、图像、所需上下文或 endpoint 的模型不能因为“embedding 很像”而进入软打分。OpenRouter 的 `require_parameters`、模态/策略过滤和 vLLM 的 model cards 都支持这一经验。[OpenRouter Provider Routing](https://openrouter.ai/docs/guides/routing/provider-selection) [vLLM 配置契约](https://vllm-sr.ai/docs/installation/configuration/)

## 推荐的选择算法

### MVP：确定性规则 + 可解释加权

第一版无需训练：

1. 解析硬信号：协议/endpoint、模态、tools、schema、上下文长度、租户授权、价格上限、隐私规则。
2. 解析软信号：语言、关键词、请求长度、是否代码/数学/闲聊、复杂度档位。
3. 按 route priority 匹配候选集。
4. 对候选做可解释评分：

```text
score = quality_fit
      - cost_weight * normalized_cost
      - latency_weight * normalized_latency
      - load_weight * normalized_inflight
      + cache_affinity_bonus
      + session_stability_bonus
```

5. 若最高分与次高分差距不足，使用该 route 的保守默认模型，不随机猜测。

这与 vLLM Multi Factor 的“硬 SLO 淘汰 + 归一化多因素评分”一致，但实现面更小。[Multi Factor](https://vllm-sr.ai/docs/tutorials/algorithm/selection/multi-factor/)

### 第二阶段：dense + sparse route classifier

为 route（不是单个模型）维护正例 utterances、困难负例和逐 route threshold；dense 处理释义，sparse 保住模型名、SKU、工具名和领域术语。分类结果只缩小候选集，最终仍受 capability/filter 约束。每个 route 必须支持 `no_match`，并离线评测 precision、recall、误路由成本和阈值。[Aurelio HybridRouter](https://docs.aurelio.ai/semantic-router/user-guide/components/routers) [阈值优化](https://docs.aurelio.ai/semantic-router/user-guide/features/threshold-optimization)

为了不把大型 ML runtime 塞进主 Go 进程，可先支持一个可选的内部 classifier HTTP 接口；超时或不可用时走静态默认模型。只有在流量和延迟数据证明值得时，再考虑 ONNX/Rust FFI 本地推理。

### 第三阶段：离线反馈与有界在线学习

从真实请求记录构造 `(route features, selected model, outcome)`：用户显式评分、重试/改写、工具成功、结构化输出通过率、错误率、TTFT/TPOT、真实成本。先离线重放 shadow decision，不影响生产；达到每 route 的最小样本量后再灰度改变权重。

不要直接优化“被调用次数”或把低成本等同于质量。OpenRouter 的消费份额机制适合大市场，但 new-api 更应使用本租户的任务结果，并保留探索上限、模型切换 margin 和一键回滚。

## 上下文、缓存与会话

### 上下文策略

候选模型选择前估算输入与请求输出的总 token，并按候选 tokenizer 留安全余量。优先选择原生容纳上下文的模型；无候选可容纳时，默认返回明确错误。自动摘要/截断会改变语义、工具轨迹和计费，应作为 route 上显式启用的插件，并记录删减范围。OpenRouter 同样把中部截断描述为不要求完美召回的可选功能。[Message Transforms](https://openrouter.ai/docs/guides/features/message-transforms)

多轮请求不能只看最后一句。MVP 可使用“system/developer + 最近 N 轮 + 当前 user turn”的有界特征视图进行分类，但完整上下文仍发给最终模型。后续再加入会话摘要时，摘要版本和生成模型必须进入 route decision 日志。

### 三类缓存不要混为一谈

1. **本地路由缓存**：`routing feature hash → route/model`，短 TTL，用于减少重复分类；配置版本必须进入 key。
2. **供应商 prefix/prompt cache**：依赖完全稳定的前缀和相同端点；用 session/model/channel affinity 提高命中。
3. **响应缓存**：exact cache 可安全地作为显式 opt-in；semantic response cache 风险更高，必须逐 route 开启，并排除实时数据、用户私有状态、工具副作用、随机创作和高风险领域。

会话粘性应分成两个 key：`session → selected_model` 与 `(session, selected_model) → channel`。新任务信号足够强或当前模型不再满足硬约束时允许换模型；换模型会损失 provider KV/prompt cache，应计入切换成本。OpenRouter 也同时保持模型和 provider 粘性，而 vLLM Router Learning 明确考虑 prefix-cache evidence 与 handoff cost。[OpenRouter Prompt Caching](https://openrouter.ai/docs/guides/best-practices/prompt-caching) [vLLM Router Learning](https://vllm-sr.ai/docs/tutorials/learning/overview/)

## 协议转换与 fallback

路由候选不仅要声明“模型支持工具”，还要声明“当前入口协议 → 当前渠道协议”的转换能力。至少区分：完全保真、可接受降级、不可转换。工具调用 ID、并行工具、JSON Schema、reasoning 字段、system/developer role、多模态 block、usage 和 streaming event 都可能有损；应产生 `translation_warnings` 指标和日志。vLLM 同时支持 OpenAI/Anthropic 上游并观测 translation loss，是值得采用的边界。[Router API](https://vllm-sr.ai/docs/api/router/) [API 与观测](https://vllm-sr.ai/docs/tutorials/global/api-and-observability/)

容灾分两层：

- **同模型渠道 fallback**：沿用现有渠道重试，排除已失败 channel。
- **跨模型 fallback**：只在 route profile 显式列出的兼容模型间进行，重新执行 capability 检查、模型映射、计费估算和渠道选择。

跨模型 fallback 只能发生在响应尚未向客户端提交前。流式请求一旦输出 token，切换模型会产生不可拼接的语义和 usage；工具调用产生副作用后也不能透明重放。可重试错误应有白名单（连接失败、明确 429/5xx、上下文误估等），客户端 400、鉴权、额度不足和安全拒绝默认不跨模型重试。OpenRouter 的模型列表按顺序 fallback，并以最终模型计费，但失败尝试会增加尾延迟。[Model Fallbacks](https://openrouter.ai/docs/guides/routing/model-fallbacks) [Latency and Performance](https://openrouter.ai/docs/guides/best-practices/latency-and-performance)

## 计费与审计约束

虚拟模型只用于 API 入口和策略查找，不能成为计费模型。预扣与结算都必须绑定真实选择：

- 日志同时保存 `requested_virtual_model`、`selected_model`、`selected_channel`、`fallback_chain`；
- 选择完成后按真实模型价格预扣；若允许跨模型 fallback，可预扣 profile 允许的价格上限，或在每次 fallback 前补充预扣；
- 最终按实际成功模型与供应商 usage 结算，失败尝试单独审计，不能重复向用户收费；
- profile 必须限制候选最大价格，避免路由器在用户不知情时从廉价模型切到极贵模型；
- 所有数量转换继续遵守项目现有的 quota saturation 与审计约束。

## 观测与评测

每次决定至少记录：

```text
route_profile / config_version / classifier_version
matched route + signal confidences + rejected candidates/reasons
selected model/channel + score components
session/cache affinity and exact/semantic/provider cache status
protocol translation warnings
selection latency / TTFT / TPOT / total latency
input/output/cached tokens / estimated and actual cost
attempt chain / error class / fallback reason
```

响应建议可选返回 `X-New-API-Selected-Model`、decision id；管理员日志展示完整原因，普通用户日志隐藏内部渠道和敏感策略。OpenRouter 通过 opt-in metadata 暴露 pipeline、task type 与 fallback；vLLM 提供 Prometheus、OpenTelemetry 和 Router Replay，这说明“为什么选它”应与路由本身同时设计。[OpenRouter Router Metadata](https://openrouter.ai/docs/guides/features/router-metadata) [vLLM API 与观测](https://vllm-sr.ai/docs/tutorials/global/api-and-observability/)

上线前建立固定评测集，按 route 分层报告：路由准确率/拒绝率、质量胜率、平均与 p95 成本、路由开销、TTFT/TPOT、fallback 率、cache hit、协议降级率。先 shadow：执行新路由决定但仍调用用户指定/旧默认模型；再按 token/group 灰度，最后才设为公开 `auto`。

## 分阶段交付

### Phase 0：契约和数据（不改变线上选择）

- 定义 RouteProfile、ModelCapability、RoutingRequest、RouteDecision。
- 为现有模型建立 capability catalog 和版本化配置。
- 记录 shadow decision 与 outcome，建立回放数据集。
- 明确虚拟模型的授权、定价上限、响应 `model` 语义和日志字段。

### Phase 1：规则型 `auto` MVP

- 仅支持 Chat Completions / Responses 中项目已有可靠转换的子集。
- 硬约束过滤 + route priority + 可解释 weighted score。
- 静态默认模型、同模型渠道 retry、受限的跨模型 fallback。
- session 模型粘性 + 现有渠道亲和；不做 semantic response cache。
- 管理端提供路由 dry-run：输入请求，显示候选淘汰与评分。

### Phase 2：语义分类与缓存

- 可选 classifier 服务，实现 dense + sparse route matching、逐 route threshold 和 `no_match`。
- 配置版本化的路由结果缓存。
- exact response cache 先上线；semantic cache 只对明确允许的 route 灰度。
- 离线阈值训练、shadow 对比和回滚。

### Phase 3：反馈驱动优化

- 按 route 引入 latency/cost/load 实时指标和质量反馈。
- 有界探索、switch margin、模型退场和冷启动策略。
- 仅在业务证明需要时增加 cascade（小模型先答、低置信升级）或多模型 fusion；两者都会显著增加延迟、成本、计费与流式协议复杂度。

## 关键产品决策清单

实现前需要明确以下决策，否则“自动”会变成不可验证的承诺：

1. 虚拟模型是全局预置，还是管理员可创建多个 profile？建议两者都有，且 token 可限制可见 profile。
2. 优化目标由管理员配置，还是调用方每请求传入？建议管理员设边界，调用方只能在边界内选择 cost/quality/latency 档位。
3. 默认是否允许跨模型 fallback？建议 profile 显式开启，流式首字节后禁止。
4. 是否允许自动修改上下文？建议默认拒绝，显式 route 才允许压缩。
5. 响应 `model` 返回虚拟模型还是真实模型？建议返回真实模型，另用 metadata 保留虚拟模型。
6. semantic cache 的隔离键是什么？至少包含 tenant/token scope、route、真实模型族、工具/schema、策略版本与隐私级别。
7. “质量”从哪里来？建议先由离线 golden set 和管理员基线提供，后续融合用户反馈；不要用流量份额冒充质量。

## 最小可行架构

```text
Client protocol
  → existing auth / token / group policy
  → canonical routing feature extraction
  → virtual-model profile lookup
  → hard capability & policy filter
  → route match + candidate scoring
  → session/model affinity
  → selected real model
  → existing channel selection + channel affinity
  → existing provider adapter / protocol translation
  → upstream
  → usage settlement + outcome/replay record
```

这条路径最大化复用 new-api 现有网关能力，又为将来的语义分类、缓存和反馈算法留下稳定 seam。最重要的是：**混合路由应决定真实模型，但不接管渠道 adapter、计费和重试的既有职责。**
