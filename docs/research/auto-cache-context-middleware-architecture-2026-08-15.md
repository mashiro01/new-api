# Auto 虚拟模型的缓存与上下文中间层架构

日期：2026-08-15  
范围：`coding-auto` 作为面向 Claude Code、Codex、OpenCode 等 Agent 的商业虚拟模型；对外兼容 OpenAI 与 Anthropic 协议，内部允许每轮在不同物理模型间重新选择。

## 结论

Auto 需要一个统一的**上下文控制面**，但不需要、也不可能做出一个统一的“万能物理缓存”。

能够统一的是：客户看到的虚拟模型身份、canonical conversation、工具轨迹、thinking/effort 意图、exact-prefix 身份、客户缓存计费规则，以及不同 Provider cache usage 的统一观测。

不能统一的是：远程供应商内部 KV、各模型 tokenizer、Provider 私有 reasoning state、TTL/断点规则，以及某个物理模型的真实 cache hit。Claude 的 KV 不能搬给 DeepSeek；模型切换时能够复用的是通用上下文和已经算好的 RouterDC embedding，不是上一个模型的 attention tensor。

推荐最小基础设施：

```text
Client: model=coding-auto
  -> new-api protocol ingress
  -> Canonical Context Store
       typed parts + tool graph + virtual effort
       provider-specific opaque branches
       execution / usage / billing ledger
  -> Prefix Control
       virtual exact-prefix identity + customer cache entitlement
       provider-specific prefix forecast
  -> VSR / RouterDC
       hard capability filters
       complete semantic routing view
       embedding L1/L2 cache
       每轮重新排序，不缓存 winner
  -> deterministic provider renderer
       Anthropic cache_control
       OpenAI prompt_cache_key / exact prefix
       DeepSeek stable prefix
  -> selected provider
  -> normalized stream / response / usage
```

存储上复用 Valkey 与现有 SQL billing ledger；会话接口复用并补强 VSR `responsestore`；RouterDC embedding 使用独立的内存 L1 + Valkey L2；未来自托管模型再使用 vLLM APC 和 LMCache。Agent 主链不启用 GPTCache/VSR semantic response cache。

## 七层状态必须分开

| 层 | 内容 | 是否可跨物理模型 | 首版负责人 |
| --- | --- | --- | --- |
| Canonical conversation | system、消息、工具调用/结果、可见输出 | 可以 | new-api 权威；VSR Response Store 作存储底座 |
| Provider artifact branch | signature、encrypted reasoning、Provider response ID、托管资源引用 | 只能原样保存；通常不能跨 Provider解释 | new-api adapter/state layer |
| Virtual exact-prefix ledger | canonical prefix hash、虚拟 token、TTL、客户 cache 计费权益 | 可以，故意不绑定物理模型 | new-api + Valkey + SQL ledger |
| Provider-native prompt cache | 物理 Provider 的 prefix/KV 和真实 usage | 不可以 | 远程 Provider；adapter 控制/观测 |
| RouterDC embedding cache | stable semantic unit 的 embedding | 可以供路由器复用 | VSR L1/L2 |
| Semantic/full response cache | 已生成答案或 tool call | 技术上可重放，但 Agent 语义不安全 | Agent 主链关闭 |
| Self-hosted KV cache | 自托管模型的 attention KV block | 仅兼容的同模型运行时 | vLLM APC；需要分层/跨实例时 LMCache |

同一套 Valkey 技术可以承载其中几层，但必须使用不同 namespace、TTL、容量与淘汰策略。客户 cache hit、RouterDC embedding hit、Provider cache hit 是三种不同指标，不能合并为一个 `cache_hit`。

## 统一上下文层

### Canonical state 是唯一真相

内部不能直接把 OpenAI Responses 或 Anthropic Messages 当作权威格式。应使用最小的中立 typed parts：

