# RouterDC 单线迭代基线 — 2026-08-14

这份记录冻结的是继续优化前的当前 RouterDC 行为和性能数字。它不是新的产品版本，也不会要求保留两套路由实现。后续直接在同一条实现线上迭代，每完成一层，就与这里的固定输入、运行产物和结果比较。

## 结论先行

当前 RouterDC 已经能够在完整数据面中稳定作出语义选择，但还不能作为商业延迟目标：

- 隔离 fixture 的 20 个单轮请求全部成功，端到端 p50 为 **269ms**、p95 为 **312ms**；
- 一个全新精确请求的 RouterDC header 耗时为 **358ms**，随后 10 次完全相同请求均报告 **0ms** 路由耗时，端到端通常为 **3.5–5.6ms**；
- 两个并发、内容完全相同的全新请求分别消耗 **313ms** 和 **316ms**，说明当前仍会重复执行同一份 cold embedding，没有 singleflight；
- 8 个并发独立 cold miss 的 RouterDC 耗时为 **501–562ms**，采样时容器 CPU 为 **355%**、内存为 **1.94GiB**；
- 已有四轮 Agent 实测中，RouterDC 累计约 **9.0–9.2s**，首轮约 **0.7s**，第四轮约 **3.8–4.4s**。这个增长仍是当前最重要的可控延迟问题；
- 20 个单轮 seed 的选择分布为 `opus48` 13、`deepseekv4-flash` 6、`opus46` 1、`sonnet5` 0。它证明没有固定选中单一模型，但不证明选择质量正确。

fixture 只替换物理模型生成，保留 Envoy、VSR、new-api 候选映射和选择 header。以上结果可用于判断 routing-only 延迟、可用性、候选分布和重复计算，**不能**用于回答质量、真实协议兼容、客户计费、供应商 prompt cache 或完整模型 SLA。

## 冻结的运行身份

采集时仓库和运行数据面如下：

| 项目 | 冻结值 |
|---|---|
| new-api 分支 | `dev`，跟踪 `fork/dev` |
| new-api HEAD | `e56e502a568e0ea2b8a3e96d4a0f30efb3bbf816` |
| 工作树 | 有大量未提交的 Auto/协议/计费相关改动；因此 HEAD 不能单独重建本次结果 |
| VSR 上游固定 commit | `dcfe31d59a3211c3eae09737c779de09d7af921d` |
| 运行容器基础镜像 | `ghcr.io/vllm-project/semantic-router/vllm-sr@sha256:fcdb2c63e9659befba129d2214a0a56fd66fbad411cb00ba6440c50349a77fa9` |
| 运行 router 二进制 SHA-256 | `8dfa80ca7987e32cc95b3e90a6f9704b62bedcc9334c18154ebd3b084e44ed06` |
| Router 配置 SHA-256 | `ec6a959136b3223315c1246e45bef865018829ab97d01e8f65fec0b6b0159474` |
| Router 配置加载校验 | 容器 `/app/config.yaml` 与仓库文件 SHA-256 完全一致 |
| Envoy | `envoyproxy/envoy:v1.34-latest`，宿主端口 `18899` |
| Router | CPU Candle，mmBERT 22 层、768 维，24KiB chunk，最多 2,048 个 embedding |
| 宿主 | Darwin ARM64 `T6031`，Go `1.26.3` |

运行容器以官方 nightly 为基础，`/usr/local/bin/router` 在容器层被替换过，因此基础镜像 digest 和 router 二进制 hash 必须一起保存。只记录镜像 tag 会丢失真正的被测实现。

关键输入文件 SHA-256：

