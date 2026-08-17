# vLLM Semantic Router 在 AutoRoute 中的职责边界

日期：2026-08-13  
资料范围：仅使用 vLLM Semantic Router 官方文档、官方 GitHub 仓库，以及 vLLM 官方 Production Stack 集成文档；所有网页均于 2026-08-13 访问。

## 结论

有些功能确实应该交给 vLLM Semantic Router，但不能把整个商业 API 网关交给它。

推荐定位是：

- **Semantic Router 是语义决策与路由学习层**：理解请求、提取信号、组合规则、建议模型/thinking/effort、维护路由 replay 与 eval；
- **new-api 是商业 API 的最终执行与保证层**：公开虚拟模型契约、协议兼容、硬能力过滤、上下文预算、渠道健康、重试安全、鉴权、配额、计费和审计；
- 若未来接入 vLLM Production Stack 或 Gateway API Inference Extension，它们承担具体副本的发现、负载均衡、KV-cache/前缀感知和故障实例摘除。

这并非人为拆分。vLLM 官方集成设计明确把 Semantic Router 描述为“理解并丰富请求”的系统智能层，把 worker 选择、调度、服务发现、故障处理和 KV-cache 优化留给 Production Stack；官方还把“替代 Production Stack router”列为非目标。[vLLM Production Stack 集成提案](https://vllm-sr.ai/docs/v0.1/proposals/production-stack-integration/)、[官方集成教程](https://github.com/vllm-project/production-stack/blob/main/tutorials/24-semantic-router-integration.md)

因此我们不应二选一地讨论“用 new-api 还是用 Semantic Router”，而应采用：

```text
client
  -> new-api：鉴权、商业策略、协议归一化、硬门禁
  -> Semantic Router：信号、语义决策、候选建议
  -> new-api：验证建议、会话/健康/容量排序、安全执行
  -> provider / inference pool
  -> new-api：协议响应、usage、计费、商业审计
  -> Semantic Router：replay/outcome/eval 学习数据
```

当前四个模型只应成为第一批 model cards、profiles 和评测样本。Semantic Router 的 provider models、model cards 和 decision `modelRefs` 都是配置列表，不要求固定四个模型；以后替换模型或变成 3、5、6、12 个时，应重新生成候选配置与评测证据，而不是修改路由核心。[官方配置契约](https://vllm-sr.ai/docs/installation/configuration/)

## 应交给 Semantic Router 的功能

### 1. Intent、复杂度和任务形态分类

这是它最成熟、最符合项目定位的部分。官方把请求处理拆成：

1. signals 提取事实；
2. projections 协调多种证据；
3. decisions 选择路由和候选模型；
4. algorithm 在多个候选中选择；
5. plugins 执行路由局部行为。

当前官方信号目录覆盖 domain、complexity、embedding、keyword、language、context、structure、conversation、modality、PII、jailbreak、preference、user-feedback 等；信号既可以是轻量规则，也可以是 classifier/embedding 模型。[官方简介](https://vllm-sr.ai/docs/intro/)、[Signal 文档](https://vllm-sr.ai/docs/v0.3/tutorials/signal/overview/)、[Projection 文档](https://vllm-sr.ai/docs/tutorials/projection/overview/)

对我们的 coding/Agent AutoRoute，建议由它输出以下**软信号**：

- coding 子类型：生成、修改、debug、review、测试、架构、研究；
- 难度与所需 reasoning 档位；
- 请求结构：多约束、多阶段、长任务、tool loop、multi-turn；
- 对质量、延迟和成本的路由倾向；
- 是否建议保持当前模型，或是否值得升级到更强模型；
- signal、confidence、decision、algorithm、selected model 和原因。

这些信号适合排序，不能覆盖 new-api 已判定的协议、能力、上下文、商业或健康限制。

### 2. 多信号组合和可审计路由策略

Semantic Router 的 decision 层支持 AND/OR/NOT、优先级和多个候选模型，projection 可以把若干弱信号合成分数与命名区间。这比在 new-api 中持续增加 coding 关键词和嵌套 `if` 更合适，也便于独立更新路由策略。[Decision 文档](https://vllm-sr.ai/docs/tutorials/decision/overview/)、[Scores 文档](https://vllm-sr.ai/docs/tutorials/projection/scores/)

推荐交给它的决策包括：

- easy/fast、balanced、hard/premium 路由分层；
- coding、debug、review、agentic-tool-loop 等 workload bucket；
- 在已发布的模型档案中建议模型；
- 建议 `thinking_mode` 和 `effort`，但最终值仍由 new-api 对照虚拟模型契约与 profile 解析；
- 对低置信度结果返回默认 decision，而不是选择一个不合格模型。

### 3. 模型选择与路由学习

官方支持 decision 的多个 `modelRefs` 和多种 selection algorithm；最新 Router Learning 还可以利用当前模型、tool-loop、prefix-cache 证据、切换历史和运行结果调整语义决策，并提供 `observe`、`apply`、`bypass` 三种逐 decision 模式。[Router Learning](https://vllm-sr.ai/docs/tutorials/learning/overview/)

这部分适合承担：

- workload bucket 内的模型效果先验；
- shadow 中比较 Semantic 与 deterministic baseline；
- 基于 replay/outcome 的离线 recipe 优化；
- 在已有稳定性门禁内建议 stay/switch；
- 将新模型加入同一候选池后的效果校准。

但在线学习不得自动改写已部署 recipe；官方本身也把 recipe learning 设计成从 replay 生成离线 findings、实验结果和 patch 建议，而非在请求路径直接重写策略。[Router Learning](https://vllm-sr.ai/docs/tutorials/learning/overview/)

### 4. 路由专属可观测性和评测

Semantic Router 已提供：

- `vllm-sr eval` 查看 used/matched/unmatched signals、confidence 和最终 decision；
- Prometheus metrics 与 tracing；
- `x-vsr-selected-*`、协议 warning 和 replay ID；
- Router Replay 的 PostgreSQL、Redis、Milvus 或 memory 存储；
- replay-linked outcome 和离线 recipe learning。

这些功能应作为我们的**路由证据面**复用，而不是在 new-api 再实现一套分类器诊断格式。[运行时 README](https://github.com/vllm-project/semantic-router/blob/main/src/vllm-sr/README.md)、[API 与可观测性](https://vllm-sr.ai/docs/tutorials/global/api-and-observability/)、[VSR Headers](https://vllm-sr.ai/docs/troubleshooting/vsr-headers/)

new-api 日志应保存 `router_replay_id + router config/recipe revision + selected decision/model + confidence`，但客户请求、供应商 attempt、收费和退款仍以 new-api 的审计记录为准。

### 5. 可选的语义缓存和安全信号

Semantic Router 有 route-local semantic-cache plugin，可按 decision 配置相似度、TTL 和共享后端；它也有 PII、jailbreak、prompt guard、response safety 等信号或插件。[Semantic Cache](https://vllm-sr.ai/docs/tutorials/plugin/semantic-cache/)、[Plugin 总览](https://vllm-sr.ai/docs/tutorials/plugin/overview/)

这些能力可以使用，但必须视为可选组件：

- Semantic cache 适合低风险、可复用的问答路由；
- coding Agent、个性化上下文、tool loop、私密代码和有副作用请求默认不应启用语义响应缓存；
- PII/jailbreak classifier 是额外防线，不是确定性安全边界；
- 安全路由应能 `bypass` 在线 learning，避免探索改变合规路径。

## 不应交给 Semantic Router 的网关硬保证

### 1. 公共虚拟模型契约与硬能力过滤

`coding-auto` 对客户承诺的是“正常模型”的稳定行为。以下资格必须由 new-api 在调用 Semantic Router 前确定：

- 客户协议和 endpoint；
- tools、parallel tools、tool continuation；
- structured output/schema 严格度；
- thinking/effort 的支持和转换；
- 输入模态；
- context/output headroom；
- streaming 与终态事件；
- 地域、数据保留、商业许可和租户允许列表。

Semantic Router 的 model cards 可以声明 `context_window_size` 和 capabilities，context signal 也可以识别有效 token-window 需求，但这些声明是路由元数据，不是对某一 provider/channel/profile 的实测契约。[Signal 文档](https://vllm-sr.ai/docs/v0.3/tutorials/signal/overview/)、[官方 canonical config](https://github.com/vllm-project/semantic-router/blob/main/config/config.yaml)

正确做法是：new-api 先基于已通过 probe 的 profile 形成 eligible set，Semantic Router 只能在这个边界内建议；返回的候选若已熔断、能力不足或不在本请求 eligible set，new-api 必须拒绝该建议并走确定性 fallback。

### 2. 多协议对外兼容

最新官方 Router API 明确列出的公共 ingress 是 OpenAI Chat Completions 和 OpenAI Responses；Responses 会先转换为 Chat Completions 再转回。Anthropic Messages 在该表中是**上游 backend protocol**，不是完整承诺的公共 Claude Messages ingress。[Router API Reference](https://vllm-sr.ai/docs/api/router/)

这不足以覆盖我们的 Claude Code、Codex、OpenCode 商业接口，因为它们依赖：

- `/v1/messages` 的原生 request/response/stream 语义；
- Claude/OpenAI Responses/Chat 的 tool 与 reasoning continuation；
- provider-specific usage、cache、错误类型和显式零值；
- 中途流错误与终止事件的稳定转换。

VSR 已有跨协议 warning 和 translation-loss metrics，说明协议转换本身也可能有损；这些信息适合反馈给 new-api，但不能替代 new-api 的协议契约和回归套件。[VSR Headers](https://vllm-sr.ai/docs/troubleshooting/vsr-headers/)、[API 与可观测性](https://vllm-sr.ai/docs/tutorials/global/api-and-observability/)

### 3. 上下文长度与输出预算保证

Semantic Router 可以把“长上下文”作为信号，并根据 model card 选择长上下文模型；它不应负责最终的 token 预算真值。new-api 仍需按照真实协议、工具定义、图片/文档、thinking token、预留输出和后续 tool turn 计算安全 headroom。

原因是 model card 的窗口是静态元数据，而我们商业请求的实际可用窗口由 `provider + channel + model snapshot + protocol + thinking/effort + adapter` 共同决定。窗口未知或 profile probe 过期时必须 fail closed，不能靠 Semantic confidence 覆盖。

### 4. 请求重试、fallback 和流式恢复

Semantic Router 内部某些**模型选择算法**支持在路由模型不可用或选择无效时退回静态 selector，但那是“如何得到一个 model decision”的 fallback，不等于客户推理请求已经发送后的安全重试。[Router-R1 Selection](https://vllm-sr.ai/docs/v0.2/tutorials/intelligent-route/model-selection/router-r1/)

官方 Production Stack 集成把故障 worker 摘除、服务发现和副本选择交给下游基础设施，并建议 Semantic Router 故障时由 gateway 绕过它继续转发。[Production Stack 集成提案](https://vllm-sr.ai/docs/v0.1/proposals/production-stack-integration/)

所以 new-api 必须继续拥有：

- connect、header、TTFT、stream idle 等超时；
- pre-output 与 mid-stream 失败分类；
- 429/5xx/网络错误的重试白名单；
- `Retry-After`、退避、attempt 上限和熔断；
- side-effecting tools、tool loop、reasoning state 和首输出后的禁止透明跨模型重放；
- 客户只收到一个一致响应，供应商多个 attempts 都正确记账。

### 5. 渠道健康、容量与具体副本选择

Semantic Router 应使用健康/效果数据辅助模型级决策，但不应成为渠道和副本健康的唯一真值。官方架构把 endpoint load balancing、健康副本、服务发现、KV-cache-aware routing 和故障实例移除留给 Gateway/Production Stack；Semantic Router 负责选目标模型。[Gateway API Inference Extension 集成](https://vllm-sr.ai/docs/installation/k8s/gateway-api-inference-extension/)、[Production Stack 集成提案](https://vllm-sr.ai/docs/v0.1/proposals/production-stack-integration/)

对我们当前的闭源订阅渠道，new-api 还必须维护每个 `channel + physical model + profile` 的 429、5xx、TTFT、TPOT、并发、熔断和最近成功状态，因为这些渠道并不由 vLLM worker scheduler 管理。

### 6. Provider prompt cache、会话状态与 KV cache 真值

需要区分三种 cache：

- **Semantic response cache**：Semantic Router 可以负责，相似请求可能直接复用回答；
- **Provider prompt cache**：Anthropic/DeepSeek/OpenAI 的 cache key、TTL、usage 和价格由 new-api/provider adapter 维护；
- **KV/prefix cache**：由实际 inference pool、Production Stack、LMCache 或 provider 管理。

官方集成文档明确采用 semantic cache 与 KV cache 两层设计，并把 KV-cache worker 选择交给 Production Stack。[Production Stack 集成提案](https://vllm-sr.ai/docs/v0.1/proposals/production-stack-integration/)

Semantic Router 的 retention directive 可以跳过 semantic-cache write、保持当前模型，并发送 prefix-retention hint；但官方文档同时说明 prefix/KV cache 的 scoring bias 和 provider/cache-manager 集成仍有后续工作，且明确要求不要用 retention 替代 provider-specific cache API。[Retention Directives](https://vllm-sr.ai/docs/tutorials/decision/retention/)

因此 `session_key + tool_loop + previous profile + provider cache affinity` 仍是 new-api 的硬连续性状态；VSR 的 stay/switch 建议只能在这一门禁之后生效。

### 7. 商业计费、配额、账本与退款

Semantic Router 支持可选 pricing，主要用于计算请求成本、路由选择、metrics 和 logs。官方文档说明 pricing 缺失时成本按 0 处理；这显然不能成为对外收费系统的账务真值。[Router API pricing](https://vllm-sr.ai/docs/v0.2/api/router/)

它没有替代以下商业职责：

- API key、用户、tenant、group 和模型权限；
- 预扣费、余额不足阻断、并发配额；
- 多 attempt 的供应商成本；
- cache read/write、reasoning、tool 等 provider-specific usage；
- 最终结算、差额退款、价格版本、发票和不可抵赖账本；
- 饱和/溢出防护和数据库事务一致性。

VSR 的 cost 可以作为路由优化特征和交叉检查值；客户扣费必须继续由 new-api 完成。

### 8. 最终鉴权与租户安全

Semantic Router 提供 authz、rate-limit、PII、jailbreak 等模块，但官方文档也明确要求：只有可信且已鉴权的上游 filter 才能设置 `x-vsr-skip-processing`，否则该 header 会形成绕过路径。[API 与可观测性](https://vllm-sr.ai/docs/tutorials/global/api-and-observability/)

因此：

- new-api 继续验证客户 token、tenant、模型权限、余额和业务限流；
- 传给 VSR 的身份/策略 header 必须由 new-api 生成并覆盖客户同名 header；
- VSR authz/PII/jailbreak 作为路由策略和纵深防御；
- secrets、原始 API keys 和不必要的客户标识不得进入 replay；
- 任何 bypass/debug header 都不得直接信任外部客户输入。

## 建议的职责矩阵

| 功能 | Semantic Router | new-api | 下游基础设施 |
| --- | --- | --- | --- |
| intent/domain/complexity/structure | 主责 | 提供规范化输入 | — |
| signal fusion 与 decision policy | 主责 | 发布允许的候选/profile | — |
| workload 内模型建议 | 主责 | 最终验证和裁决 | — |
| thinking/effort 建议 | 建议值 | 契约解析、provider 转换、审计 | provider 执行 |
| 公共 `coding-auto` 模型契约 | — | 主责 | — |
| Claude/Chat/Responses 对外协议 | 可提供部分转换证据 | 主责 | provider protocol |
| tools/schema/reasoning continuation | 可识别为 signal | 硬能力与状态主责 | provider 执行 |
| context/output 安全预算 | 长上下文信号 | 硬门禁主责 | provider 实际限制 |
| semantic response cache | 可选主责 | 决定哪些请求允许使用 | cache store |
| provider prompt cache | 亲和提示 | 主责 | provider cache |
| KV/prefix cache | 亲和提示 | 记录会话偏好 | Production Stack/LMCache/provider |
| session/tool-loop 模型稳定 | stay/switch 建议 | 硬连续性门禁 | — |
| 渠道健康、熔断、429/5xx | 可消费摘要 | 当前闭源渠道主责 | 自建池时由 scheduler 协同 |
| endpoint/replica 负载均衡 | 不应主责 | 闭源渠道选择 | Production Stack/GIE 主责 |
| 推理请求 retry/fallback | 只处理 decision fallback | 主责 | gateway/scheduler 协同 |
| router replay/eval/signals 指标 | 主责 | 关联业务 request ID | metrics store |
| 客户审计、usage、attempt | 路由证据 | 主责 | — |
| pricing 特征/预计成本 | 可选 | 提供版本化价格 | — |
| 预扣、结算、退款、发票 | — | 主责 | billing DB |
| PII/jailbreak | 纵深防御/路由信号 | 最终政策与审计 | — |
| API key、tenant、模型权限 | 可二次 authz | 主责 | gateway 可协同 |

## 推荐接入方式

### 请求前

1. new-api 完成鉴权、租户策略、配额/余额检查。
2. 解析 Claude Messages、OpenAI Chat 或 Responses，形成内部 canonical requirements；原始 wire request 保留给 adapter。
3. 用 profile revision 做协议、tools、schema、thinking/effort、context、stream、商业政策硬过滤。
4. tool/reasoning continuation 不可迁移时锁定原 profile；否则形成当前 eligible model/profile 集合。
5. 只把路由所需的最小文本、规范化信号和可信 metadata 交给 Semantic Router；清除外部伪造的 `x-vsr-*`、identity 和 debug/bypass headers。

### 路由中

6. Semantic Router 提取 signals、匹配 decision，并返回建议模型、reasoning/effort、confidence、algorithm 和 replay ID。
7. new-api 验证建议仍在 eligible set，且满足 minimum-ready、会话亲和、实时健康、容量、成本和集中度要求。
8. 无建议、低置信度、router timeout、建议失效时，使用版本化 deterministic baseline；不能让 Semantic Router 故障导致 `coding-auto` 整体不可用。

### 请求后

9. new-api 负责 provider adapter、stream、retry、usage、供应商 attempt、客户计费和最终错误。
10. 将不含敏感正文的 route outcome 回传给 replay/eval：成功/失败、TTFT、E2E、工具/schema 结果、客户重试、实际成本档位和最终候选。
11. 在线学习先 `observe`，离线产生 recipe patch 并通过固定评测、shadow、canary 后才发布；硬政策 decision 使用 `bypass`。

## 推进顺序

### 阶段 1：Shadow 决策

- new-api deterministic planner 继续实际执行；
- VSR 对同一规范化请求输出 signals、decision 和建议候选；
- 比较四个首批模型的选择分布、router latency、建议失效率和 workload bucket 效果；
- 验证候选池从 4 改成 3/5/6 个时无需改路由代码，只更新 provider models、model cards、profiles 和 recipes。

### 阶段 2：受控 Enforce

- 仅在 VSR 建议位于当前 eligible set 且 confidence/health 满足门槛时采用；
- router timeout 或 invalid suggestion 立即使用 deterministic baseline；
- VSR 不参与 retry、billing 或协议响应；
- 以 tenant cohort 小流量 canary，并设置质量、5xx、TTFT、成本和集中度停止线。

### 阶段 3：学习与会话稳定

- 接入 replay-linked outcome；
- Router Learning 先 `observe`，比较其 stay/switch 与 new-api continuity gate；
- 只允许它在可迁移、无 tool-side-effect、健康的候选间调整模型；
- recipe 更新走离线评测和版本发布，不进行无审计的在线自修改。

### 阶段 4：可选插件

- 对低风险 workload 单独评测 semantic cache；
- 对 PII/jailbreak 启用纵深防御，但测量误杀/漏报；
- 自建 vLLM pool 后再把 endpoint 调度、KV-cache 和副本健康交给 Production Stack/GIE；
- 闭源 Claude/DeepSeek 渠道仍由 new-api 管理 health、fallback 和 provider cache。

## 当前工程决策

接下来最值得交给 Semantic Router 的不是 retry、协议或缓存账务，而是：

1. coding/Agent workload 的 signals 与 complexity；
2. decision/projection 配置；
3. 在 new-api 提供的合格模型集合中建议模型、thinking 和 effort；
4. route replay、eval、shadow 对比和离线 recipe learning；
5. 后续经过单独评测的 session protection 与 semantic cache。

new-api 当前 routeplan 不应被删除。它应成为 Semantic Router 前后的硬安全壳：前面生成可信 requirements 和 eligible candidates，后面校验建议、结合健康/连续性执行，并完成商业 API 的协议与账务闭环。

## 第一方资料索引

- [vLLM Semantic Router 官方仓库](https://github.com/vllm-project/semantic-router)
- [官方介绍与系统边界](https://vllm-sr.ai/docs/intro/)
- [官方配置契约](https://vllm-sr.ai/docs/installation/configuration/)
- [Router API Reference](https://vllm-sr.ai/docs/api/router/)
- [Router Apiserver API Reference](https://vllm-sr.ai/docs/api/apiserver/)
- [Signals](https://vllm-sr.ai/docs/v0.3/tutorials/signal/overview/)
- [Decisions](https://vllm-sr.ai/docs/tutorials/decision/overview/)
- [Projections](https://vllm-sr.ai/docs/tutorials/projection/overview/)
- [Router Learning](https://vllm-sr.ai/docs/tutorials/learning/overview/)
- [API 与可观测性](https://vllm-sr.ai/docs/tutorials/global/api-and-observability/)
- [VSR Routing Headers](https://vllm-sr.ai/docs/troubleshooting/vsr-headers/)
- [Semantic Cache](https://vllm-sr.ai/docs/tutorials/plugin/semantic-cache/)
- [Retention Directives](https://vllm-sr.ai/docs/tutorials/decision/retention/)
- [vLLM Production Stack 集成提案](https://vllm-sr.ai/docs/v0.1/proposals/production-stack-integration/)
- [vLLM Production Stack 官方集成教程](https://github.com/vllm-project/production-stack/blob/main/tutorials/24-semantic-router-integration.md)
- [Gateway API Inference Extension 集成](https://vllm-sr.ai/docs/installation/k8s/gateway-api-inference-extension/)
