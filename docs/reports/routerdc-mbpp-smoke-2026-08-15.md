# MBPP 五臂 Smoke：质量通过，但 RouterDC 延迟不可接受

2026-08-15，EvalScope 1.8.0 通过真实 new-api 与 `coding-auto` 数据面完成 MBPP
20 题、四个固定模型加 Auto 的 100 次生成。所有请求使用同一官方数据、3-shot prompt、
`temperature=0`、`max_tokens=2048`、流式响应、单并发和 Docker sandbox。

| Arm | pass@1 | 平均 E2E | p99 E2E | 平均 TTFT |
| --- | ---: | ---: | ---: | ---: |
| Opus 4.8 | 100% | 4.754 s | 16.075 s | 1.573 s |
| Sonnet 5 | 100% | 4.447 s | 12.230 s | 1.668 s |
| Opus 4.6 | 100% | 4.519 s | 18.080 s | 1.512 s |
| DeepSeek V4 Flash | 80% | 9.047 s | 19.587 s | 0.516 s |
| coding-auto | 100% | 10.023 s | 20.893 s | 6.947 s |

Auto 的正式 VSR 决策与 EvalScope 源顺序精确连接，20/20 全部选择 Opus 4.6。
因为三个 Claude 固定臂都通过，最优集合命中率是 100%，routing regret 为 0。
这证明本批答案质量没有因路由下降，但也暴露出路由没有在候选间形成任何分工。

真正的阻塞是效率。20 次 RouterDC latency 的 mean / p50 / p95 / p99 分别为
5382.6 / 5269 / 6197 / 6846 ms。Auto 相比固定 Opus 4.6 平均多 5.504 秒，几乎完全
由 RouterDC 的 5.383 秒均值解释；不是供应商生成速度或 EvalScope sandbox 导致。
当前状态不能作为面向 Agent 的商业虚拟模型上线。

MBPP 的 3-shot prompt 含有每题都相同的长前缀，但当前 RouterDC 把完整 canonical
request 作为一个 semantic view，再按 24 KiB 切块。该批请求小于一个 chunk，任何题目
内容变化都会改变整块 hash，因此现有内存/Redis embedding cache 无法复用稳定 3-shot
前缀。缓存组件存在，但粒度使它在这类真实请求上基本失效。这与实测的每题 4.75–6.85
秒冷路由一致。

下一步不是降低语义输入或退回写死路由，而是把完整视图拆成稳定语义单元：协议控制、
system/稳定前缀、逐条历史消息、tool schema、当前任务分别缓存 embedding，再按既定权重
池化。仍保留完整请求含义，也让重复前缀真正命中 L1/L2。修改后必须用完全相同的 MBPP
20 题复测，至少同时验证：选择与当前基线的逐题一致率、最优集合命中、Router p95、
Auto E2E，以及 Redis/L1 hit 与 encoded bytes；不能只展示合成 cache benchmark。

DeepSeek 的四个失败都返回了完整 reasoning block，并恰好耗尽 2048 token 输出预算，最终
text 为空；`NameError` 只是空答案进入 sandbox 后的表象。这不是普通代码逻辑错误。
Auto 本轮没有选择 DeepSeek，因此没有受影响，但也暴露出评测可比性缺口：固定臂直连
new-api，没有经过 VSR 对虚拟 thinking 的候选映射，而 Auto 候选会经过该层。后续固定候选
基线必须走同一个虚拟 contract、仅强制候选不同，才能把 thinking/effort、cache 和协议参数
保持一致；在此之前，DeepSeek 的 80% 只能作为当前直连配置诊断，不能用于训练路由权重。
