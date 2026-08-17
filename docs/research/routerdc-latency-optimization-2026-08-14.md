# RouterDC 完整语义视图延迟优化与真实 Benchmark 方案

日期：2026-08-14  
范围：new-api 当前固定在 VSR commit `dcfe31d59a3211c3eae09737c779de09d7af921d` 的数据面；只讨论路由计算，不把上游模型生成时间混入。资料采用本仓库实测、VSR/模型源码与文档、Hugging Face TEI、ONNX Runtime、OpenVINO、vLLM 的一手资料。

## 先纠正一个数字

仓库报告中的“RouterDC 约 9.2 秒”是 `general-coding` **四个 Agent 轮次的路由耗时总和**，不是每个请求都需要 9.2 秒。单轮随完整轨迹增长，从约 0.708 秒升到约 4.046 秒；`quick-edit` 从 0.732 秒升到 3.756 秒。协议转换四轮合计仅 7ms。[当前实测报告](../../docs/reports/auto-route-data-plane-2026-08-14.md)

因此现状应表达为：

| 指标 | 当前观测 |
|---|---:|
| 四轮 RouterDC 累计 | 约 9.0–9.2s |
| 第一轮 | 约 0.7s |
| 第四轮 | 约 3.8–4.4s |
| 四轮请求协议转换 | 7ms |

问题不是固定网络往返，而是每轮重新编码不断增长的完整语义视图。

## 当前实现审计

当前部署配置为 307M 参数的 `mmbert-embed-32k-2d-matryoshka`、Candle backend、CPU、22 层、768 维，并预加载候选向量；Docker 默认构建 Candle，且明确用 stub 移除了 OpenVINO binding。[config.yaml](../../deploy/semantic-router/config.yaml) [Dockerfile](../../deploy/semantic-router/Dockerfile)