| 文件 | SHA-256 |
|---|---|
| `deploy/semantic-router/Dockerfile` | `2bdddce2a04fce7a7e3772390a6e0f70837d5e892f6d5ad77d58499099aeb99e` |
| `0001-router-dc-full-conversation.patch` | `0f57d601257117dbabe61a98e5bedfa3861f11c8fc54c8364a1ca2bccc02e08d` |
| `0002-responses-function-tools.patch` | `2a007b3d5cfdbf30f31e000f97ce79ae997b9163c6442a9cfa30e3a8ae598c73` |
| `0003-routing-latency-header.patch` | `32844977dc4df9413ab5bc45d6b1e5cf26d2dc151d9d135a6cc5e77db773db61` |
| `0004-responses-parallel-tool-history.patch` | `3332c2b0a305e6c2a98beddc1f928b9c7100e94e6e020bdc08d5f19649e775dd` |
| `0005-responses-reasoning-history.patch` | `9b79edfc8a7be9b00e1b3a69f4a89dd7b2b7d5f105ed22e4bd82384c9b1d5537` |
| `0006-explicit-deepseek-reasoning-dialect.patch` | `58e1e7110b7302b8d55b27a3090502272df22163239d54c2633508d05a3d5231` |
| `eval/semantic-router/coding-agent.jsonl` | `2c4773f304f752689c55e1cf8864e53f11a786d4b687c09a8a70af58ba26daf1` |
| `eval/semantic-router/conversation-view.jsonl` | `ff2200bf240f3c7295a628faa9b0841258616659d7f3b72e0edc8130560c8dca` |

## 测量边界

本次 routing-only 测量临时启用了隔离数据库 `/private/tmp/new-api-auto-eval.db` 中已经存在的 `semantic-router-fixture` 渠道。该渠道在测试前是 disabled，四条 ability 也全部 disabled；测试完成后已经复核恢复为：

```text
channel id=3 status=2
abilities channel_id=3 count=4 sum(enabled)=0
```

未读取、打印或传递任何渠道 key。fixture 监听 `127.0.0.1:18056`，固定返回一个 token。真实 DeepSeek/Claude 供应商没有参与本轮数据，因此供应商生成波动不会污染路由耗时。

本次将两个时间口径分开：

- `x-vsr-routing-latency-ms`：VSR 报告的 RouterDC 路由阶段；
- evaluator `latency_ms`：Envoy → VSR → new-api → fixture → 返回完整响应的端到端时间。

端到端值只能在同一 fixture 拓扑下比较，不能解释为 RouterDC 内部纯 inference 时间。

## 单轮 seed 与候选分布

`coding-agent.jsonl` 的 20 个无人工 winner 标签 seed 全部返回有效 VSR decision：

| 指标 | 结果 |
|---|---:|
| accepted | 20/20 |
| fixture 端到端 p50 | 269ms |
| fixture 端到端 p95 | 312ms |
| `opus48` | 13（65%） |
| `deepseekv4-flash` | 6（30%） |
| `opus46` | 1（5%） |
| `sonnet5` | 0 |

按任务类观察：

- 7 个 complex-agent 全部选择 `opus48`；
- 5 个 quick-edit 中 4 个选择 `deepseekv4-flash`、1 个选择 `opus48`；
- 5 个 general-coding 中 `opus48` 3、`deepseekv4-flash` 2；
- 2 个 formal-reasoning 分别选择 `opus46` 和 `opus48`；
- 1 个 code-review 选择 `opus48`。

这些 seed 没有来自候选实际执行的 winner 标签，所以这里不计算“准确率”。`opus48` 占比 65% 是需要后续 EvalScope 解释的集中趋势，不是好坏结论。

三个完整 conversation-view 请求也全部成功，候选为 `opus48` 2、`deepseekv4-flash` 1。其端到端延迟是 4ms、3ms、256ms：前两个请求的完整语义 chunk 已在当前进程缓存中，第三个发生 miss。这组数据进一步说明当前 exact memo 的收益很大，但命中依赖完整 chunk 不变。

## 精确命中与并发 miss

对一个带唯一 marker 的全新请求连续执行 11 次：

