# Agent 第五轮延迟 10× 诊断报告

日期：2026-08-14  
实验：`agent-latency-general-coding-10x-2026-08-14`  
状态：**完成，30/30 case 均为有效失败样本**

## 实验设计

对同一个 `general-coding-unique` Agent 编码任务运行三个测试臂，每臂 10 次，串行且随机交错：

- fixed-control：`claude-sonnet-5`；
- deterministic Auto：`coding-auto`；
- Semantic Auto：`coding-auto-semantic`。

每轮最多 45 秒，每 case 最多 20 轮、20,000 累计 token。评测器 v2 为每轮保存去敏指标：
request ID、HTTP 状态、响应头/读取/总耗时、输入/输出/cache token、工具名称和错误类别；不保存
Prompt、回复、补丁、工具内容或凭据。当前使用非流式 Responses 请求，因此响应头耗时代表整次模型
生成耗时，不应解释成流式 TTFT。

## 结果

| 测试臂 | PASS | p50 case | p95 case | 成功轮 p50 | 成功轮 p95 | 超时轮 |
|---|---:|---:|---:|---:|---:|---|
| fixed-control | 0/10 | 60.59s | 86.73s | 3.42s | 9.75s | 第 5 轮 10/10 |
| deterministic Auto | 0/10 | 60.10s | 66.37s | 3.20s | 6.02s | 第 5 轮 10/10 |
| Semantic Auto | 0/10 | 60.31s | 65.87s | 3.33s | 6.94s | 第 5 轮 9/10；第 1 轮 1/10 |

三臂质量均为 0%，不能据此宣称任何 Auto 策略可用。deterministic Auto 的正常轮延迟没有劣于固定
对照，但它也没有改善任务成功率。Semantic Auto 多出一次首轮尾延迟，并未获得质量收益。

## 稳定的失败轨迹

正常进入第 5 轮的 29 个 case 都遵循相同轨迹：

1. `list_files`；
2. `read_file` × 2；
3. `write_file`；
4. `run_tests` 返回失败；
5. 模型收到测试失败结果后进行修复，但在响应头之前达到 45 秒 deadline。

典型前四轮耗时约为 3.8s、3.1s、5.2s、2.8s；第 5 轮稳定为 45s。由此可以区分两个问题：

- 首次补丁正确率：三个测试臂的第一次补丁均未通过 verifier；
- 失败恢复效率：收到测试失败结果后，模型请求稳定触发尾延迟边界。

这不是上下文长度或输出上限问题。第 4 轮输入约 1.6k token；已成功轮的输出量很小，完整实验
没有 output-limit 或累计 token-budget 违规。超时发生在收到响应头之前，且客户端取消会同步取消
供应商请求，不再产生迟到 usage。

## 缓存观察

10 次累计数据：

| 测试臂 | cache read | cache write | output token |
|---|---:|---:|---:|
| fixed-control | 10,947 | 28,877 | 3,095 |
| deterministic Auto | 10,959 | 29,015 | 3,153 |
| Semantic Auto | 9,893 | 26,120 | 2,838 |

前两轮通常命中读缓存；写补丁及运行测试后的新上下文触发 cache write。三臂形态接近，未发现
Auto 独有的缓存退化。Semantic 样本较少一条完整轨迹，因此总量不能直接与另两臂比较成本。

## Router ledger

本轮 deterministic Auto 有 50 个请求决策，Semantic Auto 有 46 个：

| 模式 | 平均 router latency | 范围 | advice applied | 决策 | 成功请求实际候选 |
|---|---:|---:|---:|---|---|
| deterministic | 118.9ms | 79–159ms | 0/50 | `coding-route` | `sonnet5` |
| Semantic | 118.6ms | 74–149ms | 46/46 | `coding-route` | `sonnet5` |

Semantic advice 虽然全部被应用，但没有改变 suggested、planned 或 actual candidate；两种 Auto 都选择
`sonnet5`。Router 平均耗时约 119ms，仅占完整请求平均耗时约 1%，不是 45 秒尾延迟根因。

## 结论与下一步

当前首要问题不在 Semantic Router，而在共同的候选执行链：同一候选首次补丁失败后，恢复轮稳定
超过 45 秒。继续调整路由阈值不会改善这一问题。

下一步按优先级：

1. 为评测器保留去敏的工具结果类别（`tests_passed`、`tests_failed`、`tool_error`），已完成；
2. 新增一个 120 秒的单候选诊断 case，只运行一次，确认第 5 轮最终耗时、是否能修复成功及实际
   output usage；45 秒仍作为正式 SLO，不因诊断放宽；
3. 增加另一物理模型的同任务对照。当前两个 Auto 实际都落到 `sonnet5`，本实验尚未测到“选不同
   模型是否改善失败恢复”；
4. 将 verifier 首次通过率、失败恢复成功率、恢复轮 p95 作为候选画像指标，进入 Auto 调度评分；
5. Semantic advice 只有在确实改变候选且质量收益可测时才有价值；保持观测，但暂不增加权重。

