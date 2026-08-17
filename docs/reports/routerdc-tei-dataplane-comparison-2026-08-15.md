# RouterDC TEI 数据面实测：更快，但还不能直接替换

2026-08-15，我们把 TEI 从孤立的 embedding microbenchmark 接进了完整 Auto
数据面：请求经 keyless ingress、Envoy 和 patched Semantic Router，RouterDC
调用 TEI，Responses 状态与 embedding cache 分别使用独立 Redis，最终请求落到
确定性 provider fixture。这样测到的是客户请求真正经过的路径，而不是单独调用
embedding endpoint 的理想数字。

## 这次解决了什么

最初把 TEI 并发限制设为 1 时，第一条真实路由请求在 17 ms 内收到 429
`Model is overloaded`。它不是模型推理过慢，而是健康检查与业务请求争用唯一许可。
将默认并发许可改为 4 后，连续五次清空 embedding Redis、重建 VSR/Envoy/fixture
的冷启动请求全部成功；独立内存阶梯仍显式使用并发 1，不混淆两个实验目标。

完整 22 层、768 维 mmBERT 在 2 KiB Agent 请求上的五次冷路由耗时为
1262、1277、1261、1309、1281 ms，中位数 1277 ms，最大值 1309 ms；对应端到端
中位数 1283 ms，最大值 1314 ms。相同请求在本地 Candle 冷路径为 1784 ms，
TEI 的冷路由中位数低约 28.4%。缓存命中后路由 header 为 0 ms，端到端为 14 ms。

单次冷请求的 RouterDC 分段如下：cache lookup 0.464 ms、candidate score
0.093 ms、跨实例协调 0.124 ms、embedding provider 1280.099 ms、pool 0.007 ms，
路由总计 1280.873 ms。TEI 自身记录总耗时 1279.382 ms，其中 inference
639.529 ms、queue 18.152 ms、tokenization 1.267 ms。RouterDC 的 provider
边界与 TEI 总耗时基本一致，网络与 VSR 编排不是当前瓶颈；TEI 的 total 不能由日志中
列出的三个阶段简单相加，因此其余时间暂不做猜测性归因。

## 同一冻结集上的路由差异

我们随后用 `coding-agent-holdout.jsonl` 的 30 条冻结请求，在完全相同的四个候选与
确定性 generation fixture 上分别运行 TEI 和 Candle。两边都是 30/30 接受：

| embedding 后端 | route p50 | route p95 | route p99 | 选择分布 |
| --- | ---: | ---: | ---: | --- |
| TEI | 198 ms | 232 ms | 245 ms | deepseek 4 / opus46 3 / opus48 21 / sonnet5 2 |
| Candle | 214 ms | 245 ms | 249 ms | deepseek 6 / opus46 3 / opus48 19 / sonnet5 2 |

逐请求选择一致 26/30，即 86.7%。四个分歧是：

- `swe-astropy-14365`：Candle 选 deepseek，TEI 选 sonnet5；
- `tb-batched-eval-parity`：Candle 选 sonnet5，TEI 选 opus48；
- `tb-live-database-cutover`：Candle 选 sonnet5，TEI 选 opus48；
- `tb-uautomizer-soundness`：Candle 选 deepseek，TEI 选 sonnet5。

四条分歧的日志分数都极其接近，按当前四位小数日志观察，第一、二名 margin 为
0 到 0.0003。部分打印分数出现并列，但最终选择不同，说明四位小数不足以解释
RouterDC 的真实排序边界；最终选择字段是本次比较的权威结果，不能从舍入后的日志
反推 tie-break。后续应提高实验观测精度，但不应为了让两套后端“看起来一致”而修改
路由决策。

## 结论与下一步

TEI 对短请求的 CPU 冷路径有明确性能收益，完整数据面也没有暴露额外显著开销；但
86.7% 的选择一致率不等于质量，也不足以证明 TEI 更好或更差。更重要的是，本次为了
让 15.65 GiB ARM64 Docker 环境稳定运行，使用了 4096-token auto-truncate 诊断配置。
它只对本批短请求有效，不满足 RouterDC 32K semantic unit，更不能代表虚拟模型 256K
契约，因此不得作为生产替换依据。

下一步不再拟合标签：用 EvalScope 对四条分歧任务执行所有合格候选，比较真实任务成功、
工具闭环、延迟与成本；随后扩到完整冻结集。只有 TEI 在无截断的目标部署硬件上通过
32K 边界、资源阶梯和同一套 EvalScope outcome 门槛，才允许替换当前 embedding 后端。