- system/developer/user/assistant 内容；
- text、image、file、reasoning、refusal 等 part；
- 有顺序的 tool definition；
- tool call batch、call ID、完整 JSON 参数；
- tool result、错误、取消和副作用状态；
- 客户请求的虚拟 thinking/effort；
- finish reason、usage、response/stream 状态；
- compaction 后的当前有效上下文边界。

OpenAI 官方把普通生成请求描述为独立、无状态，也提供客户端完整回传历史、`previous_response_id` 和 Conversations 三种状态管理方式。[OpenAI Conversation State](https://developers.openai.com/api/docs/guides/conversation-state)

这说明 `previous_response_id` 是一种协议续接方式，不应成为 Auto 的唯一状态。若下一轮切换到只提供 Anthropic Messages 的模型，Auto 必须能从 canonical state 重新渲染完整有效上下文。

VSR 的 `responsestore` 已定义 `ResponseStore`、`ConversationStore`、memory/Redis backend，并能把 response 加入 conversation，适合复用为 OpenAI Responses 风格的存储底座。[VSR Response Store](https://pkg.go.dev/github.com/vllm-project/semantic-router/src/semantic-router/pkg/responsestore)

但虚拟模型还需要在它上面验证或补充：tenant/virtual-model namespace、response 与 conversation link 的原子提交、Provider artifact envelope、流式 incomplete 状态和严格的父状态匹配。无需重写存储引擎，只补虚拟模型不可缺少的领域语义。

### Provider 私有状态只分支保存

以下状态不能强行转成通用 reasoning：

- Anthropic thinking/redacted-thinking block 与 signature；
- OpenAI reasoning item、`encrypted_content`、Provider response/conversation ID；
- DeepSeek 工具调用历史中的 `reasoning_content`；
- Provider 托管文件、容器或工具的不可移植引用。

切换模型时，目标模型从 canonical facts、工具轨迹和当前任务重新 reasoning。原 Provider artifact 继续保存在对应 branch；以后切回且仍符合协议时可以重用。只有当前流或 tool call 尚未形成完整、可移植的 canonical item 时，才暂时保持当前 attempt 的 Provider 粘性。

Anthropic 官方进一步要求：切换到另一个模型时，应从发给新模型的旧 assistant turns 中移除旧模型产生的 thinking/redacted-thinking blocks，因为这些 block 与生成它的模型绑定。中间层仍可把原始 block 保存在旧 Provider branch，但不能投影给新模型冒充可续接思维。[Anthropic Thinking](https://platform.claude.com/docs/en/about-claude/models/extended-thinking-models)

## Prefix cache 与工具链

### Anthropic

Anthropic 缓存的是 `tools -> system -> messages` 的完全相同前缀，支持自动 caching 或显式 `cache_control`；默认 TTL 为 5 分钟，也有 1 小时 TTL。[Anthropic Prompt Caching](https://platform.claude.com/docs/en/build-with-claude/prompt-caching)

其工具文档明确给出了级联失效边界：修改 tool definitions 会使 tools/system/messages 全部失效；改变 `tool_choice`、并行工具开关、图片或 thinking/effort 至少使 messages cache 失效。[Anthropic Tool Use with Prompt Caching](https://platform.claude.com/docs/en/agents-and-tools/tool-use/tool-use-with-prompt-caching)

因此 Anthropic renderer 应：

- 稳定排序并确定性序列化 tool schema；
- 把长期稳定的 tools/system 放在最前；
- 自动或显式标记最后一个稳定 breakpoint；
- 在 Agent tool loop 中完整保留 thinking + tool_use + tool_result 的顺序；
- thinking/effort 改变时按该模型的真实规则预测失效，不用统一猜测。

### OpenAI

OpenAI Prompt Caching 对合格模型自动启用，命中要求 exact prefix；instructions、tools、schema 和共享上下文应稳定放在前面，变量放在后面。当前官方文档说明 GPT-5.6+ 的最小可缓存前缀为 1,024 tokens，并支持显式 cache breakpoint；`prompt_cache_key` 帮助把共享长前缀路由到合适机器，真实命中通过 `cached_tokens` 等 usage 观测。[OpenAI Prompt Caching](https://developers.openai.com/api/docs/guides/prompt-caching)

`prompt_cache_key` 不是可以导出或跨 Provider 搬运 KV 的句柄。使用 `previous_response_id` 或 conversation state 也只是 OpenAI 的状态机制，不等于 Auto 的 canonical state，更不能让其他 Provider读取 OpenAI 的内部 cache。

OpenAI 还明确区分了 response state 与 prompt cache：Response 默认保存 30 天，Conversations 中的 items 则持续存在到主动删除；使用 `previous_response_id` 时，链上的历史输入 token 仍然计入输入费用。Auto 因此必须分别记录“会话状态是否存在”和“本轮物理 prompt cache 是否命中”，不能从前者推断后者。[OpenAI Conversation State](https://developers.openai.com/api/docs/guides/conversation-state)

### DeepSeek

DeepSeek Context Caching on Disk 默认自动启用，以 64 tokens 为存储单元，按 API 用户隔离，未使用条目通常会在数小时到数天内清理，usage 返回 cache hit/miss tokens；官方明确说明不保证 100% 命中。[DeepSeek Context Caching on Disk](https://api-docs.deepseek.com/news/news0802/)

DeepSeek 没有客户端 cache breakpoint 或可迁移 KV handle。我们的工作是保持 rendered prefix 稳定、读取真实 usage，并在 thinking + tool call 历史中完整回传它要求的 `reasoning_content`。[DeepSeek Thinking Mode](https://api-docs.deepseek.com/guides/thinking_mode/)

即使使用 DeepSeek 官方提供的 Anthropic-compatible endpoint，也不能继承 Anthropic 的 cache 控制语义。其官方兼容表标明 tools、messages、tool_use/tool_result 上的 `cache_control` 均会被忽略；DeepSeek 仍使用自己的自动 context cache。这证明协议外形相同不等于 Provider cache 方言相同。[DeepSeek Anthropic API](https://api-docs.deepseek.com/guides/anthropic_api/)

### 工具链的共同规则

工具链能否持续命中，主要取决于“只追加、不改写稳定前缀”：

1. 固定 tools 的顺序和 JSON Schema 序列化；
2. 固定 system/instructions 与虚拟模型 contract；
3. 每轮追加完整 assistant tool call 和对应 tool result；
4. 不把 request ID、时间戳或随机字段插入稳定前缀；
5. Agent compact 后，以 compact 后的新 active context 作为新前缀，不偷偷恢复旧历史；
6. tool definition、effort、协议 profile 或 adapter render version 变化时，从准确的差异位置失效。

## 请求粘性边界

Auto 不应做“会话固定模型”，也不能缓存上一轮 winner。正确边界是：

- 每个完整新请求都让 RouterDC 重新排序；
- 同一 attempt 从选中 Provider 到流式结束保持固定，不能在流中换模型；
- 未完成的 tool-call JSON、未决副作用或 Provider 托管工具会形成短暂的执行粘性；
- 完成并提交为 canonical item 后，下一轮可再次选择任意合格候选；
- 已有 Provider prompt cache 作为可量化的 TTFT/成本收益进入 RouterDC，不能成为硬锁；
- 质量收益明显时允许切模，质量接近时才让 cache affinity 影响排序；
- A -> B -> A 时，A 的 cache 仍在其 TTL/隔离域内就可能再次命中，但只能依据真实 usage 校正，不能承诺。

这样既保留“每轮智能选模”，也不浪费已建立的 Provider prefix。

## 哪些可以统一，哪些必须保留差异

### 可以统一

- 对外始终返回 `model: coding-auto`；
- canonical typed parts 与当前有效上下文；
- tool call/result 的逻辑配对；
- thinking/effort 的虚拟档位；
- tenant-scoped exact canonical prefix identity；
- customer cache read/write/miss 价格与 usage；
- Provider cache usage 的规范化观测字段；
- RouterDC 使用的 cache forecast、TTFT、成本和置信度；
- 错误、流式、计费和审计契约。

### 不能统一成同一种数据

- 不同模型 tokenizer 与物理 cache token 数；
- Anthropic breakpoint、OpenAI implicit/explicit cache、DeepSeek自动磁盘 cache；
- Provider TTL、隔离域和淘汰规则；
- Provider 私有 reasoning/continuation；
- 远程模型的 KV tensor；
- OpenAI `previous_response_id` 与 Anthropic完整 Messages 的状态语义；
- Provider actual cache cost 与客户 virtual cache price；
- RouterDC embedding 与 LLM prompt KV。

中间层应统一控制面和客户契约，而不是抹平数据面的真实差异。

## 成熟组件选型

| 组件 | 直接复用 | 不让它负责 |
| --- | --- | --- |
| Valkey | canonical/session 热状态、virtual prefix entitlement、Provider forecast、embedding L2；按用途分实例或至少分 namespace | 不存远程 KV，不作为最终财务账本 |
| 现有 SQL billing ledger | 每请求不可丢的 virtual/provider usage、收费、幂等和审计证据 | 不承担高频 embedding/prefix lookup |
| VSR Response Store | Responses/Conversation 接口和 Redis backend | 不定义整个 Auto canonical schema，不负责客户缓存计费 |
| VSR RouterDC + memoization | 完整 routing view、embedding、候选排序 | 不拥有会话真相，不缓存最终 winner |
| `singleflight` | 合并同一 stable unit 的并发 embedding miss | 不做分布式持久化 |
| vLLM APC | 自托管单模型引擎内 exact-token prefix KV | 不服务远程 Claude/DeepSeek |
| LMCache | 自托管兼容模型/运行时的 CPU、NVMe、远端和跨实例 KV | 不做跨模型、跨远程 Provider KV 转换 |
| GPTCache / VSR semantic cache | 仅供明确无工具、单轮、可重放场景以后评估 | Agent 主路径禁止 |

LMCache 官方架构是 serving-engine connector：cache miss 时模型照常计算 KV，再由 connector 存储；后续可跨请求、兼容实例按 chunk 查找。[LMCache Architecture](https://docs.lmcache.ai/developer_guide/architecture.html)

VSR semantic cache 与 GPTCache 都保存并返回先前生成的 response；这会绕过本轮模型执行。VSR cache 接口包含 `FindSimilar` 和 `UpdateWithResponse`，GPTCache 也明确以 embedding 查找并重放答案。[VSR Cache Package](https://pkg.go.dev/github.com/vllm-project/semantic-router/src/semantic-router/pkg/cache) [GPTCache](https://github.com/zilliztech/GPTCache)

对于仓库状态、工具副作用和测试结果会持续变化的 Agent，这不是 prompt cache，而是高风险旧答案重放。GPTCache README 还明确说明项目不再新增 API/model adapter，因此不适合作为当前快速变化的协议主链。

## Virtual exact-prefix 层

为了让客户不因内部切模而看到 cache usage 和价格随机跳动，Auto 可以维护独立于物理 Provider 的虚拟 prefix entitlement：

```text
HMAC-SHA256(
  tenant scope,
  virtual contract + cache policy + tokenizer version,
  ordered canonical typed parts,
  tools + system + active messages,
  resolved virtual effort,
  canonical schema version
)
```

它必须是 exact match，不能使用 RouterDC embedding 做近似命中；也不绑定物理 Provider，否则失去虚拟模型意义。Valkey 保存带 TTL 的 entitlement/index，SQL billing ledger 保存每个请求最终采用的 virtual read/write/miss tokens 和 Provider actual usage。

虚拟 hit 而物理 miss 时，客户仍按公布的虚拟规则收费，差额由平台承担；物理 usage 只用于 RouterDC 成本判断和内部毛利。这要求正式定价前用真实四模型流量测完整的 `virtual hit / physical miss` 矩阵。

Valkey entitlement 应 tenant 隔离、HMAC key、原子提交、禁止 eviction；RouterDC embedding L2 是可重建缓存，可以使用淘汰策略，不能与计费 entitlement 共用同一容量策略。

## 演进路径

### Phase 1：上下文先正确

- 定义最小 canonical typed parts 和 Provider artifact envelope；
- 接入 VSR Redis Response Store，验证重启、双副本和 tenant namespace；
- 完成 OpenAI/Anthropic 非流式、流式、并行工具、reasoning continuation round-trip；
- DeepSeek 当作 OpenAI-compatible Provider profile 单独验证其 thinking/tool 方言。

### Phase 2：充分利用远程 Provider cache

- 为每个 candidate profile 建立 deterministic renderer version；
- Anthropic 实现正确 breakpoint/TTL 与 usage；
- OpenAI 保持 exact prefix、cache key，并归一化 cached tokens；
- DeepSeek 读取 hit/miss tokens；
- 跑 cold、warm、工具追加、effort变化、A→B→A 切模矩阵。

### Phase 3：RouterDC embedding cache

- stable semantic unit，而不是固定 24 KiB 全文 chunk；
- 内存 L1 + Valkey L2；
- singleflight 合并并发 cold miss；
- 响应和工具结果完成后异步预热；
- 每轮重新形成多视图并评分，不缓存 winner。

### Phase 4：Virtual cache entitlement 与统一计费

- 确定虚拟 tokenizer、最小 cache block、TTL 和公开价格；
- Valkey exact-prefix quote/commit；
- SQL billing ledger 同时保存 virtual 与 Provider usage；
- 故障注入验证 Valkey 不可用、TTL、重启、重复请求和结算异常；
- 用真实成本证明虚拟 cache 价格不会系统性亏损。

### Phase 5：自托管优化

- 单实例先启用 vLLM APC；
- 只有跨实例、GPU容量或重启复用成为瓶颈时引入 LMCache；
- KV key 和部署严格绑定 model/tokenizer/runtime/parallel layout；
- 同模型多副本再考虑 cache-aware pod routing。

### 暂不进入 Agent 主链

- GPTCache、VSR semantic response cache；
- 自动对话摘要/compaction；
- 跨租户 prompt/embedding 共享；
- 跨远程 Provider KV 迁移；
- 会话固定 winner 或缓存上一轮选模结果。

## 验收指标

- canonical/协议 round-trip 正确率；
- tool call/result 配对与副作用不重复；
- Provider cache read/write/miss token 对账；
- virtual/physical cache 四象限与毛利；
- RouterDC embedding L1/L2 hit、singleflight shared、encoded bytes；
- route latency、TTFT、TPOT p50/p95/p99；
- A→B→A 切换后的任务成功率与 cache 成本；
- compaction 后 RouterDC 与物理模型看到相同 active context；
- Valkey eviction、replication lag、故障恢复与 namespace 隔离；
- EvalScope Agent 任务成功率和每成功任务成本。

## 最终推荐

Auto 中间层应该统一的是“状态所有权与客户体验”，不是强行统一物理模型内部实现：

1. new-api 拥有 canonical state、虚拟 prefix 和商业契约；
2. VSR 拥有 routing view、embedding cache 与候选决策；
3. Provider adapter 拥有确定性协议投影和原生 cache 控制；
4. 远程 Provider拥有真实 prompt KV；
5. vLLM/LMCache 只拥有未来自托管模型的 KV；
6. SQL ledger 拥有最终账单真相。

这样每一轮都能智能切换模型，又不会丢工具链、上下文或虚拟模型身份；缓存能够降低 RouterDC 和 Provider prefill 成本，但不会变成阻止切模的会话粘性。
