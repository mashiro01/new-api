# 高效 LLM 路由替代方案调研

日期：2026-08-16

## 结论

当前 22 层、32K 的 mmBERT/RouterDC 不是唯一可行的在线路由形态。最稳妥的方向不是一次性替换，而是把路由拆成两条经独立认证的路径：

1. **同模型加速路径**：保持模型 revision、tokenizer、pooling、normalization 和输入语义不变，用 TEI/Metal 或 CUDA、FlashAttention、批处理和缓存降低运行时成本。这是最接近当前行为的路径。
2. **轻量学生路径**：只看有界的 routing view，用小型 encoder/classifier 直接预测 `model x effort` 的 verifier-success / regret；只有置信度足够且候选通过质量硬门禁时才采用，否则升级到 22L RouterDC 或已认证的保守 profile。

不建议把通用小 embedding 模型直接替换进当前 cosine 路由并称为“等效”。RouteLLM、Hybrid LLM 和 FrugalGPT 的共同证据是：有效路由来自针对实际模型结果训练和校准的决策器，而不只是更便宜的通用语义向量。

## “等效”的两个层次

### 严格数值等效

严格到 bitwise 的数值等效要求模型权重、tokenizer、截断、pooling、normalization、dtype、算子实现和运行时版本都一致。即使模型 revision 相同，Metal、CUDA、Candle、ONNX/TEI 之间也可能因浮点归约顺序产生微小差异，因此跨 backend 通常只能声明误差容限内的数值一致，不能默认 bitwise 一致。

对本项目，更有用的“同模型认证”应同时检查：

- 固定输入的向量维度、范数、finite 值和 cosine 误差；
- 冻结 holdout 上的候选排序一致率、top-1 flip 和 score margin；
- 最终 EvalScope verifier 成功率无回退；
- backend identity、模型 revision、tokenizer、pooling、dtype 和最大输入全部写入 attestation，禁止静默 fallback。

### 功能等效

功能等效允许向量和内部结构不同，但必须在冻结流量上维持路由契约：质量硬门禁无回退，并改善 verifier-successful task 的总成本和路由 SLO。小 classifier、蒸馏、prompt compression 和级联都属于这一类，必须重新认证，不能复用 22L embedding cache namespace。

## 一手资料结论

### 1. vLLM Semantic Router 已验证“压缩后分类”可到几十毫秒

