# RouterDC embedding 热路径调查 — 2026-08-15

## 结论

当前长上下文问题不在 4 个候选的 cosine 打分，而在请求 embedding：RouterDC 把完整语义视图按 24KiB 切块，逐块、串行调用 CPU mmBERT。短于 24KiB 的 Agent 对话每次追加都会让唯一 chunk 失效；超过 24KiB 后，所有 cold miss 仍串行执行。

本轮看到的 `2KiB≈1.9s`、`8KiB≈9.16s`、`24KiB client timeout`、`32KiB≈24.17s` 与源码行为一致，但现有指标不足以把每一秒精确归因。最可能的组合原因是：

- mmBERT 是 22 层、768 维的双向 encoder；每 3 层有一层 global attention。源码虽然把 attention 按 query block 切开以限制峰值内存，但 global layer 仍要让每个 query 访问全部 keys，长序列计算量显著超线性；
- 2KiB、8KiB 和 24KiB 都是单次 native inference，不是候选数量造成的倍增；
- 32KiB 会成为约 `24KiB + 8KiB` 两次串行 inference，24.17s 与“长首块 + 尾块 + 可能的排队/等待”相符；
- 24KiB 的 timeout 只证明客户端在 deadline 前没收到结果，不证明 inference 已停止。当前请求 context 没有进入 RouterDC embedding，Candle FFI 开始后也不可中断；它会继续占用 CPU。若 32KiB 紧随其后且共享相同首块，它还可能等待前一个 singleflight leader。

因此下一层不能只调小 chunk。最小完整方案应同时完成：稳定语义单元 exact memo、miss batch、context/cancellation 贯通和有界队列；不缓存 winner，每次仍基于完整语义重新评分全部 eligible candidates。

## 源码事实

调查对象固定为 VSR commit `dcfe31d59a3211c3eae09737c779de09d7af921d` 加仓库现有补丁。

### RouterDC 热路径

`pkg/selection/router_dc.go` 当前行为：

1. `Select(ctx, ...)` 收到 context，但调用的 `embedSemanticConversation` 不接收 context；
2. semantic view 把所有非空历史消息和 query 拼接后，按固定 24KiB UTF-8 byte chunk 切分；
3. chunk 在普通 `for` 循环中逐个调用 `embedSemanticChunk`，没有 request-level batch；
4. chunk embedding 以 byte 数加权平均并 L2 normalize；
5. exact memo 和 singleflight 的 key 是 chunk SHA-256，最多保存 2,048 个向量；winner 没有缓存；
6. 注入接口仍是 `func(text string)`，既没有 context，也没有 batch。

这解释了 append-only Agent 的核心问题：在轨迹小于 24KiB 时，追加一个 tool result 也会改变整个唯一 chunk，上一轮 embedding 无法复用。形成完整前缀 chunk 后只能复用已封口前缀，变化的尾部仍要重算。

### backend 已有和缺失的能力

VSR 的 `pkg/embedding.Provider` 已定义：

```go
Embed(ctx context.Context, text string)
EmbedBatch(ctx context.Context, texts []string)
```

OpenAI-compatible provider 已把 `[]string` 作为一个 `/v1/embeddings` 请求发送，并用 request context 管理 HTTP、timeout 和 retry。这个成熟能力当前没有到达 RouterDC：`extproc/router_selection.go` 把 Provider 降成 scalar closure，并在每次调用时使用 `context.Background()`。

本地 backend 的现状不同：

- `FuncProvider.EmbedBatch` 只是顺序循环 scalar `Embed`；
- Qwen3 的 `GetEmbeddingBatched(text, ...)` 名称指 continuous batching，但每次 Go/C 调用仍只提交一个字符串，而且仅支持 Qwen3；
- mmBERT 有一个 Rust 内部 `generate_mmbert_embeddings_batch`，但没有被任何调用方使用，也没有导出为 Go/C multi-input API；它还把 `max_length` 硬编码为 8192，直接采用会静默丢失超过该 token 上限的内容，不符合完整语义要求；
- 当前 mmBERT scalar 路径不截断，直接编码全部 token，再同步进入 Candle FFI。

所以“backend 已有 batch API”的准确答案是：远程 OpenAI-compatible Provider 已有可直接复用的真 batch；当前 CPU mmBERT 生产路径没有可用的 multi-input batch。若继续本地 Candle，需要补齐 mmBERT 的批量 ABI、结果矩阵内存管理和完整长度校验；若采用 TEI 等成熟服务，则现有 Provider 已基本具备接入面。

### cancellation 的真实边界

extproc 会把 `RequestContext.TraceContext` 传给 selector，但 RouterDC embedding 随即丢掉它。当前结果是：

- 客户断开或 deadline 到达后，正在运行的 mmBERT FFI 不会停止；
- embedding loop 没有 context checkpoint，当前 chunk 完成后还可能继续启动后续 chunks；
- `singleflight.Group.Do` 的 waiter 也不能 select request cancellation；
- 远程 Provider 本来支持 HTTP context cancellation，但 RouterDC 使用 `context.Background()` 后同样失效。

第一层修复只能保证“取消后不再排队、不再启动下一批/下一块，并让 waiter 及时返回”。它不能谎称能中断已进入的同步 native kernel。要真正抢占本地 inference，需要 Rust/C ABI 接收 cancellation token，并在 transformer layer 或 attention query block 之间检查；已经发出的单个 kernel 仍只能在完成后停。另一条更成熟的路线是把 embedding 放入独立的 TEI worker，通过有界服务队列隔离 Router 进程，但仍需验证服务端是否在客户端断开后终止计算。

## 最小设计

### 1. 保留 Provider，不再降级成 scalar closure

