# RouterDC Metal / Infinity 动态验证

日期：2026-08-16  
结论：`Infinity 0.0.77 + Torch MPS + mmBERT 22L/768d/FP32/mean` 已在 Apple M3 Max 上真实跑通，但**未通过正式 embedding backend 认证**。短输入性能和 CPU/MPS 数值一致性满足预期；长上下文延迟、统一内存峰值、取消和并发隔离不满足生产门槛。

## 固定身份

- 硬件：Apple M3 Max，40-core GPU，64GiB unified memory，Metal 4。
- runtime：Infinity `0.0.77`、PyTorch `2.9.1`、Transformers `4.57.6`、Sentence Transformers `3.4.1`。
- model：`llm-semantic-router/mmbert-embed-32k-2d-matryoshka@c544097d7603b10c546560e8be5d7fe0965a7909`。
- contract：22 layers、768 dimensions、FP32、mean pooling、L2 normalized、model/tokenizer max 32768 tokens。
- `model.safetensors` SHA-256：`173eb71beab911ddccf5c23d46129890894f1b741bedbf15e6d0f46084da3391`。
- `tokenizer.json` SHA-256：`5b14c7584d507951e1723f53f4e82cc76db81b7c0df3dc3c48bed45954b0277c`。
- `config.json` SHA-256：`5b6a4c3b9aadf82cdfa0fe2279d5b4b418b5c3dba40ddfa63eda5c4c32650e3e`。

所有 Python 依赖安装在 `/tmp/infinity-metal-runtime.venv`，模型位于临时目录；没有修改全局 Python，也没有调用付费生成模型。

## 正确性和短输入

Infinity 在 `device=mps`、`dtype=float32`、`pooling=mean` 下成功加载模型并提供 OpenAI-compatible embedding response。两输入 batch 返回两条 768 维向量。20 次相同短输入热请求结果：

| 指标 | 结果 |
| --- | ---: |
| warm p50 | 30.68ms |
| warm p95 | 37.60ms |
| observed max（含首次/干扰） | 592.01ms |
| vector norm | 0.99999997 |

同一短文本由同一权重分别在 CPU 和 MPS 执行，cosine 为 `1.00000012`（浮点舍入），最大逐维绝对误差 `2.68e-7`。这只证明该短输入的执行等价，不替代冻结 routing holdout。

Infinity 默认暴露 `/embeddings`；`/v1/embeddings` 返回 404。VSR 使用它时必须把 endpoint `base_url` 配到 host 根路径，或显式给 Infinity 配 `/v1` prefix，不能照搬 TEI 的 `/v1` base URL。

## 长上下文阶梯

为排除服务端并发干扰，以下数据均在独立进程、单输入、单次 MPS forward 下测得。`driver_gib` 来自 `torch.mps.driver_allocated_memory()`。

| 输入 tokens | latency | MPS driver memory |
| ---: | ---: | ---: |
| 2,047 | 342ms | 2.76GiB |
| 4,095 | 1.03s | 5.44GiB |
| 8,191 | 3.68s | 11.20GiB |
| 16,383 | 18.05s | 41.21GiB |

8K 已超过长上下文 p95 2s 目标；16K 不具备在线价值。根据实测增长和 64GiB 统一内存上限，没有继续执行 32K：在已经失败的 profile 上强行制造系统级内存压力不能增加有效认证证据。

## 稳定性否决项

在 Infinity `batch_size=2`、queue 4 的服务进程中，长输入超过 300s 客户端 deadline 后仍继续占用 inference worker；紧随其后的短请求 5s 内也无法完成。进程采样记录 physical footprint 52.8GiB、peak 64.8GiB。健康 endpoint 仍返回 200，因此普通 `/health` 不能证明 embedding data plane 可接流量。进程最终需要 `SIGKILL` 才释放资源。

另外两个契约风险尚未消除：

- Infinity 以 item 数限制动态 batch/queue，不按总 token 数实施硬上限；同一个合法 batch 可把统一内存推过安全边界。
- 当前 Transformers 对固定 tokenizer 报出 Mistral regex compatibility warning；模型由 Sentence Transformers `5.3.0.dev0` 产出，而 Infinity 解析到 `3.4.1`。在与 TEI/Candle 冻结向量和路由分布完成比较前，不能忽略这两个 revision/runtime 差异。

## 决策

该 profile 状态为 `validated_rejected`，不得进入 RouterDC ready pool，也不得在 GPU backend 故障时自动回退到它。Metal 路线继续保留，但下一实现必须同时满足：

1. 服务端按 token 和 request 双重限制 batch/queue，并在接流量前执行真实长度 readiness probe。
2. 客户端取消能够移除 queued work；无法抢占的 in-flight work必须由很小的并发上限隔离。
3. 32K/no-truncation 边界在目标硬件上完成，不依赖 `/health` 或 512-token warmup 推断。
4. 固定 tokenizer/runtime revision，和当前冻结 embedding、候选向量、routing holdout 比较误差与 winner regret。
5. 通过 cold/warm/partial-hit、同 key burst、overload、timeout、重启和 L2 保留矩阵。

测评器现已把 backend/profile/runtime/device、model/tokenizer revision、layers、dtype、pooling、normalization、dimension、max input、truncation、batch 和 queue 边界作为 phase run 的必填身份。Metal、CUDA TEI 和未来其他 backend 将使用同一数据与门槛，结果不会按“都是 768 维”错误合并。

## 第二套 Metal runtime：MLX

同一固定 `model.safetensors` 随后在 `mlx-embeddings 0.1.1@9b28270`、MLX `0.32.0`、Transformers `5.15.0` 上完成真实 GPU smoke，没有转换权重或替换模型：

- device：`Device(gpu,0)`；
- 两输入输出 shape：`[2, 768]`；
- L2 norms：`0.9999999748` / `1.0000000153`；
- load：1.259s；warm 后两输入 batch：0.875s；
- active/peak Metal memory：613,892,722 / 627,991,536 bytes。

它同样没有晋级长上下文动态阶梯。`mlx-embeddings` 的 ModernBERT forward 同时物化 `(batch, 1, seq, seq)` global-attention mask 和 sliding-window mask；32K 单输入仅两张 FP32 mask 就约 8GiB，并且每三个 layer 仍执行 global SDPA。其 RoPE 路径也需要针对本模型 YaRN/position IDs 单独验收。短输入 MLX 与 Infinity 向量接近但不是逐元素相等，仍需完整 cosine、候选向量重算和 frozen routing holdout 才能声明同一 embedding space。

因此 MLX 状态为 `research_only`：证明 Metal 上可以执行原始权重，但当前实现的 32K memory design 不满足正式 backend 要求。下一次生产级动态验证应在受支持的高显存 NVIDIA 硬件上运行已固定的 CUDA TEI profile；Apple Metal 路线等待具备 memory-efficient ModernBERT attention、token-bounded batching 和可取消队列的成熟 runtime，不能用更短上下文或不同模型冒充。
