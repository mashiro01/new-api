# RFC 0003: RouterDC 虚拟模型运行时

## 状态

已接受，进入基线测量与分层实施。

本文取代 RFC 0002 中把语义路由视为建议、依赖固定候选计划的设计。实现采用单线迭代：生产始终只有一套当前 RouterDC；改动前保存可复现的评测基线，改动后直接更新当前实现，不长期维护并行路由路径。

## 目标

把 `coding-auto` 做成面向 Claude Code、Codex、OpenCode 等 Agent 的正常商业模型。客户购买的是一个具有稳定身份、协议、上下文、thinking/effort、工具、缓存、错误、计费和可用性承诺的虚拟模型；Claude、DeepSeek 以及以后增加或替换的任意候选只是内部执行资源。

RouterDC 的目标不是复现当前选模结果，而是在约束内提高真实 Agent 任务成功率。当前实现只作为数字基线，最终结论来自 EvalScope 等专业框架的真实执行结果。

## 不可破坏的产品约束

- 请求、响应、错误、usage 和账单始终使用公开虚拟模型身份；普通客户看不到物理模型、渠道和候选分数。
- 候选池是数据，可以有一个、四个或更多候选，不能把当前测试模型写进算法。
- 每轮都重新做资格检查、健康判断、评分和选模；可以缓存语义计算，不能缓存最终 winner。
- `coding-auto` 默认以真实任务成功率为主目标，延迟、成本、可靠性和数据策略是门槛或预算，不能用任意加权让低价抵消任务失败。
- 不使用关键词规则或固定默认模型替代智能路由；RouterDC 低置信度时选择预算内经离线评测最稳定的合格候选。
- 性能优化不得截断、脱敏或遗漏当前有效上下文，也不能将已被 Agent compact 掉的历史重新用于选模。
- 客户显式指定的 thinking/effort 必须遵守；未指定或指定 `auto` 时，RouterDC 可以联合选择模型与经过认证的 effort profile。

## 运行时结构

```text
OpenAI / Anthropic client
  -> new-api virtual-model contract
  -> neutral canonical state + provider branches
  -> hard eligibility and live readiness
  -> VSR selection-only route plan
  -> ranked physical execution plan
  -> new-api provider adapter
  -> normalized coding-auto response, usage and billing
```

这里有两个关键的深模块及其接口：

1. **new-api 虚拟模型运行时**的接口是公开模型契约。其实现隐藏认证、协议转换、状态、缓存权益、计费、候选资格、执行和响应归一化。
2. **VSR 路由模块**的接口是 selection-only route plan：接收完整 routing view、合格候选和结构化运行时信号，返回带解释的候选排序。它不持有客户身份、不执行生成、不定价，也不改写公开协议。

selection-only 接口先在固定 VSR commit 上做最小实现并验证，目标是向上游贡献；上游合并前只维护最小 patch，不在 new-api 重新实现 RouterDC。

## 协议与权威状态

首期只支持两类公开协议：

- OpenAI Chat Completions 与 Responses；
- Anthropic Messages。

某个候选只开放其中一种协议是正常情况，由出站 adapter 处理。OpenAI-compatible 只代表协议外形；DeepSeek 等供应商的 `reasoning_content`、thinking 和工具续接规则仍由独立 provider profile 描述并认证。

内部真相不是 OpenAI 或 Anthropic payload，而是最小的中立 typed parts：instructions、消息、文本、可见 reasoning、拒绝、工具定义、工具调用批次、工具结果、错误、usage 和虚拟 effort 意图。协议 adapter 在这一 seam 上做无损解析与投影。

一条会话包含：

```text
VirtualConversation(coding-auto)
  canonical_state       当前有效的中立会话事实和工具轨迹
  provider_branches     按 provider/profile 保存的不透明续接 artifact
  execution_ledger      路由、尝试、响应、usage、缓存和计费证据
```

Anthropic signature、OpenAI encrypted reasoning、provider response ID 和原生 cache handle 原样保存在各自 branch。跨模型时保证任务语义、工具轨迹和客户可见状态连续，目标模型可以重新开始内部 thinking；私有 artifact 不伪造、不翻译成另一家内部状态。切回原 provider 时，在协议允许且 artifact 仍有效的情况下继续使用。

持久续接私有状态必须依赖明确的虚拟 response/conversation 标识及严格前缀匹配。客户端只回传完整历史时，该历史足以进行语义续接，但系统不能根据相似内容猜测旧会话。Agent 发起 compaction 后，compact checkpoint 加后续消息成为新的有效上下文；旧历史只保留用于审计或恢复，不进入当前 RouterDC 视图。系统支持 compaction 协议，但不擅自替 Agent 摘要或裁剪。

