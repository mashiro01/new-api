# `coding-auto` 是否需要虚拟缓存层

日期：2026-08-14  
范围：面向 Claude Code、Codex、OpenCode 等 Agent 客户的商业虚拟模型；对外支持 OpenAI/Anthropic 协议，内部可在 Claude、DeepSeek 及后续任意候选间逐轮切换。

## 结论

**需要，但它应当是“虚拟缓存控制与计费层”，不是试图保存或搬运所有模型 KV 的万能缓存。**

这一层只向客户提供稳定的、与物理候选无关的 exact-prefix 缓存身份和计费语义：同一租户对同一个 `coding-auto` 规范化前缀再次请求时，按照虚拟模型公开的规则计算 cache read/write/miss。它不缓存 Agent 的答案，不代替 RouterDC，也不声称能把 Claude 的 KV tensor 搬给 DeepSeek。

推荐最小组合是：

- **Valkey** 保存租户隔离的 exact-prefix entitlement/index，负责 TTL 和原子操作；
- **new-api 现有 SQL billing ledger** 永久保存每个请求最终采用的虚拟 cache 计费证据；
- **new-api canonical state** 负责生成稳定前缀和虚拟 token 计数；
- **provider adapter** 独立管理 Anthropic `cache_control`、OpenAI cache hint/usage、DeepSeek 自动 cache usage；
- **VSR** 只负责 RouterDC embedding cache 和 Responses conversation state，二者使用独立 namespace；
- **vLLM APC + LMCache** 只在以后自托管模型时管理真实 KV。

因此这里不需要再部署 LiteLLM、Bifrost、Portkey 或 GPTCache 作为第二层网关。它们的 cache-key、TTL 和插件设计可以参考，但其主要缓存对象是完整 LLM response，与我们的客户 prefix 账本不是同一问题。

## 先把六种“缓存”分开

| 层 | 保存什么 | 首版决策 | 负责人 |
| --- | --- | --- | --- |
| 虚拟 exact-prefix / 客户计费账本 | canonical prefix 的身份、可复用 token 数、TTL、计费证据 | 建设 | new-api + Valkey + SQL ledger |
| Provider-native prompt cache | 供应商内部预计算/KV、breakpoint、usage、opaque handle | 充分利用，但不假装可控 | provider adapter + 远程供应商 |
| RouterDC embedding cache | stable semantic unit 的 embedding | 建设 L1/L2、singleflight、预热 | VSR |
| Responses / conversation state | canonical conversation、response continuation | 复用 Redis Response Store，但补充契约验证 | VSR/new-api state layer |
| Exact/semantic response cache | 已生成的完整答案或 tool call | Agent 主路径关闭 | 不启用 |
| 自托管 KV cache | 模型各层 attention KV blocks | 有自托管模型后再启用 | vLLM APC；需要跨实例时 LMCache |

这六层可以使用同一个 Valkey 技术栈，但不能共享 key、TTL、淘汰策略或命中定义。尤其不能把“RouterDC embedding 命中”写进客户账单，也不能把“客户虚拟 cache hit”伪装成供应商真的命中了 KV。

## 为什么远程 Claude 与 DeepSeek 不能迁移 KV