| 样本 | RouterDC header | fixture 端到端 |
|---|---:|---:|
| 首次 cold | 358ms | 366.1ms |
| 后续 10 次 exact warm | 每次 0ms | 通常 3.5–5.6ms；一次 18.4ms |

这里的“命中”是 RouterDC embedding memo 的精确内容命中，不是供应商 prompt cache，也不是客户虚拟缓存权益。

随后对另一个从未出现过的相同请求同时发起两个请求：

| 并发请求 | RouterDC header | fixture 端到端 |
|---|---:|---:|
| A | 313ms | 323.1ms |
| B | 316ms | 329.4ms |

两个请求都付出了完整计算时间。如果已经存在 singleflight，其中一个请求应成为 leader，另一个等待并共享同一结果，而不应出现两份接近等长的 inference。这个实验确认“并发相同 cold miss 重复计算”是当前真实问题。

## 并发与资源

8 个内容不同、同时到达的 cold miss 结果：

```text
RouterDC header: 501, 505, 511, 511, 511, 536, 543, 562ms
fixture end-to-end: 517–575ms
负载中采样: CPU 355.05%, memory 1.94GiB / 15.65GiB, PIDs 35
```

空闲采样约为 CPU 0.02%、1.925GiB；测试结束后为 CPU 0.04%、1.968GiB、PIDs 35。Prometheus 的进程 RSS 终值为 `2,052,456,448` bytes，Go heap alloc 为 `12,587,912` bytes。约 2GiB RSS 的主体显然不在 Go heap，符合本地 mmBERT/Candle 权重和 native runtime 常驻内存的形态，但本轮没有 pprof/native allocation 证据，不能进一步拆分归因。

8 并发 cold miss 相对单请求 cold 变慢，但没有线性增长到 8 倍；当前 runtime 使用了多个 CPU 核。正式并发结论仍需要固定 CPU 配额、重复次数和 p95/p99 样本，不能由这一次 burst 外推。

## 四轮 Agent 增长基线

本轮因测试时间边界没有再次构造新的四轮大上下文 fixture；冻结值采用同一 RouterDC 完整语义视图实现此前已完成的两次四轮 Agent 分阶段实测：

| Agent 任务 | 第一轮 | 第四轮 | 四轮累计 RouterDC | 四轮协议转换 |
|---|---:|---:|---:|---:|
| quick-edit | 0.732s | 3.756s | 8.693s | 2ms |
| general-coding | 0.708s | 4.046s | 9.025s | 1ms |

后续同一实现的最新 Agent matrix 复测仍观察到两个 Auto case 的 RouterDC 累计约 9.0s 和 9.2s，general-coding 协议转换累计 7ms，第四轮约 4.0–4.4s。真实 provider 时间在这些旧实验中另行拆分，不应混入上表的 RouterDC 数字。

这组数据说明：当前 24KiB exact chunk cache 对完全相同的请求非常有效，却几乎不能帮助短于 24KiB、每轮不断追加的 Agent 轨迹；在完整 chunk 固定以前，每次追加都会改变唯一 chunk 并导致整段重算。

四轮数据与本次现场运行产物之间仍有一个可复现性缺口：现场容器已重启，且本轮没有再次跑相同四轮 fixture。下一批性能采集必须用当前 router 二进制 hash 和 config hash 重跑固定四轮输入，不能只引用历史数字完成优化验收。

## Prometheus 快照与可观测性缺口

最终快照包含启动以来 75 次 RouterDC 选择：

```text
selection: opus48=52, deepseekv4-flash=22, opus46=1, sonnet5=0
llm_model_routing_latency_seconds: count=75, sum=75.097791693
router_dc selection duration: count=75, sum=74.932659883
process_cpu_seconds_total: 204.71
process_resident_memory_bytes: 2052456448
```

这些累计值混合了容器启动以来的旧请求和本轮 fixture 请求，只能作为运行快照，不能代替本轮 percentile。它还暴露了当前观测缺口：

