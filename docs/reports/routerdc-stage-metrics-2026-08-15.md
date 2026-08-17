# RouterDC 冷路径阶段实测

这轮没有继续猜测慢在哪里，而是给当前 RouterDC 增加了可聚合的阶段指标。公开指标使用固定低基数标签，覆盖 `semantic_view_build`、`cache_lookup`、`coordination_wait`、`embedding_provider`、`pool_normalize`、`candidate_score` 和 `route_total`；同时记录真正送入 embedding provider 的 chunk 数、字节数，以及按 L1/L2 命中结果拆分的字节量。

测试使用 fixture-only 栈和 `agent-context-ladder.jsonl` 的 2KiB Agent 请求。第一次请求 L1/L2 全冷，第二次完全重复并命中 L1；两次请求都选择 `opus48`，均通过 fixture-only 身份校验。

| 场景 | 路由耗时 | 端到端耗时 |
| --- | ---: | ---: |
| 2KiB 全冷 | 1784ms | 1831ms |
| 2KiB L1 热命中 | <1ms（响应头取整为 0ms） | 3ms |

两轮累计的 `route_total` 为 1.779929s，其中唯一一次真实 `embedding_provider` 调用为 1.778223s，处理两个 chunk、2564 字节。换句话说，冷路由约 99.9% 的 RouterDC 时间都在当前 Candle embedding provider 内。两轮累计 `cache_lookup` 为 1.027ms，`candidate_score` 为 0.269ms，`pool_normalize` 为 0.024ms，`semantic_view_build` 为 0.011ms；Redis 协调为 0.125ms。继续优化字符串拼接、hash 或候选打分不会显著改善当前冷延迟。

当前 Candle binding 把 tokenize 和模型推理封装在同一个同步调用中，因此本层只能诚实地报告 `embedding_provider` 总耗时，不能伪造 tokenize/inference 两个数字。下一步接入 TEI 或等价成熟服务时，应直接消费其服务端 queue、batch、tokenize 和 inference 指标，并通过同一 RouterDC `embedding_provider` 边界与本次基线比较。

完整镜像构建已经运行 selection、extproc、response API、response store 回归和 Go build，全部通过；RouterDC 相关测试的 `go test -race` 也通过。