首期假设单个 Agent 顺序推进会话。单轮并行工具调用受支持；会话分叉、revision/CAS 单写者和复杂并发续传延期。

## RouterDC 输入与决策

RouterDC 使用当前有效 canonical context 的完整语义内容：system/instructions、用户与助手内容、工具定义、调用和结果、可见 reasoning、最新错误、任务阶段，以及 thinking/effort 意图。

以下内容完整保存但不送入 embedding：签名、encrypted content、随机 ID、cache handle、usage、价格和协议包装。候选健康、延迟、成本、上下文、协议、数据策略和 artifact 可用性作为硬约束或结构化特征参与，不混入自然语言向量。

RouterDC 不必把所有内容压成一个平均向量。当前实现直接迭代为多视图评分：

- 任务视图：instructions 与总体目标；
- 历史轨迹视图：已完成消息、工具调用和结果；
- 当前步骤视图：最新请求、错误或工具结果；
- 能力视图：tools、thinking/effort、上下文、协议和确定性执行状态。

完整工具原文保留，同时从协议事实提取成功、失败、超时、退出码、测试/编译结果、副作用状态和剩余预算。结构化事实帮助识别当前阶段，但不手工指定哪个模型应该胜出。

RouterDC 对所有通过硬条件的候选评分。几十个候选不增加手写语义预选；只有规模达到数百且实测候选打分成为瓶颈后，才评估向量粗排。

RouterDC 返回带原因和置信度的候选排序。正常只执行第一名；仅当客户可见输出产生前发生连接失败、限流、上游 5xx 或输出前超时等安全可重试故障时，才尝试排序中的下一名。协议 4xx、权限/额度错误、安全拒绝、已开始流式输出或可能重复副作用工具时不自动 fallback。一个候选满足完整契约即可继续服务并标记内部 degraded；零个合格候选才返回虚拟模型 503。

路由普通请求硬超时初始设为 2 秒，超长上下文可设有限的 5 秒上限。超时返回 `503 auto_router_timeout`，不复用上一轮 winner，也不切换到固定模型。

## 候选与策略生命周期

新增 provider profile 必须先通过自动认证，覆盖协议转换、流式、工具和并行工具、thinking/effort、上下文与输出上限、usage/cache/计费、错误/取消、私有状态续接，以及 EvalScope 的质量和延迟门槛。认证通过后才进入 ready pool。

能力认证持续运行：偶发延迟只影响实时排序；明确且持续的协议或能力退化会让 profile 自动退出 ready pool，重新认证后恢复。实时健康、限流、排队和容量只能排除不可履约候选或在质量接近时重排，不能修改已发布的离线质量策略，也不能让低于最低质量门槛的模型胜出。

候选可以只覆盖虚拟模型能力的一部分。例如 128k 候选可服务短请求，但对 200k 请求必须在 RouterDC 前排除。不得为了纳入候选而截断或总结输入。管理侧应显示不同能力区间的候选冗余。

自定义虚拟模型只配置产品目标和约束：公开名称、候选池、上下文/输出、协议和能力、质量/速度目标、延迟与成本预算、数据策略。encoder、temperature、多视图权重和阈值属于经评测的内部策略，不直接暴露。

策略和候选池的非破坏性更新从下一轮生效，每轮 ledger 记录实际 commit、配置和 policy hash。公开上下文、协议、计费或 effort 契约的破坏性变化必须发布新的虚拟模型契约；故障候选下线立即影响新轮次。

## 空间换时间

性能优化以复用计算为主，不复用决策：

- L1 使用每个 Router 实例的大容量内存 embedding cache；
- L2 使用独立 Valkey namespace 跨副本和重启复用可重建 embedding；
- canonical message、完整工具调用批次和工具结果作为 stable semantic units；
- 同 key 冷 miss 用 `golang.org/x/sync/singleflight` 合并；
- 一轮 miss 组成 batch，完成的 assistant/tool unit 立即后台预热下一轮；
- 候选 model-card embedding 在配置发布时预计算，完成前实例不 ready；
- cache key 绑定租户范围、虚拟模型 routing revision、encoder/tokenizer revision、layer、dimension、dtype、pooling、schema 和 unit kind；
- 缓存命中后仍重新检查候选、健康、成本并重新评分。

客户语义内容最多在同一租户内精确复用，不跨租户共享；公共虚拟契约、公共工具 schema 和候选描述可全局复用。provider 私有 artifact 不进入 embedding cache。

route-plan 同时支持完整请求和增量稳定单元：正常传 unit hashes 与新增/修改内容，VSR 缺少任何 unit 时必须补齐后再决策，不能在残缺视图上选模。