vLLM Semantic Router 的 2026 年系统论文在 MI300X 上把 8K 请求的端到端路由从 4,918ms 降到 50ms：FlashAttention 为 127ms，压缩到约 512 tokens 后为 62ms，再加 near-streaming/zero-copy JSON 后为 50ms；16K 为 108ms。单一 domain classifier 在压缩后 16K 为 31ms。[论文](https://arxiv.org/abs/2603.12646)

其压缩器不用神经推理，而是 TextRank、位置权重、TF-IDF 和 novelty 的抽取式组合；最多处理 500 个句子，再将 classifier 输入限制为约 512 tokens。因此在线成本约为 `O(min(S,500)^2 + T)` 的 CPU 抽取，加一个固定 512-token encoder，不再随完整上下文的 attention 二次增长。

但它不是普遍无损：论文的 384 个样本中，domain accuracy 从 53.1% 升至 61.2%，PII 从 78.5% 升至 92.4%，而 jailbreak detection 从 70.8% 降至 56.6%。作者因此只对 domain routing 使用压缩，安全信号仍看完整输入。这直接支持本项目的原则：**routing view 可以压缩，但每种信号必须独立验收，安全/协议/计费硬信号不能共享有损视图。**

### 2. RouteLLM 证明轻量学习路由器可优于大分类器

RouteLLM 将问题定义为预测强模型相对弱模型的 win probability，再用阈值控制质量/成本。它比较了 similarity-weighted ranking、matrix factorization、BERT classifier 和 8B causal classifier；官方实现推荐 matrix-factorization router 为轻量方案。[论文](https://arxiv.org/abs/2406.18665)；[官方仓库](https://github.com/lm-sys/RouteLLM/tree/0b64fdafe049e596a3f5657c219329f24af24198)

重要限制：

- matrix factorization 和 similarity router 仍需为每个新 query 生成 embedding；论文使用 `text-embedding-3-small`，所以其在线复杂度是一次 embedding 加 `O(Cd)` 打分，不等于“无 encoder”。
- BERT router 固定在 512 tokens；8B causal router 最长 2048，明显不适合本项目热路径。
- 只用 Arena 数据时，所有路由器在 MMLU/GSM8K 上接近随机；加入少量领域 golden/judge 数据后才明显改善。说明我们必须使用自己的 EvalScope/verifier 结果训练，不能直接复用公开 checkpoint。
- RouteLLM 原始形式是 strong/weak 二选一；本项目的多模型、多 effort 需要改成每个 profile 的成功率/成本预测，或 pairwise 后统一排序。

### 3. Microsoft Hybrid LLM 支持“预测质量差 + 不确定性训练”

Microsoft 等作者的 Hybrid LLM 用 DeBERTa/BERT-style 单次前向预测小模型与大模型的 response-quality gap，并在测试时按阈值调节质量/成本；报告最多减少 40% 大模型调用而不降低响应质量。[论文](https://arxiv.org/abs/2404.14618)

它还用同一 query/model pair 的多次随机生成形成 soft label，以表达供应商输出的随机性。这与本项目“model + effort 是独立 profile”以及基于真实 attempt/verifier 结果校准一致。在线复杂度仍是一个有界 encoder 前向；训练成本较高，但不会在每次请求调用被路由的 LLM。

限制是其质量指标主要为 BARTScore，且“cost advantage”只是小模型调用比例，不是我们的实际 provider cost + retry/fallback cost。因此只能复用方法，不能复用其经济结论。

### 4. FrugalGPT/AutoMix 证明级联有效，但在线代价不同

FrugalGPT 学习按 query 选择 LLM cascade；论文报告匹配最佳单模型表现时最高可降 98% 成本，或同成本提高 4% accuracy。[论文](https://arxiv.org/abs/2305.05176)；[官方仓库](https://github.com/stanford-futuredata/FrugalGPT/tree/2b23e6acbd4b39f71912816640dcc59e45aa4b5e)

AutoMix 则先调用小模型并自验证，低置信时再升级；其 POMDP router 在五个数据集上以相近质量减少超过 50% 计算成本。[论文](https://arxiv.org/abs/2310.12963)

它们适合**生成后的 fallback/cascade**，但不是当前 selection-only RouterDC 的等价替代：一次任务可能调用多个供应商，增加 TTFT、尾延迟和重复 token 成本。对本项目，应先实现“轻量 router -> 重 router”的无生成级联；只有在已有输出可可靠验证、且经济模型包含失败 attempt 成本时，才考虑 provider cascade。

### 5. TEI 是保留当前模型语义的成熟运行时路径

Hugging Face TEI 官方仓库提供动态 batching、token-based batching、有界并发/backpressure、OpenAI-compatible embeddings、Prometheus/OpenTelemetry，以及 Apple Silicon 的原生 Metal 安装；Linux ARM64 Docker 明确只是 CPU，Metal 必须运行在 macOS host。它也提供 CUDA、ROCm 和 gRPC backend。[官方 README（固定 revision）](https://github.com/huggingface/text-embeddings-inference/blob/0d124dc9773be6ac5a9a57d8439aba9bbbf33273/README.md)

TEI 解决运行时和稳定性，不改变 22L/32K 模型本身的计算量。它适合作为同模型 backend profile，不能替代输入压缩或学生路由；不同 backend 仍需上述数值容限和排序认证。

### 6. 通用小 embedding 只能作为学生初始化候选

- `all-MiniLM-L6-v2` 是 6 层、384 hidden 的短文本 encoder，官方模型卡说明默认超过 256 word pieces 会截断；它是英文 sentence similarity 模型，不满足本项目多语言和长状态契约。[模型卡](https://huggingface.co/sentence-transformers/all-MiniLM-L6-v2)
- `multilingual-e5-small` 是 12 层、384 hidden、最大 512 positions 的多语言 BERT encoder，适合作为有界 routing view 的学生初始化，但不是 22L RouterDC 的现成等价物。[config](https://huggingface.co/intfloat/multilingual-e5-small/blob/main/config.json)
- BGE small 的官方模型卡显示 512-token 小模型在 MTEB/C-MTEB 有成熟基线，但英文和中文是不同 checkpoint；直接选其中一个会损害另一语言。[模型卡](https://huggingface.co/BAAI/bge-small-en-v1.5)

这些模型的在线 attention 在固定 256/512 token budget 下是常数上界；候选打分仅 `O(Cd)`。真正的质量来自以本项目 teacher logits、候选实际 verifier 成功和 physical attempt cost 进行微调/蒸馏，而不是通用 MTEB 排名。

### 7. 官方抽取压缩器的本机复验

VSR main commit `93c15dd2ffe5603510fde2d3450c89a979653bc9` 已包含独立的 `pkg/promptcompression`：TextRank、位置权重、TF-IDF 和 novelty 全部是纯 Go/经典 NLP，不调用 LLM；输入超过 500 句时做确定性均匀采样以限制 TextRank 的二次复杂度。其注释明确要求原始文本继续发给上游，压缩结果只用于 signal/classification。[官方源码](https://github.com/vllm-project/semantic-router/tree/93c15dd2ffe5603510fde2d3450c89a979653bc9/src/semantic-router/pkg/promptcompression)

在 Apple M3 Max 上排除依赖 `nlp_binding` 的集成测试后，官方 package 的 101 项纯 Go 测试全部通过。官方 benchmark 各跑 5 次：500-token 输入约 `0.256-0.263ms`，2K 约 `1.068-1.085ms`，16K 约 `5.86-5.92ms`。

使用本仓库 `agent-context-ladder.jsonl` 和 coding profile、512 estimated-token 预算重复 5 次，结果为：

| Context bucket | Original estimated tokens | Output | Compression latency range |
| ---: | ---: | ---: | ---: |
| 2KiB | 306 | 306 | `0.031-0.062ms`（预算内不压缩） |
| 8KiB | 1,120 | 499 | `0.69-1.55ms` |
| 24KiB | 3,290 | 511 | `2.40-4.82ms` |
| 32KiB | 4,378 | 512 | `3.99-7.44ms` |
| 96KiB | 13,062 | 511 | `7.50-12.00ms` |

这证明 CPU 抽取成本相对当前秒级/十秒级 22L 编码足够小，但不证明路由质量。估算 token 也不能代替 encoder tokenizer 的精确上限检查。当前固定 VSR commit `dcfe31d59a3211c3eae09737c779de09d7af921d` 尚无该 package；集成时应从上述固定官方 commit 取源码并记录 attestation，不在 new-api root Go module 中复制或重新实现算法。

集成到 fixture-only RouterDC 后，2/8/24/32/96KiB current-task 梯度冷暖均 5/5 接受。冷 routing p95 为 9.57s，暖 p95 为 43ms；10 次视图构建总计 227.6ms，而 5 次真实 embedding 总计 37.257s。这确认压缩已消除 96KiB 的 128.487s 无界路径，但 22L Candle 冷编码仍是主要瓶颈。五例全部选择 Opus，必须先处理单模型塌缩并用冻结执行结果验证质量，不能据此进入 EvalScope 结论阶段。详见 `docs/reports/routerdc-current-task-compression-2026-08-16.md`。

## 推荐架构

```text
canonical state
    |
    +--> 结构化硬门禁: protocol/tool/context/security/billing/health
    |
    +--> 有界 routing view (保留当前轮、系统约束、工具状态、历史摘要)
              |
              +--> 轻量 student: P(success | task, model, effort)
              |        |
              |        +--> 校准置信度通过 -> 在质量合格集合内最小化
              |        |                       provider + router + retry cost
              |        |
              |        +--> 低置信/OOD -> 22L RouterDC
              |
              +--> 22L 同模型 backend pool: Metal TEI -> CUDA/ROCm TEI
```

质量门禁应是单侧的：学生只有在保守置信下界仍满足该任务类的 verifier-success floor，且相对已认证 profile 的 regret 上界合格时才能自行决定。margin、entropy 或 ensemble disagreement 可作为升级信号，但阈值必须在冻结校准集上选择；不应把“90% 流量走轻量路径”设为生产配额。

训练标签建议按 `(task fingerprint, model, effort, pricing version)` 保存：

- verifier success / failure；
- teacher RouterDC score 与排序；
- input/output/cache tokens 和真实 attempt cost；
- TTFT、完成延迟、retry/fallback；
- 协议、工具、上下文长度、语言和任务类。

学生直接预测每个 profile 的成功概率与预期总成本。选择规则先筛除低于质量门槛的 profile，再在剩余集合中最小化期望总成本；这比“预测哪个模型像这个 prompt”更贴合项目目标。

## 建议的验证顺序

1. **先做同模型基线**：用官方 TEI Metal profile 验证短输入、冷热、并发、取消和 backend attestation；与现有 Metal/Infinity、CPU/Candle 比较向量误差与 routing flip。
2. **加入 routing-view compression**：复用固定 VSR 官方 `promptcompression` package，首臂使用 512 estimated-token budget；先只服务 model/effort routing，不触碰安全、协议、计费视图，并用 encoder tokenizer 精确复核上限。在冻结 holdout 上测 top-1 flip、quality regret 和 EvalScope verifier success。
3. **训练最小学生**：优先 `multilingual-e5-small` 或等量级 encoder + profile heads；同时保留一个更便宜的 TF-IDF/线性 baseline，只有学生显著优于 baseline 才增加复杂度。
4. **校准升级阈值**：报告 coverage-risk 曲线，而不是只报告平均 accuracy。任何关键任务错误、OOD、低 margin 或 backend 异常都升级；RouterDC 不可用时遵守现有 fail-closed 契约。
5. **最后做经济测评**：以 `cost / verifier-successful task`、warm/cold p95、升级率、失败 attempt 成本和任务类 collapse 为主指标，复用现有 EvalScope 基线，不再用“便宜模型调用占比”代替真实成本。

## 决策

短期最有证据、风险最低的组合是：**TEI Metal 同模型认证 + routing-only 抽取式压缩实验**。若它在冻结 EvalScope 上零关键回退，就可能把长输入路由压到百毫秒级，而无需先训练新模型。

中期目标是：**512-token 多语言学生 classifier + 低置信升级到 22L RouterDC**。22L 保留为 teacher、疑难请求路径和离线重标注器，不再成为所有 cold 请求的必经步骤。

这比直接切到任意小 embedding 更符合已确认目标：质量是硬门禁，只有质量合格后才优化 provider cost、cache、路由计算和预期 retry/fallback 的总和。