Anthropic 的 prompt cache 通过相同 `tools -> system -> messages` 前缀及 `cache_control` 使用，默认 5 分钟，也支持 1 小时 TTL；API 只返回 cache read/write token usage，并不提供导出 KV tensor 的句柄。[Anthropic Prompt Caching](https://platform.claude.com/docs/en/build-with-claude/prompt-caching)

DeepSeek 的 Context Caching on Disk 默认自动运行，以 64 tokens 为存储单元，按 API 用户隔离，返回 hit/miss tokens；同样没有 KV 导出接口，而且官方明确把真实缓存保存在其分布式磁盘系统中。[DeepSeek Context Caching on Disk](https://api-docs.deepseek.com/news/news0802/)

OpenAI 的 `prompt_cache_key` 是改善供应商内部 cache routing 的提示，不是客户可读取或迁移的 KV handle；extended prompt cache 本身会保存 GPU-local KV application state。[OpenAI API reference](https://platform.openai.com/docs/api-reference/responses) [OpenAI Data Controls](https://platform.openai.com/docs/models/default-usage-policies-by-endpoint)

即使供应商开放了 tensor，KV 也绑定模型权重、tokenizer、层数、attention/KV-head layout、精度、并行拓扑和运行时版本。vLLM 的 APC 只复用相同 token prefix 的模型内 block；LMCache 通过 serving-engine connector 在兼容的自托管实例间移动 KV，而不是在不同远程模型间转换 KV。[vLLM Automatic Prefix Caching](https://docs.vllm.ai/en/stable/design/v1/prefix_caching/) [LMCache](https://docs.lmcache.ai/)

所以跨模型真正能迁移的是：

- canonical conversation state；
- 工具调用与结果；
- thinking/effort 的虚拟意图；
- provider 私有 artifact 的原样分支；
- 虚拟 exact-prefix entitlement 和计费证据。

不能迁移的是物理模型内部 KV。

## 虚拟 cache 到底承诺什么

`coding-auto` 的 cache hit 应定义为：

> 在同一租户、同一虚拟模型 contract/policy 下，当前有效 canonical input 与一个仍在 TTL 内的已提交前缀逐 token 完全相同。

它不是语义相似命中。模型切换不会让这个虚拟 entitlement 失效，因为客户购买的是 `coding-auto`；但模型切换可能令物理 provider 冷启动，这部分成本由平台承担，并作为 RouterDC 的切换成本，而不是突然改变客户价格。

这要求虚拟模型同时公布并版本化：

- 虚拟 tokenizer / usage 口径；
- 最小可缓存 token 数和计费 block 大小；
- 默认及显式 TTL；
- hit 是否刷新 TTL；
- cache read/write/miss 单价；
- 哪些输入字段改变 prefix identity。

具体数值应通过真实流量与供应商成本测评后确定。可以先用“最小 1,024 tokens、128-token 计费块、明确 TTL”的主流形态做实验，但在毛利和协议矩阵通过前不能当成最终商业承诺。

### 计费风险必须正面承担

物理与虚拟 cache 会出现四种组合：

| 虚拟账本 | Provider usage | 含义 |
| --- | --- | --- |
| hit | hit | 正常，平台与客户都获得收益 |
| hit | miss | 切模、TTL/淘汰或代理能力差异；客户仍享受虚拟价格，平台承担差额 |
| miss | hit | Provider 恰好复用；客户按公开 miss/write 规则，差额形成平台收益 |
| miss | miss | 正常冷请求 |

因此 provider usage 只能决定内部成本，不能回头改写已经向客户确定的虚拟 cache 价格。每次结算必须同时保留两套数字，持续观察 `virtual_cache_revenue - provider_cache_cost`。如果价差长期不可控，应调整下一个公开 policy 版本或候选预算，不能在单个请求里偷偷改变规则。

## 推荐的最小实现

```text
canonical request
  -> virtual tokenizer + deterministic canonical units
  -> tenant-scoped exact-prefix fingerprint chain
  -> Valkey lookup: virtual read/write/miss quote
  -> SQL billing reservation records quote + policy version
  -> RouterDC selects model/effort using physical-cache forecast as one项成本
  -> provider adapter renders stable provider prefix
  -> remote provider executes and reports actual cache usage
  -> SQL billing settlement persists virtual charge + provider evidence
  -> successful request commits/refreshed prefix entitlement in Valkey
```

### Key 设计

不要 hash 原始 OpenAI/Anthropic JSON，也不要把 prompt 明文放进 key。先转换成中立 typed parts，做确定性序列化，再构造链式 HMAC：

```text
unit_hash[n] = HMAC-SHA256(
  tenant_cache_secret,
  schema_version || previous_unit_hash || canonical_unit_bytes
)

key = vmcache:v1:<tenant_hmac>:<virtual_contract_hash>:<prefix_hash>
```

prefix identity 至少绑定：

- tenant/cache namespace；
- 虚拟模型 contract、cache policy 和 tokenizer 版本；
- system/instructions；
- 有序 tool definitions 与 JSON Schema；
- 有序 message、tool call/result、reasoning-visible parts；
- multimodal内容哈希；
- thinking/effort 档位及其他会改变模型输入语义的字段；
- canonical schema/render version。

它**不绑定物理 provider/model**，否则切模会破坏虚拟身份。另一个 provider-native forecast key 必须绑定 provider、credential/workspace、physical model snapshot、adapter version 和 rendered prefix，两种 key 绝不能混用。

compaction 会创建新的 active canonical prefix；旧 entitlement 保留到 TTL 到期，但不会参与 compact 后请求。未知或无法稳定规范化的扩展字段默认导致 miss，不能忽略后错误命中。

### Valkey 的职责和原子性

Valkey 提供成熟的 TTL、`MULTI/EXEC/WATCH` 和原子脚本能力，采用 BSD-3-Clause；正适合高吞吐的临时 entitlement/index。[Valkey EXPIRE](https://valkey.io/commands/expire/) [Valkey Transactions](https://valkey.io/topics/transactions/) [Valkey license](https://github.com/valkey-io/valkey/blob/unstable/COPYING)

推荐：

- 使用专用 Valkey deployment 或至少专用 ACL/namespace；客户计费依赖的实例采用 `noeviction`，不能与可随时淘汰的 embedding L2 混在同一内存池；
- 每个 prefix entry 是不可变 commitment，首次写入使用 `SET NX EX` 或单 key Lua/Function；命中与 TTL refresh 使用原子操作；
- 最长前缀查找批量 pipeline 多个 prefix checkpoint，避免逐个 RTT；计费 block 保持确定；
- entitlement 只在上游已经接受并开始产生有效响应后提交；失败在输出前不得制造 cache write；
- 同一 request ID 的 quote/settlement 由现有 SQL billing ledger 保证幂等；Valkey 不是最终财务账本；
- Valkey 不可用时，在商业契约确定前建议返回稳定的 `503 virtual_cache_unavailable`，不要静默按全价收费，也不要伪造 hit；
- 对租户使用 HMAC secret，ACL 限制 key pattern，禁止跨租户近似或全局共享。

现有 `pkg/cachex.HybridCache` 适合一般可丢失缓存，但其 Redis 关闭时会回落实例内存，且没有这个账本需要的原子 quote/commit 语义。因此可以复用项目已有 go-redis/Valkey 连接能力和 `samber/hot`，但 virtual cache ledger 应是一个很小的独立 domain module，不能直接套普通 HybridCache 后让不同副本得出不同账单。

SQL billing ledger 至少持久化：request ID、virtual cache policy/tokenizer version、read/write/miss tokens、prefix evidence hash、最终客户金额、provider reported cache usage、物理成本和异常标记。这样 Valkey TTL 到期后仍能审计历史账单。

## 成熟组件如何组合

| 组件 | 许可证 | 直接复用 | 不让它负责 |
| --- | --- | --- | --- |
| Valkey | BSD-3-Clause | virtual prefix entitlement、TTL、原子操作；embedding L2 可用独立实例 | 物理 KV、最终财务账本、语义定义 |
| VSR Response Store | VSR Apache-2.0 | Redis-backed Responses/conversation state | 客户 cache 计费 |
| VSR cache/memoization | Apache-2.0 | RouterDC embedding cache，独立 namespace | Agent answer cache、provider prompt cache |
| vLLM APC | Apache-2.0 | 自托管单引擎 exact-token KV reuse | 远程 provider、跨模型迁移 |
| LMCache | Apache-2.0 | 自托管兼容引擎的 CPU/NVMe/remote KV 层 | Claude/DeepSeek API 之间搬 KV |
| LiteLLM cache | MIT（enterprise 目录例外） | 参考 namespace、TTL、cache controls 和 Agent 风险测试 | 不再引入第二网关；不作为 billing ledger |
| Bifrost | Apache-2.0 | 参考 direct/hash 与 semantic plugin 分层 | 不把 response cache 当 prefix cache |
| Portkey OSS gateway | MIT | 参考稳定 request hash、Redis persistence | 不引入第二网关，不依赖 hosted semantic cache |
| GPTCache | MIT | 仅作为 semantic response-cache 实验参考 | 不进入 Agent 主链；项目已停止新增 API/model adapter |

VSR 官方 semantic cache 命中时会直接返回缓存 response、完全不调用上游；LiteLLM 官方也明确警告 semantic cache 面向 single-shot，多轮 Agent 会重放 stale response。[VSR response path definitions](https://pkg.go.dev/github.com/vllm-project/semantic-router/src/semantic-router/pkg/headers) [LiteLLM Caching](https://docs.litellm.ai/docs/proxy/caching)

这正是首版不能启用完整 response cache 的原因：同样的文本可能对应不同仓库状态，旧 tool call 可能产生重复副作用，命中还会绕过每轮 RouterDC 决策和真实 usage。Bifrost、Portkey、GPTCache 的 exact/semantic 模式也主要解决“直接重放答案”，不是“对同一前缀省掉 prefill 并继续生成”。[Bifrost semantic cache configuration](https://github.com/maximhq/bifrost/blob/dev/docs/deployment-guides/helm/plugins.mdx) [Portkey Gateway](https://github.com/Portkey-AI/gateway) [GPTCache](https://github.com/zilliztech/GPTCache)

## TTL、失效和删除边界

- virtual cache policy 版本变化：自然换 namespace，不扫描删除旧 key；
- canonical schema/tokenizer 变化：自然失效；
- system、tools、历史或 effort 改变：从首次差异后的 prefix 全部 miss；
- physical model/provider 切换：virtual ledger 不失效，provider-native forecast 独立失效；
- Agent compaction：新 active prefix；旧 key 等待 TTL；
- 租户删除或数据清理：删除 tenant namespace，并清理 canonical state/provider artifacts；
- HMAC secret 轮换：新 key version 生效，旧 version 在保留窗口后删除；
- Provider cache TTL/eviction：只更新物理 forecast，不篡改 virtual entitlement；
- Valkey capacity：billing instance 不允许 eviction；容量不足应告警并停止承诺新 cache write。

## 必须观测的指标

客户层：

- virtual cache read/write/miss tokens；
- longest-prefix token ratio；
- quote/commit/settlement latency 与错误；
- tenant 与 contract/policy 分布。

Provider 层：

- 实际 cache read/write/miss tokens；
- 各 provider/model/credential 的 hit ratio、TTL 生存曲线；
- cache warm/cold TTFT；
- 切模导致的预计与实际 cache loss。

经济层：

- virtual hit / physical miss tokens；
- virtual miss / physical hit tokens；
- 每成功任务 cache 收入、物理 cache 成本与 margin spread；
- fallback 多 attempt 的独立物理成本。

基础设施层：

- Valkey lookup p50/p95/p99、内存、key 数、TTL、replication lag、AOF 状态；
- billing Valkey eviction 必须恒为 0；
- RouterDC embedding L1/L2 hit、singleflight shared work、encoded bytes；
- Responses store 与 virtual ledger 分别的可用性，不能只报一个笼统的 cache hit rate。

## 上线前验证

1. 用真实 Agent manifest/EvalScope 流量重放 cold、warm、A→B→A 切模、compaction、工具变化和长上下文。
2. 对每格核对 virtual tokens、provider usage、最终账单和 margin；不能只看请求级 hit rate。
3. 注入 Valkey 超时、重启、replication lag、TTL 边界、容量耗尽，确认不会重复计费或静默改变客户价格。
4. 验证相同 prompt 的两个租户绝不共享 entitlement，也不能通过延迟或 usage 推断对方内容。
5. 证明启用虚拟层不会缓存 Agent 答案、不会跳过 RouterDC、不会改变工具和流式协议。
6. 在公布价格前，用四个当前候选跑完整成本矩阵；以后增删候选只改变内部 margin，不改变已发布 policy 的单请求规则。

## 最终判断

虚拟模型确实需要一个自己的 cache layer，否则模型身份虽然被隐藏，cache hit 和账单仍会随着内部选模跳动。但这个 layer 的核心资产是 **canonical exact-prefix identity + customer billing entitlement**，不是模型 KV，也不是旧答案。

最成熟且最简单的落地方式是：**Valkey 做高速 entitlement，现有 SQL billing ledger 做不可丢审计，VSR/供应商/vLLM 各自管理它们真正拥有的缓存。** 只需要在 new-api 写一小块不可替代的虚拟模型领域逻辑；其余存储、TTL、原子操作、Responses state、embedding memoization 和自托管 KV 都复用成熟组件。
