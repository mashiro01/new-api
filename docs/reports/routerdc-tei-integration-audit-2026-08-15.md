# RouterDC 接入 TEI 审计 — 2026-08-15

## 结论

TEI 是当前最短、也更成熟的正式 embedding 服务路径，但不能把“能返回 768 维向量”当成已经等价替换。

固定 VSR commit `dcfe31d59a3211c3eae09737c779de09d7af921d` 加现有补丁后，`embedding.Provider` 已支持 OpenAI-compatible `/v1/embeddings`、multi-input batch、超时、重试和返回维度校验。因此只部署 TEI 并切换配置，RouterDC 可以先以 scalar 方式连通；正式路径仍应完成上一份调查提出的最小改造：RouterDC 直接持有 `Provider`，不再把它降级成 `func(string)`，这样真正的 batch 和请求 context 才能进入热路径。

mmBERT 的完整 22 层、768 维表示可以由 TEI 按相同的模型权重、tokenizer、final norm、masked mean pooling 和 L2 normalization 计算。这个结论是高置信的“语义与数学目标一致”，不是 bitwise 等价保证：VSR 的自定义 Candle 实现与 TEI ModernBERT backend 使用不同 attention 实现、kernel 和浮点归约顺序，scalar 与 padded batch 也可能产生小幅数值漂移。必须先做向量、RouterDC 原始分数、排名和最终任务质量的等价评测，才能替换当前 backend。

32K 不能仅靠模型卡声明。TEI 默认 `max-batch-tokens` 是 16,384 且默认允许自动截断；正式部署必须设 `--auto-truncate=false`、把 `--max-batch-tokens` 提高到至少 32,768，并用 `/info` 和边界请求证明没有截断。更重要的是，当前 TEI ModernBERT 源码仍构造 sequence×sequence attention scores；它没有 VSR 当前补丁中的 query-block 内存上界。因而 CPU TEI 的 32K 完整输入存在显著内存和时延风险，必须在目标硬件上实测 RSS、排队和 p99，不能仅凭服务启动成功进入生产。

本项目不需要并行维护两套版本。应直接在当前实现上逐层推进：先接通并完成表示等价与 32K 基线，再贯通 Provider batch/context，最后以 EvalScope 的执行结果决定是否正式采用 TEI。

## 现有能力与最短正式路径

### VSR 已经具备的接入面

`pkg/embedding.Provider` 已定义：

```go
Embed(ctx context.Context, text string) ([]float32, error)
EmbedBatch(ctx context.Context, texts []string) ([][]float32, error)
Dimension() int
Backend() string
```

