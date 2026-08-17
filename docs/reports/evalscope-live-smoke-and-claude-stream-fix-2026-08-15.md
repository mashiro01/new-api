# EvalScope 首次五臂 Live Smoke 与 Claude 流终止修复

2026-08-15，EvalScope 1.8.0 首次通过本地真实网关完整运行 HumanEval：四个固定
模型从 new-api 的 OpenAI Chat 入口调用，`coding-auto` 从 Envoy/VSR 的虚拟模型入口
调用，代码由 EvalScope 的 Docker sandbox 执行判定。密钥只从本地专用评测数据库
注入子进程环境，没有写入命令参数、manifest 或报告。

## 第一次运行暴露的假成功

第一次五臂运行在 EvalScope 表面上全部得到 `acc=1`，但三个 Claude 固定臂与 Auto
的 perf usage 都是 0。网关日志给出了真正的失败：上游流已输出可执行代码和
`finish_reason=stop`，随后却被判为 `upstream stream ended without a protocol
terminal event`。请求已经向客户端返回 HTTP 200，EvalScope 仍能执行收到的代码，
因此单看 benchmark PASS 会把一个没有 usage、没有正常终止、没有结算的商业 API
请求误判为可用。

直接调用 Claude 上游证明它完整发送了 `message_start`、`message_delta` 和
`message_stop`，包括 input、output、cache-read 和 thinking token。根因不在供应商，
而在 new-api 的 Claude→OpenAI Chat 转换分支：`message_stop` 本身不产生 Chat chunk，
转换函数在无输出时提前返回，导致该分支没有登记已经观察到的协议终止事件。原生
Anthropic 和 Responses 分支已经登记，因此只有 Chat 转换路径受影响。

修复保持“裸 EOF 必须失败”的全局规则不变，只在 Claude→OpenAI Chat 分支实际收到
`message_stop` 时登记终止。新增回归测试先稳定复现错误，再验证转换后的流包含
`finish_reason=stop`、最终 usage 和 `[DONE]`，同时返回真实 Claude usage。

## 修复后的 live 结果

修复并重启本地网关后，以新的输出目录重新执行相同五臂、同一 HumanEval 单样本：

| Arm | acc | E2E | TTFT | input tokens | output tokens |
| --- | ---: | ---: | ---: | ---: | ---: |
| Opus 4.8 | 1 | 2.137 s | 1.412 s | 372 | 76 |
| Sonnet 5 | 1 | 2.318 s | 1.565 s | 372 | 76 |
| Opus 4.6 | 1 | 3.145 s | 2.468 s | 372 | 76 |
| DeepSeek V4 Flash | 1 | 3.952 s | 0.623 s | 232 | 378 |
| coding-auto | 1 | 2.397 s | 1.646 s | 372 | 76 |

五条请求都由 EvalScope 可执行验证通过，usage 全部非零。Auto 本次路由到 Opus 4.6。
独立一 token 真实探针还确认 Claude Chat 最终 usage 保留 Anthropic 语义：2 个普通
input、212 个 cache-read、14 个 output，客户端收到归一后的 214 prompt、14 completion、
`[DONE]`；consume log 使用 `billing-usage-anthropic` 完成结算，并保留 cache usage。

这只是 live wiring gate，不是质量排名。一个样本无法比较四个候选，也不能证明 Auto
调度优于固定模型。

## HumanEval 20 题五臂 smoke

随后在同一入口、`temperature=0`、`max_tokens=2048`、单并发和 Docker sandbox 下完成
100 次真实生成：

| Arm | pass@1 | 平均 E2E | p99 E2E | 平均 TTFT |
| --- | ---: | ---: | ---: | ---: |
| Opus 4.8 | 100% | 2.655 s | 5.569 s | 1.685 s |
| Opus 4.6 | 95% | 2.550 s | 5.388 s | 1.583 s |
| Sonnet 5 | 95% | 2.671 s | 5.710 s | 1.769 s |
| DeepSeek V4 Flash | 85% | 6.855 s | 21.716 s | 0.574 s |
| coding-auto | 95% | 3.046 s | 5.537 s | 2.280 s |

Auto 的实际 20 次决策来自同一正式运行的 VSR `routing_decision` 事件，而不是请求形状
不同的二次探针：Opus 4.6 为 12 次、DeepSeek 为 7 次、Opus 4.8 为 1 次、Sonnet 为 0 次。
与四个固定臂的逐题实测结果连接后，18/20 次选择落在当题最优集合，命中率 90%；平均
routing regret 为 0.10，p50 为 0，p95 为 1。两个 regret=1 的任务中，Auto 的独立生成
反而都通过，而相同物理模型的固定臂单次生成失败，说明 20 题、单次 pass@1 的方差仍然
很大，不能据此训练或宣称 RouterDC 优于固定模型。

Auto 唯一失败是 HumanEval 19：它选择 DeepSeek，固定 DeepSeek 在同题通过，但 Auto
返回了未闭合 Markdown code fence，sandbox 因语法错误判失败。这是当前输出格式稳定性
问题，不是该题固定候选 oracle 所显示的误路由。下一阶段应增加重复次数并继续 MBPP、
LiveCodeBench 和 BFCL；评分、usage、流终止和结算必须同时通过。

## 输出上限供应商缺陷

路由校准的一 token 探针还暴露了当前 Claude 订阅源不遵守显式输出上限：20 条中选到
Claude 的 11 条实际返回 54–167 completion tokens，选到 DeepSeek 的 9 条均遵守
`max_tokens=1`。将 Claude 渠道临时指向本地 wire capture 后，确认 new-api 发出的 Anthropic
请求包含 `max_tokens: 1`，本地 mock 也正确返回 `finish_reason=length` 和 1 token；因此缺陷
位于当前订阅上游，不能靠网关截断输出或篡改 usage 掩盖。质量报告现在将路由选择评分与
生成协议合规状态分开，既保留 RouterDC 证据，也不会把供应商违规算作成功。

## EvalScope sandbox 清理

EvalScope 1.8.0 把 sandbox service 清理注册在 `atexit`。本机 Python 3.12 到达该阶段时
worker executor 已关闭，出现 `cannot schedule new futures after shutdown`，两次五臂
运行共遗留 10 个 `python:3.11-slim` sandbox 容器。本轮容器已按精确 ID 删除。

EvalScope 主分支已经将 sandbox shutdown 移到评测函数的 `finally` 中、在解释器退出前
执行。因此本地安全 wrapper 采用同一生命周期做法，在 `run_cmd()` 返回或抛错时显式
调用 1.8.0 的 process-level `SandboxService.shutdown_all()`，不自研容器扫描或全局删除。
单臂 live 复测显示 sandbox 被正常删除，退出后 `sandbox-*` 容器数量为 0。

官方依据：<https://github.com/modelscope/evalscope/blob/main/evalscope/run.py>；1.8.0
原实现没有这段 finally 清理：<https://github.com/modelscope/evalscope/blob/v1.8.0/evalscope/run.py>。
