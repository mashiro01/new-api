# EvalScope 虚拟模型闭环小样本报告（2026-08-17）

## 范围

本轮复用 `eval/evalscope/suite.json` 和四个单候选 Auto alias，所有请求均经过
new-api 外层鉴权、公开虚拟模型 contract、canonical 状态、协议转换、选路、供应商、
stream/usage、计费和公开身份返回。Claude 使用临时评测渠道；DeepSeek 使用本机
`127.0.0.1:18000`。凭据未写入仓库或评测产物。

这是 `--limit 1` 的 wiring/行为小样本，不是质量排名或发布验收。HumanEval、MBPP、
LiveCodeBench 每臂各一题；BFCL 单轮结果为每个 subset 一题。BFCL multi-turn 的一题
会产生多次供应商调用。

## 协议与底座

- OpenAI Chat、OpenAI Responses、Anthropic Messages 的四个固定臂共 12/12 成功，
  返回模型始终为公开虚拟模型 ID。
- 四个固定臂的 Chat SSE 均返回 HTTP 200、终止于 `[DONE]`，无错误事件。
- Claude 和 DeepSeek 的并行工具调用均可用。DeepSeek disabled 模式的重复调用可在
  绕过网关直连时复现，归类为供应商/模型行为，而非网关重复投影。
- Claude 虚拟缓存 cold/write 与 warm/read 均为 7857 tokens；DeepSeek 均为 4257
  tokens，公开 usage source 为 `virtual-cache`。
- 修复 Responses `reasoning.effort=none` 到 Claude 时被忽略的问题：现在投影为
  `thinking.type=disabled`；非 none effort 使用 adaptive thinking 和
  `output_config.effort`。真实 disabled 回归只返回 message，不公开 reasoning item。

## EvalScope 结果

HumanEval 五臂均为 1/1。MBPP 与 LiveCodeBench 的补充 wiring 也均为 1/1：

| Arm | HumanEval | MBPP | LiveCodeBench |
| --- | ---: | ---: | ---: |
| Opus 4.8 | 1/1 | 1/1 | 1/1 |
| Sonnet 5 | 1/1 | 1/1 | 1/1 |
| Opus 4.6 | 1/1 | 1/1 | 1/1 |
| DeepSeek V4 Flash | 1/1 | 1/1 | 1/1 |
| semantic-auto | 1/1 | 1/1 | 1/1 |

semantic-auto 的 MBPP 实际选择 Opus 4.6，LiveCodeBench 实际选择 Opus 4.8；两次均为
`router_status=accepted`、planned 与 actual 一致、gateway outcome succeeded。

BFCL 单轮七个 subset：

| Arm | Score |
| --- | ---: |
| DeepSeek V4 Flash | 7/7 |
| Sonnet 5 | 7/7 |
| Opus 4.8 | 6/7 |
| Opus 4.6 | 5/7 |
| semantic-auto | 5/7 |

semantic-auto 在七条请求中选择 DeepSeek 4 次、Opus 4.8 3 次。多模型调度已真实发生，
但该微型样本没有证明质量收益：固定 DeepSeek 和 Sonnet 5 均高于 Auto。样本量太小，
只能作为后续扩大矩阵的方向证据。

Sonnet 5 的四个 BFCL multi-turn 样本均完成真实多轮工具循环，所有 HTTP 调用为 200；
模型选择逐个调用并插入额外工具，而目标要求特定并行/顺序，因此 4/4 得分为 0。这是
模型策略质量失败，不是协议丢失。DeepSeek 的四个 multi-turn 在 transport 前被容量门禁
拒绝：canonical input 为 4123-4247 tokens，而当前真实认证仅覆盖 4112 tokens，状态应为
BLOCKED，不能计作模型质量 0。

## 证据与边界

主要脱敏产物位于：

- `/private/tmp/new-api-evalscope-wiring-20260817-v2`
- `/private/tmp/new-api-evalscope-wiring-20260817-semantic`
- `/private/tmp/new-api-evalscope-wiring-deepseek-20260817`
- `/private/tmp/new-api-evalscope-bfcl-deepseek-20260817`
- `/private/tmp/new-api-evalscope-bfcl-sonnet5-20260817`
- `/private/tmp/new-api-evalscope-bfcl-single-{opus48,opus46,semantic}-20260817`

当前结论不覆盖完整 smoke/formal 样本量、SWE-bench/TerminalBench、生产 Redis 拓扑、
256K claimed-window、供应商 invoice 对账或生产发布门槛。`newapi-auto` immutable holdout
仍为 `reserved_blocked`，本轮没有运行或重命名它。

