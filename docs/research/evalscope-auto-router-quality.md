# EvalScope 用于 Auto Router 选模质量评测

## 结论

EvalScope 目前没有内置的 Auto Router 或 selected-model benchmark，但它已经提供了完成专业路由评测所需的基础能力：固定候选模型在同一数据集上的真实执行、确定性 benchmark、LLM judge、Arena、逐样本结果、性能指标，以及生产流量回放。

对当前工程而言，最小且职责清晰的集成方式不是把路由逻辑重新实现成 EvalScope adapter，而是保留现有分层：

- EvalScope 负责运行虚拟模型和所有固定候选，测量真实答案、工具和 Agent 执行质量；
- `eval/semantic-router` 继续记录 RouterDC 实际选择、完整 VSR 决策证据和 router-only latency；
- 一个结果收集器按稳定的 `sample_id` 或 `request_id` 合并两类结果，计算 acceptable-set hit、routing regret 和分组指标。

这样既不根据提示词主观猜测“应该使用哪个模型”，也不会用模型分布或 RouterDC confidence 冒充最终任务质量。

## EvalScope 可以直接复用的官方能力

### 自定义真实请求数据

EvalScope 的 `general_qa` 自定义数据集支持 `system + query`、单独 `query`，以及完整的多轮 `messages` 三种输入结构。具有参考答案的样本可以使用规则指标或 LLM judge；无参考答案的开放式任务可以使用 numeric judge 评价准确性、相关性和有用性。[EvalScope 自定义 LLM 数据集](https://evalscope.readthedocs.io/en/latest/advanced_guides/custom_dataset/llm.html)

工具请求可以使用 `general_fc` 的 `messages + tools + should_call_tool` 数据格式。官方实现会检查工具调用决策、工具名、JSON 可解析性及参数是否满足 JSON Schema，并报告 `schema_accuracy` 和 `tool_call_f1` 等指标。[EvalScope Function Calling 自定义数据](https://evalscope.readthedocs.io/en/latest/advanced_guides/custom_dataset/llm.html#function-calling-format-fc)

如果预置格式不足，官方 benchmark 扩展接口允许实现 `record_to_sample`、`match_score`、`llm_match_score` 和 `_on_inference`。`Sample`、`TaskState` 和 `SampleScore` 都包含可用于关联的 ID 或 metadata。[EvalScope Benchmark 扩展接口](https://evalscope.readthedocs.io/en/latest/advanced_guides/add_benchmark.html)

### 确定性评分与 LLM judge

代码、工具和 Agent 任务应优先使用已有确定性 verifier，例如代码测试、JSON Schema 校验和任务环境最终状态。开放式请求没有确定性答案时，才使用 LLM judge。

EvalScope Arena 要求所有候选模型在同一数据集、同一推理配置下运行。Judge 比较候选输出时会交换答案顺序评判两轮，以减轻位置偏差，并输出 win rate 和 Elo。[EvalScope Arena Mode](https://evalscope.readthedocs.io/en/latest/user_guides/arena.html)

Judge 应只评价各候选对同一任务的执行质量，不应直接读取提示词并猜测“该路由到哪个模型”。选模标签应从候选真实执行结果中派生。

### 性能和生产请求回放

EvalScope Perf 支持端到端 latency、TTFT、TPOT、RPS、TPS、并发或请求速率扫描、warmup 排除和 p99 SLA 门槛。TTFT 需要使用流式请求。[EvalScope Perf 参数](https://evalscope.readthedocs.io/en/latest/user_guides/stress_test/parameters.html)

最新版官方 `workload_trace` 数据集可以逐字回放录制的生产请求体、headers 和原始到达时间，保留每条请求自己的 `model`，并将 `request_id` 传播到结果中。它适合测量真实的突发到达、异构请求和多模型流量，避免用 `random` 或 `openqa` 代替生产负载。[EvalScope 生产流量回放](https://evalscope.readthedocs.io/en/latest/user_guides/stress_test/examples.html#production-traffic-replay-workload-trace)

`workload_trace` 是 EvalScope 1.9.1 新增能力；当前工程固定的是 1.8.0。在采用该能力前，应先验证依赖升级及现有 benchmark 行为，而不是自行再实现一套流量回放器。[EvalScope 1.9.1 release](https://github.com/modelscope/evalscope/releases/tag/v1.9.1)

### 客户侧 Agent

EvalScope 1.8 已支持 External Agent Bridge，可以直接驱动 Claude Code 和 Codex，并记录完整 `AgentTrace`。这适合比较真实客户端 Agent 在虚拟模型和固定候选上的任务成功率。[EvalScope External Agent Bridge](https://evalscope.readthedocs.io/en/v1.8.0/user_guides/agent/bridge.html)

该 Bridge 自身会把 Claude Code 的 Anthropic Messages 或 Codex 的 OpenAI Responses 转换成后端 OpenAI Chat Completions。因此它可以测客户端 Agent 行为质量，但不能单独证明 new-api/VSR 对 Anthropic、OpenAI Chat 和 OpenAI Responses 的原生协议转换正确；协议一致性仍需直接经过网关相应入口测试。

## 最小数据流

```text
冻结的真实请求或专业 benchmark
              │ stable sample_id
              ├─ 每个固定候选真实执行 ── EvalScope verifier/judge ── q(sample, model)
              ├─ auto 虚拟模型真实执行 ─ EvalScope ─────────────── q(sample, auto)
              └─ auto 路由探针 ───────── 现有 Go harness ───────── selected model / route latency
                                                                  │
                                                   按 sample_id 合并
                                                                  │
                         acceptable-set hit / routing regret / oracle gap / 分组指标
```

同一批冻结样本必须满足：

- 所有候选和 auto 使用相同请求内容、协议、上下文、tools、thinking/effort、温度和输出限制；
- 每条样本有稳定 ID，并保留任务类别、上下文长度、协议、工具、缓存阶段等 metadata；
- 固定候选和 auto 分别通过 new-api 的公开模型别名调用，不绕过虚拟模型周围的协议、缓存、计费和可靠性设施；
- RouterDC 选择通过内网评测证据取得，不向商业客户暴露真实模型身份。

## 如何产生“期望模型”

对样本 `i` 和候选模型 `m`，令真实执行得分为 `q(i,m)`：

```text
best(i) = max_m q(i,m)
acceptable(i) = 所有协议合格且 q(i,m) >= best(i) - tolerance 的候选
route_hit(i) = selected(i) 属于 acceptable(i)
quality_regret(i) = best(i) - q(i, selected(i))
```

`expected_models` 应保存 acceptable set，而不是强制指定唯一模型。多个模型在测量误差或业务容差内等价时，选择其中任何一个都是正确路由。

`tolerance` 必须按指标定义并冻结。例如代码执行可直接使用 pass/fail；开放式 judge 得分可以使用经过人工抽检后确定的差值。不能为了让当前路由结果看起来更好而事后改变容差。

如果需要考虑成本或延迟，使用容易解释的分层规则：

1. 先排除协议不合格或未达到质量门槛的模型；
2. 在 acceptable set 中选择成本最低的模型，或者选择满足延迟 SLA 的最低成本模型。

不要把质量、成本、延迟和偏好用一组未经验证的权重揉成单一黑盒分数。

## 必须报告的指标

### 路由质量

- acceptable-set hit rate；
- mean、p50、p95 routing regret；
- auto 实际质量与逐样本 oracle 的差距；
- auto 与最佳单一固定模型的质量、成本和延迟差距；
- unknown candidate、无决策、协议错误和非预期 fallback 的数量；
- 按任务类别、上下文长度、协议、工具、thinking/effort 和 cache cold/warm 的分组结果；
- 每组的选模分布，用于发现无执行证据支持的单模型坍缩。

### 性能和稳定性

- RouterDC latency p50/p95/p99，与 provider generation latency 分开；
- 端到端 latency、TTFT、TPOT、RPS 和 TPS；
- 成功率、超时率、取消率和上游错误率；
- 相同请求 cold/warm replay 的 route latency、TTFT、缓存 token 和成本差异；
- 在真实生产到达节奏下的排队、尾延迟和错误情况。

## 对当前工程的具体判断

当前 `eval/evalscope` 已经以四个固定候选和 `coding-auto-eval` 组成同题矩阵，并使用 HumanEval、MBPP、LiveCodeBench、BFCL、SWE-bench 和 TerminalBench 等专业 benchmark。`eval/semantic-router` 已经记录 `x-vsr-selected-model`、RouterDC latency、VSR 决策证据和稳定样本 ID。两者的职责边界不需要推翻。

当前 `coding-agent.jsonl` 和 holdout 仍然只是请求 seeds；在四个候选完成同条件真实执行和评分前，不能人工补写 `expected_models`。正式集成只需要补充结果收集层：

1. 用 EvalScope 对相同冻结样本运行全部固定候选和 auto；
2. 从 prediction/review 中提取逐样本执行得分；
3. 用现有 semantic-router evaluator 获取相同 sample ID 的实际 selected model 和 route latency；
4. 生成候选得分矩阵、acceptable set、regret 和分组报告；
5. 将生成的 acceptable set 冻结到未参与 RouterDC 调参的 holdout；
6. 调参后只在 holdout 上做最终门禁，避免把评测集拟合成路由规则。

路由质量不应使用随机提示。随机输入只适合上下文边界、固定长度和容量测试；真实负载效率应使用 `workload_trace`，真实任务质量应使用生产请求 holdout 或专业公开 benchmark。