Factory/RouterDC 直接持有 `embedding.Provider`，所有 request embedding 都使用调用方 context。候选 model-card embedding 继续在启动或配置变更时预计算，不进入请求热路径。

这一步本身不改变选择语义，只改变调用和取消能力。

### 2. 稳定语义单元

由已经存在的 canonical routing view 产生以下不可变单元：

- system/developer instructions；
- 每条 user/assistant content；
- 一次 assistant tool-call batch（含 call id、name、arguments）；
- 每条 tool result（含 call id 和内容）；
- 当前请求内容。

每个单元必须带 role、content type、顺序位置和协议无关字段边界；大单元超过 encoder 上限时按 UTF-8 安全边界继续分段，所有段都参与聚合，禁止截断、摘要或脱敏。缓存 key 至少包含 canonical-view schema、unit kind、encoder/tokenizer immutable revision、layer、dimension、dtype、pooling/normalization 和 canonical bytes。

缓存的是 deterministic unit embedding，不是整次响应，也不是 winner。每次请求仍执行 eligibility、候选健康约束、RouterDC score 和 winner 选择。

必须明确：从“拼接后的 24KiB chunks”改成“逐语义单元 embedding 后聚合”会改变选择语义。mmBERT 是双向 encoder，拆开后失去跨消息 token attention；即使所有文字都保留，也不与当前向量数学等价。单元边界、role tag、分段方式、byte/token 权重、聚合顺序中的任一变化，都必须视为 selector 算法变化并交给 EvalScope 验收，不能包装成透明 cache 优化。

### 3. miss batch 与 singleflight

建议的数据流：

```text
canonical units
  -> exact cache lookup
  -> per-key singleflight leader/waiter
  -> leaders 进入有界 dynamic batch queue
  -> EmbedBatch(ctx, misses)
  -> 按 key 回填 cache/唤醒 waiters
  -> deterministic pooling
  -> RouterDC candidate scoring
```

dynamic batch window 应很短并设最大 units/tokens，而不是只限制请求数；按相近 token length 分桶，避免一个长单元让整个 batch 大量 padding。取消的排队项在 dispatch 前剔除。一个 waiter 取消不能取消仍被其他 waiter 需要的共享 leader；可使用 `DoChan + select` 让该 waiter 返回。不要为追求 batching 建无界队列。

对本地 mmBERT，现有未使用 batch helper 只能作为参考，不能原样启用：8192 token 截断必须移除，改为显式校验模型的 32768 token 上限并由上层完整分段；同时要验证 batch padding mask 和 scalar 输出的一致性。优先对比复用现有 OpenAI-compatible Provider 接 TEI，因为它已经提供真正 multi-input、timeout/retry 和 HTTP cancellation，能少维护一套 native ABI。

### 4. cancellation checkpoints

至少检查：构建 semantic units 前、cache/miss 后、入队前、batch dispatch 前、每个 batch 完成后、pool/score 前。远程调用必须使用 request context。对当前不可抢占的 Candle 调用，指标必须区分：

- client canceled；
- queued work canceled；
- in-flight native work continued；
- canceled 后额外启动的 chunks/units（目标为 0）。

## EvalScope 验收

不能再用手写 winner 或模型分布判断“智能”。每层变化都应在同一固定输入、同一候选集合上保存 raw scores 和实际执行结果。

### 不改变选择数学的改动

context 贯通、bounded queue、exact memo/singleflight 和对当前 chunks 的等价 batch，需要满足：

- scalar 与 batch embedding 的 cosine/每维误差在预先固定容差内；
- frozen routing cases 的 raw scores、排名和 top-1 保持一致；
- OpenAI/Anthropic、thinking、tool history 的 virtual-model identity 和协议正确率 100%；
- cancellation 不写入错误/部分向量，不造成 singleflight 永久等待。

### 稳定语义单元带来的算法变化

必须用 EvalScope 让四个（以后任意数量）候选从相同 canonical state 真正执行，再比较：

- verifier task success、patch/test pass、工具选择与参数正确率、tool-loop 完成和错误恢复；
- Auto 相对最佳 fixed candidate 的 quality regret，并按 quick edit、debug、architecture、billing/security、长 tool result、多语言分桶；
- top-1 变化率、top-2 overlap、rank correlation、winner margin、候选集中度和跨轮切换率；
- 任何协议/身份错配必须为 0，不能用 fallback 掩盖 RouterDC 错误。

### 性能与取消矩阵

在 fixture-only 数据面测 2/8/24/32/96KiB、接近 256k、至少八轮 append-only Agent；cold/warm prefix；并发 1/4/8/16/32。每格记录 route p50/p95/p99、encoded tokens、cache hit/miss、batch tokens、queue wait、inference、CPU time、RSS、timeout/error。

取消专项至少覆盖 cold 24/96KiB：客户端应接近 deadline 返回；排队任务应消失；当前 native 调用完成后不得再启动后续单元；CPU/queue 应回落且 cache/singleflight 不损坏。只有在加入 native cooperative cancellation 后，才可以把“in-flight 计算在 deadline 后停止”列为硬门槛。

## 推荐推进顺序

1. 先用阶段指标复测上述四个长度，记录每块 token 数、cache/singleflight、queue 和 inference，验证 24KiB timeout 后是否继续以及 32KiB 是否等待旧 leader；
2. RouterDC 改持有 Provider，贯通 context，并加入 bounded dynamic batch queue；先保持当前 chunk 表示，隔离纯基础设施收益；
3. 同一实现线上加入 stable semantic units，不保留并行旧实现；上线前由 EvalScope execution evaluation 验收选择质量；
4. 本地 Candle mmBERT batch 与 TEI 做固定硬件 A/B。以质量、route p95/p99、吞吐、CPU/RSS 和取消残余工作共同决定 backend，不能只看单请求均值。