现有 `OpenAICompatibleProvider` 会把 `[]string` 作为一个 OpenAI-compatible embedding 请求发送，支持 endpoint timeout/retry，并校验响应顺序与每条向量维度。`base_url: http://tei:80/v1` 会正确请求 `/v1/embeddings`。TEI 官方服务同时暴露 `/embeddings` 和 `/v1/embeddings`，OpenAI-compatible `input` 支持单条或数组；服务端会把各输入放入 token-aware dynamic batching 队列。[TEI HTTP server](https://github.com/huggingface/text-embeddings-inference/blob/main/router/src/http/server.rs) [TEI HTTP types](https://github.com/huggingface/text-embeddings-inference/blob/main/router/src/http/types.rs)

当前断点在 RouterDC wiring：`pkg/extproc/router_selection.go` 把 Provider 包成 scalar closure，并以 `context.Background()` 调用 `provider.Embed`。因此：

- 仅改配置即可完成连通性验证，但每个 chunk 仍逐条请求；
- `Provider.EmbedBatch` 已有能力不会被 RouterDC 使用；
- 客户请求取消或 deadline 不会传入远程 HTTP 调用；
- Provider 默认 10 秒 timeout 对现有长上下文数据已明显偏短。

正式路径不需要新抽象，只需让 Factory/RouterDC 直接持有现有 Provider，并把调用方 context 传入 `Embed`/`EmbedBatch`。TEI 已提供动态 batching、队列上限、并发限制、Prometheus 和 OpenTelemetry，不应在 VSR 内重复实现一套推理调度器。[TEI README](https://github.com/huggingface/text-embeddings-inference)

### 建议的单一部署配置

TEI 服务的关键启动参数应固定为：

```text
--model-id llm-semantic-router/mmbert-embed-32k-2d-matryoshka
--revision <完整且不可变的模型 commit>
--served-model-name router-mmbert-22l-768d
--dtype float32
--pooling mean
--auto-truncate=false
--max-batch-tokens <至少 32768，并由目标硬件实测确定>
--max-client-batch-size <有界值>
--max-batch-requests <有界值>
--max-concurrent-requests <有界值>
--api-key <内网密钥>
```

当前官方镜像文档列出的 CPU 版本为 `cpu-1.9`/`cpu-arm64-1.9`，生产中还应固定镜像 digest，而不是浮动 tag。[TEI README](https://github.com/huggingface/text-embeddings-inference)

对应 VSR 配置应直接替换当前本地 Candle 配置，而不是保留两条并行路径：

```yaml
embedding_config:
  backend: openai_compatible
  model_type: remote
  preload_embeddings: true
  target_dimension: 768
  endpoint:
    base_url: http://tei:80/v1
    model: router-mmbert-22l-768d
    api_key_env: ROUTERDC_TEI_API_KEY
    timeout_seconds: 60
    max_retries: 0
    dimensions: 768
```

`timeout_seconds: 60` 只适合初始完整长度评测，最终值应由目标硬件 p99 和外层请求预算确定。初始阶段建议 `max_retries: 0`：embedding 是昂贵计算，而 TEI 对断开连接后的 queued/in-flight 计算没有给出可依赖的抢占保证，自动重试可能把一次超时扩大为重复工作。

切换后应删除误导性的 `mmbert_model_path`、`use_cpu` 和 `target_layer`。远程配置不支持选择中间层；完整模型自然执行全部 22 层。未来若要使用 6/11/16 层，需启动对应的独立模型/export，并重新评测 RouterDC，不应把它视为同一表示的性能开关。

## mmBERT 表示是否等价

官方模型为 307M 参数的 ModernBERT embedding 模型，最大长度 32,768、22 层、768 维，模型卡把完整 22L/768d 定义为 100% 参考配置；中间层 embedding 需要取指定 hidden state 后执行 final norm、masked mean pooling 和 normalize。[模型卡](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka) [config.json](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka/blob/main/config.json) [sentence_bert_config.json](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka/blob/main/sentence_bert_config.json)

当前 VSR 自定义路径与目标配置是：全部 22 层、final norm、attention-mask mean pooling、768 维、不做 Matryoshka 截维、L2 normalize，并以 F32 运行。TEI ModernBERT backend 同样执行所有 encoder layer、final norm 和 masked mean pooling；OpenAI-compatible endpoint 会 normalize，`dimensions: 768` 不截维。因此在以下条件同时满足时，TEI 提供的是同一目标表示：

- 模型权重和 tokenizer 使用同一个不可变 revision；
- `--dtype float32`；
- 显式 `--pooling mean`；
- 请求 `dimensions: 768`；
- 无 truncation，输入 token IDs 完全一致；
- 候选 model-card embeddings 也全部由同一 TEI 配置重新计算。

但不能承诺逐元素完全相同。TEI 与 VSR 使用不同 ModernBERT 实现；attention kernel、padding、矩阵乘和浮点归约顺序都会带来数值误差。TEI 源码还显示 dimensions 是先截维、再归一化；当前 768 维不会触发差异，但未来降低维度会直接改变 cosine 空间和 RouterDC 分数，必须作为算法变化评测。[TEI inference core](https://github.com/huggingface/text-embeddings-inference/blob/main/core/src/infer.rs) [TEI ModernBERT backend](https://github.com/huggingface/text-embeddings-inference/blob/main/backends/candle/src/models/modernbert.rs)

如果 revision、pooling、dtype、tokenization 或 truncation 任一不一致，影响不只是向量有一点误差：所有 query/candidate cosine、winner margin 和模型选择都可能变化。若使用中间层 export，embedding 空间整体改变，现有候选向量与阈值均不得复用。

## 完整 32K 与容量边界

TEI 启动时会读取模型的 `sentence_bert_config.json`，但默认 `max-batch-tokens` 为 16,384，默认允许自动截断。源码行为是：当模型最大长度高于 batch token 上限且 `auto_truncate=false` 时拒绝启动；允许自动截断时则把有效上限压到 batch token 限制。因此 32K 的硬要求是：

1. `--auto-truncate=false`；
2. `--max-batch-tokens >= 32768`；
3. `/info` 显示 `max_input_length=32768`、`auto_truncate=false`、正确 revision/pooling/dtype；
4. 32,768-token 请求成功返回 768 维，32,769-token 请求明确报错；
5. 不以“收到向量”代替 token 边界证明。

一个 batch 若包含两条接近 32K 的输入，token budget 需要接近 65,536；是否允许这种 batch 应由内存和吞吐实测决定，而不是盲目放大。`max-client-batch-size`、`max-batch-requests` 和 `max-concurrent-requests` 必须同时有界，避免商业流量用空间换时间时变成无界排队。[TEI router configuration/source](https://github.com/huggingface/text-embeddings-inference/blob/main/router/src/lib.rs)

必须单独标记一个风险：TEI Candle ModernBERT 当前源码会构造 dense sequence×sequence attention scores，并建立 global/local mask；模型支持 32K 不等于当前 CPU backend 能经济地完成 32K。VSR 现有补丁通过 query block 控制 attention 峰值内存，TEI 这条路径不能假设具有相同性质。正式采用前必须在部署硬件上测 8K/24K/32K 的单请求与并发 RSS、OOM、queue、inference 和端到端 p99；如果 32K CPU 不能稳定通过，结论应是更换经验证的硬件/backend，而不是恢复静默截断。

## 健康、就绪与可观测性

TEI 提供 `/health`、`/info` 和 `/metrics`。`/health` 会检查 backend health，失败返回 503；`/info` 暴露 model id/revision、dtype、pooling、最大输入长度、batch 上限、auto-truncate、served name 和 TEI build 信息；Prometheus 指标可拆分 tokenization、queue 和 inference 时间。[TEI HTTP server](https://github.com/huggingface/text-embeddings-inference/blob/main/router/src/http/server.rs) [TEI router source](https://github.com/huggingface/text-embeddings-inference/blob/main/router/src/lib.rs)

部署验收应包含：

- TEI 容器 healthcheck 调 `/health`，VSR 等待 `service_healthy`；
- 启动检查 `/info`，严格比对 immutable revision、served name、dtype、mean pooling、768d、32768 和 auto-truncate=false；
- 独立抓取 TEI Prometheus，至少观察 request success/failure、tokenization、queue、inference、batch tokens 和并发；
- VSR 继续记录 route 总耗时、embedding cache hit/miss、RouterDC raw scores/margins 与 winner；
- 初期保存 TEI 的 `x-compute-tokens`、`x-total-time`、`x-tokenization-time`、`x-queue-time`、`x-inference-time`，用于把端到端慢请求定位到具体阶段。

当前 VSR remote embedding 启动 probe 是 `BestEffort`；即使 probe 失败，通用 router readiness 最终仍会被标为 ready。因此仅检查 VSR ready 不足以证明 RouterDC 可用。正式接入至少需要部署层同时检查 TEI health、`/info` attestation 和 VSR startup embedding-provider healthy 状态；随后应把 RouterDC 必需的 remote provider 失败改为 fail-closed readiness。这不是 fallback 设计：VSR/TEI 有问题就应让虚拟模型明确不可用并返回对应错误，而不是悄悄切换到另一表示。

TEI 源码把 health/metrics 作为公开路由；虽然系统始终在内网，也应通过容器网络/防火墙限制访问范围，不对商业 API 用户暴露内部模型与容量信息。

## 必须完成的评测

### 表示等价门槛

使用固定语料和不可变 revision，对当前 Candle scalar、TEI scalar、TEI batch 做同输入比较：

- 2K、8K、24KiB 和接近 32K token 的编码结果；
- 完全相同的 token IDs/token count；
- 向量维度、L2 norm、cosine similarity、max absolute error；
- scalar 与不同 padding 组合下 batch 输出的一致性；
- 所有候选 model-card embeddings 的重算一致性；
- frozen routing cases 的每个候选 raw score、margin、排名、top-1 与切换率。

容差不能在看到结果后临时放宽。先根据短输入的跨实现误差分布固定门槛，再验证长输入；一旦 winner 变化，必须进入任务执行评测，而不是用“cosine 看起来接近”直接接受。

### 32K、性能与稳定性门槛

在目标部署硬件上，以 EvalScope 驱动真实编码/Agent 请求，覆盖 2K/8K/24K/32K、cold/warm cache、并发 1/4/8/16，并记录：

- route 与 embedding p50/p95/p99；
- tokenize/queue/inference 时间和实际 compute tokens；
- 吞吐、CPU/GPU 利用率、峰值/稳态 RSS、OOM/503/timeout；
- cache hit/miss、batch size、batch tokens、padding 浪费；
- 客户取消后 VSR 是否停止等待、队列是否回落、是否产生重复计算；
- OpenAI/Anthropic 两种入口的虚拟模型身份、thinking/effort、tool loop 和流式协议正确性。

TEI 的 HTTP context 可以让 VSR 在取消后及时结束网络等待，但从当前 queue/backend 源码不能证明已排队或正在执行的计算会被抢占。报告与 SLO 应如实区分 client canceled、queued work 和 in-flight compute，不能把 HTTP 断开表述成推理已停止。

最终是否采用 TEI，应同时满足：32K 无截断且稳定、RouterDC 选择质量不退化、route p95/p99 改善、吞吐提升、资源成本可接受。调度质量使用 EvalScope 让候选模型真实执行并比较 verifier/test/tool-loop 结果；不得用手写标签或仅看 winner 分布代替。

## 推进顺序

1. 固定 TEI image digest、mmBERT revision 和部署参数，用独立 sidecar 接通现有 OpenAI-compatible Provider；不改 selector 算法。
2. 完成 `/info` attestation、32K 不截断边界测试、向量/分数/排名等价测试和目标硬件资源基线。
3. 在当前实现上让 RouterDC 直接持有 Provider，贯通 request context，并把当前同一表示的 misses 交给 `EmbedBatch`；不保留并行旧路径。
4. 重新运行相同 EvalScope routing 与执行评测，确认 batch、padding 和并发没有改变调度质量。
5. 根据实测设置 token/concurrency/queue/timeout 上限与 SLO；若 CPU 32K 不成立，直接选择经过同样验收的 TEI 硬件/backend，不以截断或隐藏 fallback 规避问题。

这条路径复用了成熟组件，但仍把“虚拟模型的完整语义、稳定身份、协议一致性和明确失败”保留在 VSR/new-api 基础设施层；TEI 只负责它擅长的 embedding 推理与批处理，不承担 RouterDC 的路由决策。
