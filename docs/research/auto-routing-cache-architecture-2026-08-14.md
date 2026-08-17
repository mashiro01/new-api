# Auto 虚拟模型缓存架构与开源组件选型

日期：2026-08-14  
范围：new-api + vLLM Semantic Router（VSR），面向 Claude Code、Codex、OpenCode 等多轮编码/Agent 商业流量。资料只采用供应商官方文档、开源项目官方文档/源码与论文。

## 结论先行

首版不应增加一个“万能 LLM 响应缓存”。真正值得优先做的是 **稳定的 provider-specific prompt/prefix cache 管理**：new-api 保存唯一的逻辑上下文，按每个候选模型确定性渲染请求，持续记录该候选预计可复用的 prefix、TTL、usage 和边际成本；VSR 每轮仍按完整语义选模，缓存只是综合评分因子，不能成为粘性或硬锁。

推荐组合：

1. **远程模型：** 充分使用 OpenAI、Anthropic、DeepSeek 等供应商的原生 prompt/prefix cache；new-api 统一管理断点、稳定序列化、usage、成本和候选级缓存元数据。
2. **自托管单实例：** 先启用 vLLM Automatic Prefix Caching（APC）。
3. **自托管多副本/分层缓存：** 需要跨实例、CPU/NVMe/远端 KV 复用时引入 LMCache；Kubernetes 大规模部署需要按真实 KV block 状态选择副本时，再引入 llm-d Router。
4. **元数据存储：** 复用 new-api 已有 Redis，存会话上下文索引、候选 cache forecast、TTL、usage 和评测统计；Redis 不是远程供应商 KV cache，也不存自托管模型的裸 KV tensor。
5. **首版关闭：** VSR semantic response cache、LiteLLM/GPTCache semantic cache、网关通用 response cache。它们会在 Agent/tool loop 中重放过期回答或绕过真实选模、计费和审计。

核心原则是：

```text
逻辑上下文连续性 != 物理 KV 可迁移性

每轮完整语义选模
  -> 对所有 eligible candidate 估算 cache benefit
  -> VSR 综合语义/质量/可靠性/延迟/成本/cache benefit 排序
  -> new-api 为 winner 生成确定性的 provider 请求
  -> 供应商或自托管引擎自行命中物理 prefix/KV cache
  -> new-api 从真实 usage 更新下一轮 forecast
```

模型切换不要求把 A 模型的 KV 搬到 B 模型。各模型的 tokenization、权重和 attention state 不同，供应商也没有公开的跨模型/跨供应商迁移 API；应把所有物理 cache 当作 `provider + credential/workspace + model snapshot + rendered prefix` 的私有资产。频繁访问过的多个候选会分别积累自己的 warm prefix，不需要人为固定当前模型。

## 三类缓存必须分开

| 类型 | 缓存什么 | 是否生成新答案 | 可否跨模型 |
| --- | --- | --- | --- |
| Provider prompt/prefix cache | 输入前缀的预计算/KV | 是，继续正常采样 | 无受支持的跨模型/跨供应商迁移 |
| 自托管 vLLM/LMCache KV cache | 某一模型执行配置下的 KV blocks | 是，继续正常采样 | 只在兼容模型、tokenizer、并行布局和引擎配置内复用 |
| Gateway exact/semantic response cache | 完整历史响应 | 否，直接重放旧响应 | 技术上可重放，但会改变 Auto 和 Agent 语义 |

前两类通常不改变输出分布，只省掉重复 prefill；第三类完全跳过模型运行，风险和计费语义都不同。

## 远程供应商原生缓存

### OpenAI