RouterDC 官方设计是在请求 embedding 与预先初始化的模型描述/capability embedding 之间做 cosine similarity 和 temperature softmax；4–6 个候选的线性打分不是 9 秒来源。[RouterDC 官方文档](https://vllm-sr.ai/docs/tutorials/algorithm/selection/router-dc/)

本仓库 full-conversation patch 做了正确但昂贵的事情：[0001-router-dc-full-conversation.patch](../../deploy/semantic-router/patches/0001-router-dc-full-conversation.patch)

1. 把完整 canonical request 展平成 semantic view；不脱敏、不截断；
2. 按固定 24KiB UTF-8 byte chunk 顺序调用 scalar `embeddingFunc(text)`；
3. 对 chunk embedding 按字节数加权平均并归一化；
4. 以 SHA-256 保存最多 2,048 个向量，FIFO 淘汰。

其性能限制是：

- 小于 24KiB 的 Agent 轨迹每次追加都会改变唯一 chunk，命中率为零；
- 大轨迹只有已经填满的前缀 chunk 可命中，尾部 chunk 每轮仍重算；
- 多个 miss 串行编码，没有 request-level batch；
- 同一 digest 的并发 miss 会各自完成昂贵 embedding，写入时才二次检查，缺少 singleflight；
- 没有 tokenization、queue、inference、pooling、cache hit/eviction 的阶段指标；
- cache key 没显式包含 encoder revision、layer、dimension、pooling/normalization 和 semantic-view schema revision。

固定 24KiB cache 保留了当前 v1 的数值语义，但短上下文几乎无收益。曾把 chunk 改为 2KiB 后第四轮约从 4.0s 降到 1.4s，却改变 pooled embedding 和最终模型，故正确地被回退。这说明“更细 chunk”不是透明性能开关，而是 RouterDC-v2 算法变更。

### 现场日志已经区分出三种不同收益

| 机制 | 现场证据 | 解决什么 | 不能解决什么 |
|---|---|---|---|
| exact full-view/chunk memo | 同一完整请求首次 889ms，随后精确命中为 2ms/7ms | 完全相同的 semantic chunks 不再编码，且不改变 v1 数值语义 | Agent 追加一轮后，未填满的尾 chunk 改变；短轨迹仍近似全 miss |
| stable-unit memo | 当前只有模拟结果，编码字节减少 70.7%，尚无真实时延/质量结论 | 让已完成的 message/tool units 在追加轮次继续复用 | 聚合表示不同于 v1，必须 shadow 验证 RouterDC 质量 |
| singleflight | 两个几乎同时到达的相同 cold miss 分别耗时 1,515ms/1,547ms，两者都执行了 embedding | 合并同 key 的并发冷 miss，降低 CPU/queue 和 burst 尾延迟 | 不减少单个 leader 的冷计算时间，也不增加跨轮命中 |

另有完整长轨迹单轮 4,052ms，与报告的第四轮增长一致。真实 provider 同期曾等待 135–217 秒，这属于上游生成而不是 RouterDC；正式路由 benchmark 必须使用 `semantic-router-fixture` 或 selection-only fixture 隔离 upstream，否则端到端数字会污染路由结论。

## 最值得验证的方案

### P0：先把 9.2 秒拆开

在更换 runtime 前必须增加内部 span/metric：

```text
route_total
  semantic_view_build
  stable_unit_canonicalize
  hash_and_lookup
  singleflight_wait
  embedding_queue
  tokenize
  inference
  pool_and_normalize
  candidate_score
```

现有 `x-vsr-routing-latency-ms` 只给总路由时间，[0003-routing-latency-header.patch](../../deploy/semantic-router/patches/0003-routing-latency-header.patch) 无法判断是 tokenization、Candle CPU inference、串行 chunks 还是锁/排队。详细阶段数据应进 Prometheus/trace 和管理员评测记录，不暴露物理模型身份给客户。

### P1：稳定语义单元 exact memo + singleflight + miss batch

把 virtual model 的 canonical parts 作为稳定单位：system/instructions、每个 user/assistant content、完整 assistant tool-call batch、每个 tool result、当前请求。缓存的是这些单位的 embedding，不是最终回答，也不是最终路由选择。

```text
key = SHA-256(
  virtual-model routing revision,
  encoder model + immutable revision,
  layer + dimension + dtype,
  tokenizer + pooling + normalization revision,
  semantic-view schema + unit kind,
  canonical unit bytes
)
```

每轮只收集 miss 单元，用一次 batch 编码；相同 key 的并发请求由 `golang.org/x/sync/singleflight` 合并。候选模型描述向量继续只在启动/配置 revision 变化时预计算。缓存命中后仍重新执行 hard eligibility、候选健康/成本和 RouterDC score，绝不能缓存最终 winner。

这个方案保留**完整信息**，但把“逐单元 embedding 后聚合”替代了“拼接文本分 chunk 后聚合”，所以不是数学等价优化。必须在更新唯一生产实现前，用同一评测集与冻结基线对比选模和任务质量。mmBERT 是 ModernBERT encoder，完整输入的向量依赖双向上下文，不能像 causal LLM KV cache 那样在追加 token 后无损复用一个未完成 chunk。[mmBERT 官方模型卡](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka) [BERT 原论文](https://arxiv.org/abs/1810.04805)

现有 Demo 的五轮模拟编码字节减少 70.7%。若 9.2s 完全与编码字节线性，四轮累计理想值约为 `9.2 × 29.3% = 2.7s`；但这是待验证假设，不是 SLA。更诚实的首轮目标是保持约 0.7s，后续增量轮只随新增单元增长，第四轮 p50 争取低于 1.0s，四轮累计 p50 低于 3s。

### P1：直接利用当前模型的 2D Matryoshka 能力

当前配置使用 `target_layer: 22`、`target_dimension: 768`。模型官方提供独立 ONNX 的 layer 6/11/16/22，并报告在其 AMD MI300X、FP16、batch=1 环境中：layer 16 为 1.49×、约 90%模型卡质量；layer 11 为 2.33×、约 75%；layer 6 为 4.44×、约 56%。这些是供应商特定 benchmark，不能外推到当前 CPU，但提供了无需换 embedding 模型的 A/B 轴。[mmBERT 官方模型卡与 ONNX 导出](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka/blob/main/README.md)

推荐先测 22L/768d 对 16L/768d；11L 和 6L 只作为探索臂。降维到 256d 的官方存储/相似度质量保持较好，但不会减少 encoder 主体计算，因此主要降低 cache memory 和候选打分带宽，对当前 4–6 候选不会解决 9.2 秒。

### P1/P2：本地 embedding runtime A/B

| 组件 | 许可证 | 能力与适用性 | 集成成本/风险 |
|---|---|---|---|
| 当前 VSR Candle | Apache-2.0 | 零新增服务；先加稳定单位、batch/singleflight，可区分算法收益与 runtime 收益 | 最低；当前 query patch 的 scalar 接口需扩为 batch |
| Hugging Face TEI | Apache-2.0 | ModernBERT、CPU/NVIDIA/AMD；token-based dynamic batching、Flash Attention/Candle/cuBLASLt、OTel/Prometheus；提供 OpenAI-compatible `/v1/embeddings` | 中；VSR 最新版支持 remote OpenAI-compatible embedding，先确认 pinned commit；需常驻 sidecar、背压与网络超时 |
| ONNX Runtime | MIT | 官方 mmBERT 已提供 ONNX；graph optimization、transformer fusion、profiling、CPU/GPU EP；可测 FP32/FP16/INT8 | 中高；需实现/复用 tokenizer+pooling，固定 revision；量化可能降低质量或反而变慢 |
| OpenVINO | Apache-2.0 | Intel CPU/GPU 可用 LATENCY/THROUGHPUT hints、async streams、auto batching、`benchmark_app` | 中高；当前 Docker 主动 stub 掉 binding，优先以 ONNX/OpenVINO 独立服务 A/B，不能直接开配置 |
| vLLM pooling | Apache-2.0 | OpenAI-compatible embedding 和并发调度，适合已有 GPU/vLLM 运维栈 | 暂不优先；官方明确 pooling 主要为便利，不保证比 Transformers/SentenceTransformers 更快 |

TEI 官方说明其 token-based dynamic batching、优化内核和 Prometheus/OTel 能力，并允许配置 tokenizer workers；OpenAI-compatible endpoint 可直接接 VSR remote embedding。[TEI 总览](https://huggingface.co/docs/text-embeddings-inference/main/en/index) [TEI Quick Tour](https://huggingface.co/docs/text-embeddings-inference/quick_tour) [TEI CLI](https://huggingface.co/docs/text-embeddings-inference/en/cli_arguments) [VSR remote embedding 配置](https://vllm-sr.ai/docs/installation/configuration/)

ONNX Runtime 的 transformer optimizer 支持 graph fusion/FP16，并提供 benchmark/profile 工具；CPU INT8 建议从 S8S8 QDQ 开始，但官方明确量化收益取决于硬件，quantize/dequantize 开销可能使它更慢，所以必须同时测最终路由质量和延迟。[ORT Transformer Optimizer](https://onnxruntime.ai/docs/performance/transformers-optimization.html) [ORT Quantization](https://onnxruntime.ai/docs/performance/model-optimizations/quantization.html) [ORT Threading](https://onnxruntime.ai/docs/performance/tune-performance/threading.html)

OpenVINO 应先用 `benchmark_app -hint latency` 测并发 1，再用 throughput hint/async 测真实并发；首请求包含 load/compile，服务要常驻预热。官方说明 hints 会自动选择 streams、requests，GPU 场景还可能选择 batch。[OpenVINO Benchmark Tool](https://docs.openvino.ai/2025/get-started/learn-openvino/openvino-samples/benchmark-tool.html) [Performance Hints](https://docs.openvino.ai/2025/openvino-workflow/running-inference/optimize-inference/high-level-performance-hints.html) [Latency](https://docs.openvino.ai/2025/openvino-workflow/running-inference/optimize-inference/optimizing-latency.html)

vLLM pooling 暂不列为首选，因为官方明确说主要为便利，当前不保证比 Hugging Face Transformers 或 Sentence Transformers 有性能提升。[vLLM Pooling Models](https://docs.vllm.ai/en/latest/models/pooling_models/)

### P2：安全的预计算和异步

允许异步的工作：

- 配置发布时预计算候选 model-card embeddings；ready 前必须完成；
- canonical turn/tool result 落入 virtual-model state 后，后台预热其稳定单位 embedding；
- 多个请求的 miss 通过很短的动态 batching window 合并。

不允许为了“零路由等待”先请求物理模型、稍后再决定 winner；那会增加成本、重复副作用，并让 virtual model 的调度失真。后台预热未完成时，本次路由必须等待同一 singleflight 结果或同步计算，不能降级为残缺语义视图。

### P3：分层/级联路由只作为质量实验

可以先做 cheap hard eligibility（context、tools、thinking、协议、健康）再让 RouterDC 只评分 eligible candidates；这是正确职责分层。不能用关键词/简单模型在“看起来明显”时跳过 RouterDC，否则又退回写死路由。

若将来做 coarse embedding → uncertainty gate → full RouterDC cascade，必须把它当成新 selector：固定低置信度阈值、报告升级率与 quality regret，并保证完整语义视图在需要时仍可用。当前只有 4–6 个候选，HNSW/ANN 没有收益；耗时在 query encoder，而不是 4–6 次 cosine。

## 精确 Benchmark 设计

### 对照臂

按层推进，不把所有变量一次混在一起：

1. `A0`：当前 Candle、22L/768d、24KiB v1；
2. `A1`：A0 + 阶段指标（验证指标本身无明显开销）；
3. `B1`：Candle、22L/768d、stable-unit v2 + exact memo + singleflight + miss batch；
4. `B2`：B1 + 16L/768d；探索 11L，不默认上线；
5. `C1`：TEI、22L/768d、相同 v2；
6. `C2`：ONNX Runtime/OpenVINO FP32/FP16/INT8、相同 v2。

每个实验必须 pin：VSR image digest/commit、router config hash、semantic-view schema、encoder/tokenizer revision、layer/dimension/dtype/pooling、CPU/GPU 型号、核数/NUMA、容器限制、TEI/ORT/OpenVINO 版本。

### 输入工作负载

不能只重复一个短 prompt：

| 组 | 内容 |
|---|---|
| cold first turn | 新会话，2KiB/8KiB/24KiB/32KiB/96KiB/256k virtual context buckets |
| append-only Agent | system + user → assistant tool batch → 1/8/32KiB tool result → write/test/fix，至少 8 轮 |
| middle mutation | 修改 system、tool schema、早期文件内容，验证正确失效 |
| repeated exact | 同 tenant/conversation 重放并发，测 singleflight 与 warm memo |
| cross tenant | 相同内容不同 tenant；根据缓存隔离策略确认不会泄漏/错误共享 |
| restart/eviction | router restart、cache 满、热点/冷点混合，测 warm loss和淘汰 |
| heterogeneous | quick edit、debug、architecture、billing/security、command、long tool loop，多语言代码与自然语言 |

数据至少包含现有 `eval/semantic-router/coding-agent.jsonl` 和 `cmd/agent-quality-eval` 可执行 Agent tasks，再扩充冻结 holdout；不能在 holdout 上调权重/阈值。

纯路由性能实验一律指向 `semantic-router-fixture`，使 upstream 固定、快速、可重复；真实 provider 只用于下一层端到端质量/SLO 矩阵。两类结果不得汇总为同一个 latency percentile。

### 冷/热定义

- `process cold`：新 router 进程，模型刚 load/compile；单独报告，不混入 steady state；
- `memo cold`：模型已预热，但清空 routing embedding memo；
- `warm prefix`：同会话稳定单位已存在，只追加一个新 turn；
- `singleflight burst`：同一 cold key 同时发 N 个请求；
- `steady mixed`：80/20 或真实 trace 的 warm/cold 比例，持续至少 10 分钟。

每个进程先做不计数 warmup；正式样本每格至少 30 次，尾延迟验收建议 100 次以上。case 顺序随机交错，避免热节流、供应商波动和时间趋势偏置。

### 并发矩阵

至少测 concurrency `1 / 4 / 8 / 16 / 32`，同时限制 arrival rate，区分闭环压测和生产式 open-loop：

- concurrency=1 看最低 route latency；
- 8/32 看 dynamic batch throughput、queue wait 和 p95/p99；
- 超载点看 bounded queue、429/timeout、内存和 goroutine，不允许无限排队；
- TEI/remote embedding 必须分别报告 network、queue、tokenize、inference。

### 性能指标

每个 turn 和 case 均记录：

- `route_total` p50/p95/p99，四轮/八轮累计；
- semantic view build、hash/lookup、singleflight wait、queue、tokenize、inference、pool、score；
- encoded units/tokens/bytes，memo hit/miss/eviction，singleflight leaders/waiters；
- batch requests、batch tokens、queue depth、throughput；
- CPU time/utilization、RSS、GPU utilization/memory、模型 load/compile 时间；
- timeout/error/fallback；
- `route_total - sum(stages)` 未归因时间，必须接近零。

不要用“request cache hit rate”掩盖大请求；同时报告 byte/token-weighted hit rate。

### 调度质量指标

速度臂必须与 `A0` 完整视图 FP32/22L 基线逐请求 shadow：

- top-1 winner 一致率、top-2 overlap；
- 每个候选 raw cosine/softmax、winner margin、rank correlation；
- 按 task class、context bucket、turn phase 的变化率；
- 可执行任务成功率、首次补丁通过率、tool-loop 完成率、恢复成功率；
- Auto 相对每个 fixed candidate 的 quality regret；
- 模型集中度、切换率、协议正确率、virtual-model identity mismatch 必须为零。

不能把 top-1 一致率当最终质量真值：v2 如果与 v1 不同但可执行任务更好，可以进入进一步校准；如果只变快但任务成功率、关键类 regret 或协议正确率下降，则不能上线。

### 第一阶段门槛

建议用数据门槛而不是承诺一个预估值：

- 四轮累计 RouterDC warm p50 `< 3s`、p95 `< 5s`；
- 第四轮 warm p50 `< 1s`、p95 `< 2s`；
- process-cold 单独报告，不纳入 steady SLO，但 readiness 必须等模型可用；
- concurrency=8 时 p95 不超过 concurrency=1 的 2×，无无限 queue；
- semantic view 信息完整率 100%，cache key/失效契约 100%；
- virtual model 请求/响应身份 100%；
- frozen holdout 的任务成功率不低于 A0，关键 billing/security/agent tool-loop 不允许新增失败；
- 量化/早退臂若不能通过质量门槛，即使更快也淘汰。

## 推荐实施顺序

1. **先加阶段计时与 cache 指标**，复跑现有四轮任务，确认 9.2s 的真实分解；
2. **Candle 内完成 stable-unit + singleflight + batch shadow**，先证明算法层能把重复编码拿掉；
3. **同一输入 A/B 22L 与 16L**，不要直接跳到质量只有约 56%的 6L；
4. **把 TEI 作为首个外部 runtime A/B**，因为 VSR/TEI 都有 OpenAI-compatible embedding 接口且 TEI 原生动态 batch/指标完整；
5. Intel CPU 环境再测 **ONNX Runtime/OpenVINO**，量化严格走质量门槛；
6. 只有路由 encoder 已经不再占主要时间后，才讨论级联 selector、ANN/HNSW 或更复杂的学习路由。

## 身份和职责不变

这些优化全部位于 `auto` 虚拟模型内部：

```text
Client model:auto
  -> virtual-model contract / canonical state / complete semantic view
  -> hard eligibility
  -> RouterDC embedding cache + encoder + scoring
  -> physical candidate (admin-only trace)
  -> provider adapter
  -> response model:auto
```

缓存 namespace、routing revision、上下文和 SLO 都属于 virtual model；TEI/ORT/OpenVINO 是内部可替换执行组件。任何性能优化都不能向客户暴露物理模型，也不能用残缺视图、缓存 winner 或固定 fallback 代替智能选模。

## 官方许可证

- [VSR LICENSE](https://raw.githubusercontent.com/vllm-project/semantic-router/main/LICENSE)：Apache-2.0
- [TEI LICENSE](https://raw.githubusercontent.com/huggingface/text-embeddings-inference/main/LICENSE)：Apache-2.0
- [vLLM LICENSE](https://raw.githubusercontent.com/vllm-project/vllm/main/LICENSE)：Apache-2.0
- [OpenVINO LICENSE](https://github.com/openvinotoolkit/openvino/blob/master/LICENSE)：Apache-2.0
- [ONNX Runtime LICENSE](https://github.com/microsoft/onnxruntime/blob/main/LICENSE)：MIT

模型权重、tokenizer 和镜像内其他依赖仍需逐项核查，不能由 runtime 许可证代替。