生产允许独立 GPU embedding 服务。首选评测 Hugging Face TEI 的常驻预热、动态 batch 和指标能力；CPU Candle 保留为开发和低流量运行方式，而不是商业延迟目标的唯一前提。GPU 后端不可用时，不自动回落到已知违反 SLA 的慢路径。

## 虚拟缓存与统一计费

`coding-auto` 需要独立的 exact-prefix 虚拟缓存层，但它不缓存 Agent 答案，也不承诺跨远程模型搬运 KV：

- canonical state 与版本固定的虚拟 tokenizer 定义前缀、上下文占用和客户 token；
- Valkey 保存租户隔离的 exact-prefix entitlement、TTL 和原子 quote/commit；
- SQL billing ledger 保存最终计费证据；
- provider adapter 管理各自原生 prompt cache；
- RouterDC embedding cache 使用独立 namespace；
- 自托管模型以后可使用 vLLM APC/LMCache，不能套用到远程 Claude/DeepSeek。

客户按虚拟模型统一价格和虚拟 cache read/write 规则计费。物理 provider usage 只用于平台成本、毛利和路由切换成本。切模导致物理 cache miss 时，客户仍获得已承诺的虚拟缓存权益，差额由平台承担。缓存亲和性只在质量接近时影响选择，不能阻止明显有质量收益的切换。

Valkey 故障时推理 fail-open、客户计费 fail-safe：优先 L1，再尝试已有账本证据，仍无法确认则按对客户有利的缓存价格结算并记录 degraded，不在恢复后补扣。限流保护故障期成本。

## 数据策略与可观测性

每个虚拟模型统一声明 canonical state、日志、cache 和 provider artifact 的保留/删除规则，以及 provider 是否保留请求或用于训练。不包含地区维度。数据处理不兼容的订阅账号和标准 API profile 必须进入不同候选池或不同虚拟模型，不能在同一公开承诺下混用。

普通客户仅看到虚拟模型信息。管理员和评测系统可查看排除原因、候选排序、置信度、多视图贡献、fallback、policy/encoder/profile revision、缓存命中和路由阶段耗时。路由审计只保存 canonical revision、routing-view hash 和状态引用，不复制完整 Prompt 与工具结果。

必须拆分观测 `semantic_view`、canonicalize、hash/lookup、singleflight wait、queue、tokenize、inference、pool/normalize、candidate score 和 route total，并报告 p50/p95/p99、token/byte 加权命中率、吞吐、队列、CPU/GPU/RSS 和错误。

## 评测与单线发布

首先冻结当前实现的可复现基线：VSR commit/image digest、配置 hash、encoder/tokenizer、硬件、候选 profile，以及 EvalScope 质量、路由阶段延迟、缓存、候选分布和真实任务成功率。约 9.2 秒必须标明是四轮累计，单轮随上下文从约 0.7 秒增长到约 4 秒。

质量评测使用 EvalScope 等专业工具和真实可执行 verifier，不自己编造 winner 标签。离线允许多个候选从同一个 canonical state 分别执行，以获得逐轮质量、恢复、工具、延迟、token 和成本数据。训练/校准使用公开 benchmark 与专门协议回归；冻结 holdout 不参与调参，首期不使用普通客户内容训练。

允许依据离线结果训练或校准多视图 RouterDC policy，但生产只使用已经发布、可复现的固定策略，不在线自学习。新策略在离线多候选执行中完成分布、性能和质量验收，通过后直接更新唯一生产实现。

每一层改动都直接更新当前 RouterDC，并与已冻结基线对比。结果不满足任务质量、协议、身份或稳定性门槛时，继续修正或通过 Git 回退，不留下兼容开关和并行旧路径。Auto 不必每项都超过所有固定模型，但必须在质量、延迟或成本上形成可证明的综合优势，且关键 Agent、协议、账单和安全任务不退化。

初始性能目标：

- 普通 warm Agent 轮次 p50 不高于 300ms、p95 不高于 1s；
- 大工具结果或长上下文轮次 p95 不高于 2s；
- 完全 embedding 命中 p95 不高于 100ms；
- 进程冷启动单独报告，预热完成前不 ready；
- 第一工程门槛可先采用四轮 warm 累计 p50 小于 3s、p95 小于 5s。

## 延期范围

- Gemini 协议与 thought signatures；
- 会话分叉、revision/CAS 单写者和复杂并发续传；
- 自动替 Agent 执行 compaction；
- Agent answer/semantic response cache；
- 跨远程 provider 的 KV 迁移；
- 数百候选规模的 ANN/粗排；
- 线上自学习。

这些延期项不得提前污染首期 canonical interface、route-plan interface 或生产路径。