OpenAI Prompt Caching 自动复用完全相同的 prompt prefix。官方说明缓存从 1,024 tokens 开始、以 128-token 增量命中，usage 在 `cached_tokens` 中报告；静态 instructions、examples、tools 应放前面，动态内容放后面。普通缓存通常在数分钟不活跃后清除，并在最后一次使用后一小时内清除；部分模型/API 还提供 `prompt_cache_key` 和 extended retention。[Prompt Caching 官方说明](https://openai.com/index/api-prompt-caching/) [Codex agent loop 对 exact-prefix、tools 和 model 变化的说明](https://openai.com/index/unrolling-the-codex-agent-loop/) [Data Controls](https://platform.openai.com/docs/models/default-usage-policies-by-endpoint)

工程结论：

- tools、图片和消息内容必须保持完全一致才能保住对应前缀；
- `prompt_cache_key` 是供应商内部 cache routing hint，不是让 new-api 读取或迁移 KV 的句柄；
- usage 中 cached input 仍属于 input usage，只是按对应模型的 cached-input 价格计费；
- extended prompt caching 会保存 GPU-local KV application state，使用前必须与客户的数据保留等级相容；
- 不假设不同 OpenAI 模型之间共享缓存。官方没有跨模型迁移契约，换模型按冷 cache 估算。

### Anthropic

Anthropic 缓存 `tools -> system -> messages` 的完全相同前缀，可使用自动 caching 或显式 `cache_control` breakpoint。默认 TTL 为 5 分钟，另有 1 小时 TTL；缓存命中会刷新生命周期。5 分钟 write、1 小时 write 和 read 分别按 base input 的 1.25x、2x、0.1x 计价，usage 分别报告 `cache_creation_input_tokens`、`cache_read_input_tokens` 和非缓存 `input_tokens`。[Prompt caching](https://platform.claude.com/docs/en/build-with-claude/prompt-caching) [Pricing](https://docs.anthropic.com/en/docs/about-claude/pricing)

需要特别处理：

- tool definition 任一变化会使 tools/system/messages 全部失效；应固定 tool 顺序，并对 JSON Schema 做确定性序列化；
- `tool_choice`、图片、thinking 和 effort 变化至少会破坏 messages cache；thinking/effort 在部分模型上也会影响更早前缀；
- tool result 延续时，thinking blocks 可随请求缓存，但模型版本之间的保留规则不同；
- Claude API 自 2026-02-05 起按 workspace 隔离；Bedrock/Vertex 仍按各自平台的组织/项目边界；
- prompt cache 不改变 output generation；流式 usage 在 `message_start` 可获得；
- 可用 `max_tokens: 0` 预热稳定 system/tools，但 thinking、stream、structured output、强制 tool choice 等组合受限制且预热也产生 write 费用。

new-api 应保存 breakpoint policy 和真实 usage，不保存一个伪造的“Claude cache ID”。Anthropic 的复用依据是相同内容和作用域，不是客户端可迁移句柄。

### DeepSeek

DeepSeek 的 Context Caching on Disk 默认启用，相同 prefix 可命中，以 64 tokens 为缓存单元；缓存是 best effort，未使用条目通常在数小时到数天内清理。官方明确缓存按用户隔离，usage 提供 `prompt_cache_hit_tokens` 与 `prompt_cache_miss_tokens`，二者之和为 prompt tokens，并按当期 hit/miss 单价分别计费。[Context Caching on Disk](https://api-docs.deepseek.com/news/news0802/) [KV cache guide](https://api-docs.deepseek.com/zh-cn/guides/kv_cache/) [Chat Completion API](https://api-docs.deepseek.com/api/create-chat-completion)

工程上把 DeepSeek cache 归属设为 `provider credential/user_id + physical model + prefix`；第三方 DeepSeek-compatible 中转站是否实现这些字段和价格不能从协议外观推断，必须逐渠道 probe。

### 其他供应商

候选池以后加入 Gemini 等模型时，沿用同一 provider adapter 接口。Gemini 2.5+ 的 implicit caching 默认启用并以 usage cached token 报告；explicit cache 是带 model 与 TTL 的供应商资源，不应伪装成可跨模型上下文。[Gemini Context Caching](https://ai.google.dev/gemini-api/docs/caching)

### 共同结论

远程 cache 的共同最大公约数只有：

- 相同 provider 隔离域内的 exact prefix reuse；
- 供应商拥有实际 KV 和淘汰策略；
- new-api 只能控制请求布局、显式 breakpoint/hint，并从 usage 观察结果；
- 无标准 API 可以导出 KV 或跨模型/跨供应商导入；
- 供应商宣传能力不等于兼容代理实际能力，必须按 channel probe。

## 模型每轮切换时如何最大化命中率

### 1. 维护一个逻辑 transcript，生成多个稳定物理视图

new-api 保存协议无关的完整逻辑历史：system、用户/助手内容、tool definitions、tool calls/results、reasoning continuation、attachments、structured-output contract。它是上下文真值。

每个 `candidate profile` 有确定性的 renderer：

```text
logical transcript
  -> candidate capability/parameter resolution
  -> provider-specific stable render
  -> provider prefix fingerprint + breakpoint plan
```

renderer 必须把稳定内容放前面，保持消息、工具和 schema 顺序，禁止插入每轮变化的时间戳、request id 或随机字段到稳定前缀。动态内容只追加到末尾。客户端原始对象 key 顺序不能直接决定上游序列化结果。

### 2. 每个候选独立记账，不做“当前模型粘性”

为每个 eligible candidate 维护：

- provider/channel/credential isolation scope；
- physical model snapshot 与 adapter/render version；
- stable prefix fingerprint、预计 token 数与最后 divergence 位置；
- 最近真实 cache read/write/miss tokens；
- observed TTL/last hit/last request；
- uncached 与 cached input unit price；
- cache hit/miss 下的 TTFT 分布；
- forecast confidence 和证据时间。

下一轮对所有候选都计算：

```text
expected_cache_saving
  = P(cache_hit) * reusable_prefix_tokens
    * (uncached_input_price - cached_input_price)

expected_prefill_saving_ms
  = P(cache_hit) * measured_TTFT_delta(prefix_bucket)
```

这两个值进入 VSR 排序，但不生成 `stay_current_model` 规则。语义/质量优势超过 cache 收益时立即切换；如果两个模型质量接近，已有 warm prefix 才自然成为胜负因子。

### 3. Cache signal 进入 VSR，而不是 new-api 二次改选

VSR 当前官方能力边界必须如实处理：

- `multi_factor` 原生只组合 quality、latency、cost、load，没有当前请求的精确 candidate cache forecast。[Multi Factor](https://vllm-sr.ai/docs/tutorials/algorithm/selection/multi-factor/)
- Router Learning `routing_sampling` 会使用历史 cache reuse evidence 和 effective input cost；禁止生产随机探索时应使用确定性 posterior mean，并先以 observe/replay 验证。[Adaptation](https://vllm-sr.ai/docs/tutorials/learning/adaptations/)
- VSR Router Replay 能记录 cache warmth、candidate scores 和 switch cost；但是 `prefer_prefix_retention` 的评分/缓存管理器联动在官方文档中仍标为后续工作，不能当成已经完成。[Router Learning](https://vllm-sr.ai/docs/tutorials/learning/overview/) [Retention Directives](https://vllm-sr.ai/docs/tutorials/decision/retention/)

因此分两步：

1. 首版把真实 provider cache usage/cost 作为 outcome 回流 VSR Router Learning，adaptation 先 observe，验证后使用 deterministic mean；protection 不应强制模型粘性。
2. 向 VSR 上游贡献/推动 candidate-level request-time cache forecast，让 Hybrid/Multi-factor 在同一个 selection pipeline 中纳入 `expected_cached_tokens`、`effective_input_cost`、`expected_ttft`；在官方接口落地前，不允许 new-api 在 VSR 选完后偷偷重排。

这保留了“VSR 拥有正常选模权”的架构约束，也不假装现有 VSR 已支持精确外部 cache score。

## Canonical request 与 cache key

### Provider prefix fingerprint

这是 forecast/观测索引，不是响应缓存 key：

```text
HMAC-SHA256(
  tenant_cache_scope,
  provider,
  credential/workspace/project scope,
  physical_model_snapshot,
  adapter_render_version,
  tokenizer/chat_template version when known,
  resolved thinking + effort,
  stable serialized tools,
  stable serialized system,
  ordered message prefix including tool/reasoning blocks,
  provider beta/API-version headers that affect the prompt
)
```

使用 HMAC 而非裸 prompt hash，避免可枚举敏感内容；不同租户默认使用不同 secret/salt。自托管 vLLM 应使用 per-tenant `cache_salt` 和 SHA-256 prefix hashing，官方文档明确说明它用于阻止跨租户 timing inference。[vLLM Automatic Prefix Caching](https://docs.vllm.ai/en/v0.14.1/design/prefix_caching/)

### Gateway exact response key（以后若启用）

只在 VSR 已选出 physical model 后构造，并至少包含：

- tenant/account namespace 与权限/数据版本；
- Auto recipe、model card、router algorithm 和 policy version；
- physical provider/channel/model snapshot；
- endpoint/protocol 与规范化后的完整 messages/input；
- tools、tool_choice、parallel-tool policy、response/JSON schema；
- thinking/effort、temperature、top_p、seed、penalties、stop、logprobs、modalities；
- max output、service tier、provider-specific output-affecting fields；
- adapter/render version、safety/guardrail policy version；
- billing/cache policy version。

不要把 `request_id`、trace id、认证 token 或无输出影响的 transport headers 放入 key。未知 provider 字段默认导致不可缓存，而不是静默忽略；LiteLLM 官方也警告默认 key 只包含标准 OpenAI 参数，provider-specific 参数需显式纳入。[LiteLLM Caching](https://docs.litellm.ai/docs/proxy/caching)

## Gateway response cache 的正确边界

### Agent/编码请求

首版 exact response cache 和 semantic response cache 都关闭：

- tool result、文件状态、仓库版本、外部环境会变化；
- 重放 tool call 可能重复副作用；
- 同一文本在下一轮具有不同完整历史；
- thinking、非零 temperature 和动态模型选择意味着旧答案不等价于重新运行；
- streaming replay 必须重建 SSE event ids、usage、取消和错误语义；
- cache hit 会绕过 VSR 当前选模、上游 usage 和正常结算。

LiteLLM 官方明确指出 semantic cache 不适合 multi-turn/agentic traffic：连续轮次 embedding 极其相近，会重放上轮回答或重复 tool call，并建议 Agent 使用 exact match 或关闭缓存。[LiteLLM：Semantic Caching and Multi-Turn Agentic Traffic](https://docs.litellm.ai/docs/proxy/caching#semantic-caching-and-multi-turn-agentic-traffic)

### 以后允许 response cache 的最小范围

仅对明确声明可缓存、无 tools/side effects、无外部易变数据、单轮、确定性、非个性化的任务 opt-in；命中仍必须经过鉴权、额度策略、审计和明确的 cache-hit 计费规则。缓存响应保存原始 usage 只能用于审计，不能伪装成本次上游 usage。

VSR 的 `semantic-cache` 是 route-local plugin，能按 similarity/TTL 重用响应，但命中不会重新执行模型路由；它适合 FAQ 等稳定单轮 route，不适合本项目首批 Agent Auto recipe。[VSR Semantic Cache](https://vllm-sr.ai/docs/tutorials/plugin/semantic-cache/) [VSR Headers](https://vllm-sr.ai/docs/troubleshooting/vsr-headers/)

## 自托管 vLLM 与 cache-aware routing

### vLLM APC

vLLM APC 按 token block 的 prefix hash 复用 KV，只缓存完整 block，不改变模型输出。多租户必须使用 SHA-256/CBOR 安全 hash，并按请求传 `cache_salt` 隔离共享范围。[Automatic Prefix Caching](https://docs.vllm.ai/en/v0.14.1/design/prefix_caching/) [Cache config](https://docs.vllm.ai/en/latest/api/vllm/config/cache/)

首选它作为单实例和基础基线，因为无需新增外部服务。

### LMCache

LMCache 通过 vLLM connector 把 KV 扩展到 GPU 之外的 CPU、NVMe/文件和远端后端，并可跨同一兼容模型的多个 engine instance 复用；推荐的 multiprocess 模式独立运行、可共享缓存并提供管理和 Prometheus 指标。[LMCache Quickstart](https://docs.lmcache.ai/getting_started/quickstart.html) [Architecture](https://docs.lmcache.ai/developer_guide/architecture.html) [Observability](https://docs.lmcache.ai/)

采用条件：

- 已有自托管长上下文/多轮流量；
- APC 基线显示 L0 eviction 是主要瓶颈；
- 多副本共享或 engine 重启后保留 KV 有实测收益；
- connector、vLLM、model layout 版本被 pin 并通过兼容测试。

LMCache 的“engine-independent”不表示不同模型的 KV 可互换。KV key/layout 仍依赖模型、token ids、world size 和 tensor 布局。

### llm-d Router

llm-d 的 precise prefix-cache-aware routing 订阅每个 vLLM pod 的 KV block allocation/eviction events，为同一模型的候选 pod 计算实际 resident prefix fraction，再与 queue/load scorer 组合，选择最有 cache locality 的副本。[Precise Prefix Cache Aware Routing](https://github.com/llm-d/llm-d/blob/main/guides/precise-prefix-cache-aware/README.md) [llm-d Router](https://github.com/llm-d/llm-d-router)

它处于 **VSR 选物理模型之后**：

```text
VSR: 当前请求应该用哪个模型
llm-d: 这个模型的哪个 pod/worker 拥有最佳 KV locality 与负载
```

不要用 llm-d 代替 VSR 的跨模型语义选择，也不要为仅有远程 API 的阶段引入 Kubernetes 级复杂度。

## 开源组件选型

| 组件 | 决策 | 理由 |
| --- | --- | --- |
| VSR semantic cache | 首版关闭 | 会直接重放响应并跳过新一轮 routing；仅保留未来 FAQ 单轮 route 的可能性 |
| vLLM APC | 自托管首选 | 原生、简单、输出等价，先建立无外部组件基线 |
| LMCache | 第二阶段条件引入 | 成熟的 vLLM KV connector、跨实例与多级存储、指标完整；需真实 workload 证明收益 |
| llm-d Router | 大规模 K8s 自托管阶段 | 精确 pod KV 状态 + load-aware 副本调度，职责与 VSR 互补 |
| Redis | 复用 | 存 new-api 元数据、forecast、TTL、usage、lock；项目已有依赖，不重复加网关 |
| Valkey | 可替代 Redis 的运维选项，不同时引入 | 提供 TTL、LRU、ACL、TLS、Sentinel/Cluster；当前无必要维护两套兼容存储 [Valkey docs](https://valkey.io/topics/) |
| LiteLLM cache | 不集成 | 功能完善但会再引入一层代理、协议和计费真值；其 Agent semantic-cache 警告可作为设计依据 |
| GPTCache | 不采用 | 最新 GitHub release 停留在 2024-08，README 说明不再新增 API/model adapter；商业 Agent 协议演进风险过高 [GPTCache repository](https://github.com/zilliztech/GPTCache) [Releases](https://github.com/zilliztech/GPTCache/releases) |

## 谁管理什么

| 状态 | 唯一负责人 |
| --- | --- |
| 逻辑 transcript、tool/reasoning continuation、compaction | new-api |
| provider-specific request rendering 与 cache breakpoint/hint | new-api adapter |
| 候选 prefix fingerprint、预计 hit、TTL、price、usage evidence | new-api（Redis + durable audit） |
| 远程实际 KV、淘汰和 hit 判定 | 远程 provider |
| 自托管实际 KV | vLLM/LMCache |
| 跨模型语义/质量/cache 综合选择 | VSR |
| 同模型 pod cache-aware/load-aware 选择 | llm-d（启用后） |
| usage、成本、用户收费与退款 | new-api |

## 计费与可观测性

每个 attempt 至少记录：

- logical request id、VSR replay id、tenant、candidate/profile/channel；
- semantic/base/final score 与 cache factor；
- predicted hit probability/tokens/cost/TTFT saving 和证据时间；
- provider reported read/write/miss/normal input tokens；
- provider invoice unit price version和实际供应商成本；
- 用户侧统一 usage、收入、毛利和 cache pricing policy；
- 是否切模、为何切模、上一模型损失的 cache forecast；
- streaming first-byte 前后的失败边界。

供应商 usage 是真实成本计算的首选证据；forecast 只能选模，不能用于最终结算。任何缺失、矛盾或超出 prompt token 总量的 cache usage 都进入 billing anomaly，不能静默估算后收费。

## 分阶段实现与组合测试 Checklist

### Phase 0：契约和基线

- [ ] 定义 provider cache capability/profile schema：scope、implicit/explicit、breakpoint、TTL、usage fields、read/write price。
- [ ] 定义稳定 logical transcript 与每个 adapter 的 deterministic render version。
- [ ] 为每个现有真实 channel 运行 cache capability probe，不能用官方模型能力代替中转站实测。
- [ ] 建立 cache-off 基线：质量、TTFT/TPOT、tokens、供应商成本和 Auto 选择。

### Phase 1：远程原生 prefix cache

- [ ] Anthropic 实现稳定 tools/system/messages 顺序、自动/显式 breakpoint、5m/1h 策略与 usage 归一化。
- [ ] OpenAI 保持 exact stable prefix，支持模型能力允许的 cache key/retention，归一化 cached tokens。
- [ ] DeepSeek 读取 hit/miss tokens；验证实际代理是否传递 cache usage。
- [ ] Redis 保存 tenant-scoped candidate forecast，不保存裸 prompt 和远程 KV。
- [ ] new-api 对外仍暴露虚拟模型，内部审计保存物理 cache usage。

### Phase 2：VSR cache-aware scoring

- [ ] 把真实 cache reuse/effective cost outcome 关联 VSR replay。
- [ ] Router Learning adaptation 先 `observe`，禁止随机探索。
- [ ] 用离线 replay 比较 cache factor=0 与启用 forecast 后的 route，质量门槛不得下降。
- [ ] 验证后启用 deterministic posterior mean；protection 不得因“当前模型”制造人工粘性。
- [ ] 为 VSR 上游设计 candidate-level request-time cache forecast，进入同一 Hybrid/Multi-factor score，而不是 new-api 二次重排。

### Phase 3：自托管

- [ ] 启用 vLLM APC，按 tenant 注入 `cache_salt`，使用 SHA-256/CBOR hash。
- [ ] 对比 APC off/on 的 token block hit、TTFT p50/p95/p99、throughput、GPU utilization 与输出一致性。
- [ ] 只有 L0 capacity/跨实例复用成为瓶颈时，运行 LMCache L1/L2 组合测试。
- [ ] 多 pod 时加入 llm-d precise cache-aware + load-aware routing，对比 round-robin。
- [ ] pin vLLM/LMCache/llm-d 版本并运行滚动升级、engine crash、cache corruption/eviction 回归。

### Phase 4：response cache（默认仍关闭）

- [ ] 仅设计明确 opt-in 的稳定单轮 route，不覆盖 Agent Auto。
- [ ] exact cache key 包含所有 output-affecting/provider-specific 字段和版本。
- [ ] semantic cache 用人工标注 paraphrase/false-positive 集验证；任何 tool/多轮/动态数据 case 都必须 miss。
- [ ] 定义 cache-hit 用户价格、usage、审计、退款和删除语义后才可发布。

## 必须通过的测试矩阵

### 命中与失效

- [ ] 完全相同 prefix 连续请求命中；动态尾部追加仍复用最长稳定 prefix。
- [ ] 修改第一个 system token、tool schema/key 顺序、thinking/effort、图片、beta/API version 时按供应商规则失效。
- [ ] 换 physical model、credential/workspace/project、adapter version 后不得错误命中。
- [ ] TTL 内、TTL 边界、TTL 后和 cache eviction 行为有确定断言。
- [ ] streaming 与 non-streaming 的 usage 能正确归一化。

### 模型切换

- [ ] A -> B -> A 时，A 的独立 forecast 能根据 TTL 恢复，而不是因为 current=B 被丢弃。
- [ ] cache warm 的弱模型不能越过质量/能力硬门槛。
- [ ] 质量接近时，cache factor 能降低 effective cost/TTFT；收益与 Router Replay 分数一致。
- [ ] cache miss 不改变最终内容协议，且下一轮 forecast 从真实 usage 校正。

### Agent 正确性

- [ ] tool call/result id、parallel tools、thinking/reasoning continuation 跨模型转换无损。
- [ ] 工具结果改变时 response cache 必须 miss；不得重复执行 cached side effect。
- [ ] client cancellation、首包前 fallback、首包后禁止换模不因 cache 路径改变。
- [ ] compaction 改变前缀时上下文语义仍完整，并正确反映 cache loss。

### 隔离与安全

- [ ] 两租户发送相同 prompt，new-api metadata key、vLLM cache salt 和 response namespace 均隔离。
- [ ] 通过 timing/usage/header 不能判断其他租户是否缓存过内容。
- [ ] Redis ACL/TLS、key prefix 权限、TTL、备份与删除策略经过验证。
- [ ] HMAC key rotation 不泄露 prompt，也不会产生跨 namespace 误命中。

### 计费

- [ ] `normal + cache_read + cache_write/miss` 与供应商总 input usage 对账。
- [ ] cache write premium、read discount、TTL storage（如有）按 provider/model/版本计算。
- [ ] fallback 多 attempt 分别记录真实 cache usage，用户请求只按公开产品规则收费。
- [ ] VSR semantic/exact response cache 保持关闭时，不存在零上游 usage 被伪装成正常生成。

### 质量与效率门禁

- [ ] EvalScope 固定 Agent/coding 集分别运行 cold、warm、A/B/A switch 和高并发组合。
- [ ] 报告 token-weighted prefix hit rate，而不只报告 request hit rate。
- [ ] 报告 TTFT p50/p95/p99、TPOT、任务成功率、工具循环成功率、成本/成功任务和毛利。
- [ ] 新层必须在不降低任务成功率与协议正确率的前提下改善至少一个效率目标；否则不进入下一阶段。

## 最终推荐架构

```text
Client (virtual auto model)
  -> new-api auth / quota / logical transcript / hard capability filters
  -> deterministic candidate render + per-candidate cache forecast
  -> VSR semantic + quality + reliability + latency + cost + cache selection
  -> selected physical model
       remote provider: native prompt cache
       self-hosted: llm-d pod routing -> vLLM APC -> optional LMCache
  -> new-api stream/protocol normalization
  -> provider usage reconciliation / billing / cache forecast update
  -> VSR replay + outcome
```

这套设计不会为了缓存牺牲每轮智能选模，也不会声称跨模型搬运不可迁移的 KV。它利用的是三件真正可控的事：稳定前缀、候选级历史证据、同一 VSR selection pipeline 内的边际收益评分。