- 只有 route/selection 总耗时，没有 semantic-view、lookup、tokenize、inference、pool、score 分段；
- 没有 embedding memo hit/miss/eviction；
- 没有 encoded bytes/tokens；
- 没有 singleflight leader/waiter（当前也尚未实现 singleflight）；
- Prometheus histogram 粒度较粗，不能可靠还原 0–600ms 范围的 p50/p95；
- 基线采集时 evaluator 只记录端到端 `latency_ms`，未把 `x-vsr-routing-latency-ms` 保存进结果文件；基线冻结后已修复，后续结果会单独汇总 RouterDC p50/p95。

所以后续第一项修改应当是补齐测量本身，而不是先宣称某个优化比例。

## 本轮没有得出的结论

以下项目明确不属于这次 fixture 基线：

- RouterDC 选出的模型是否能更好完成任务；
- Auto 相对固定模型的 quality regret；
- OpenAI Responses、Anthropic Messages、thinking 和工具续传的真实行为；
- 供应商 prompt cache、虚拟缓存计费或跨模型切换成本；
- 240k/256k context 边界；
- process cold、重启后模型加载时间和 cache eviction；
- 持续负载下的 p95/p99、吞吐、排队与取消；
- GPU/TEI 或其他 embedding runtime 的收益。

质量必须交给 EvalScope 和确定性 verifier，通过相同 canonical state 让各候选真实执行后再判断。本报告不会用 seed 文字自行拟合 winner。

## 复现命令

所有命令均在仓库根目录运行；测试 token 只能通过环境变量提供，不得写入参数或结果文件。

确认运行产物：

```bash
rtk git rev-parse HEAD
rtk proxy shasum -a 256 deploy/semantic-router/config.yaml
rtk docker inspect --format '{{.Image}}' new-api-vsr-latest
rtk docker exec new-api-vsr-latest sha256sum /usr/local/bin/router /app/config.yaml
rtk docker stats --no-stream new-api-vsr-latest
```

确认 fixture 本身健康：

```bash
rtk curl -fsS -X POST http://127.0.0.1:18056/v1/chat/completions \
  -H 'Content-Type: application/json' \
  --data '{"model":"fixture-probe","max_tokens":1}'
```

在隔离测试环境通过正常管理路径启用 fixture 后运行 seed：

```bash
rtk go run ./cmd/semantic-router-eval \
  -url http://127.0.0.1:18899 \
  -model coding-auto \
  -dataset eval/semantic-router/coding-agent.jsonl \
  -out /private/tmp/routerdc-baseline-coding-agent.jsonl \
  -timeout 15s

rtk go run ./cmd/semantic-router-eval \
  -url http://127.0.0.1:18899 \
  -model coding-auto \
  -dataset eval/semantic-router/conversation-view.jsonl \
  -out /private/tmp/routerdc-baseline-conversation.jsonl \
  -timeout 15s
```

抓取内部 Prometheus 快照：

```bash
rtk docker exec new-api-vsr-latest curl -fsS http://127.0.0.1:9190/metrics
```

运行结束必须通过管理路径恢复 fixture，并确认隔离 DB 中 channel disabled、所有 fixture abilities disabled。本轮已经完成恢复和复核。

## 下一次比较的最低要求

继续改当前 RouterDC 之前，这份基线已经足够固定现有数量级和关键缺陷。第一次实现改动后的对比至少必须使用相同 dataset/config/router hash，并报告：

1. 唯一 cold、exact warm、相同 cold 并发和 8 并发独立 miss；
2. 固定四轮 Agent 输入的每轮与累计 RouterDC header；
3. cache hit/miss、encoded bytes/tokens、singleflight leader/waiter；
4. CPU、RSS 和 timeout/error；
5. 同一批 EvalScope/确定性任务的真实执行结果。

如果速度提高但完整语义信息、虚拟模型身份或任务成功率下降，不能视为优化。生产只保留当前单线实现，是否接受改动由这些冻结数据与专业评测共同决定。
