# Agent 调度质量 Smoke 报告

日期：2026-08-14  
实验：`agent-quality-v2-deepseek-official-20260814`  
状态：**DeepSeek 官方源与 VSR v13 完整矩阵 9/10；Auto 2/2 通过，样本量仍不足以评级或商用**

## 范围

使用 OpenAI Responses 协议和受控 Agent tool loop，对两个确定性的 Go
编码任务运行五个测试臂：四个固定模型与一个 Semantic Auto。每个 case
使用独立临时 workspace；模型只能列举、读取、覆盖普通文件和运行固定的
`go test ./...`。结果不保存 Prompt、回复、补丁、工具输出或凭据。

当前候选是 `claude-opus-4-8`、`claude-sonnet-5`、`claude-opus-4-6` 和
`deepseek-v4-flash`。它们只是当前方便测试的候选；Auto 配置和评测器都不
依赖固定的候选数量或名称。

## 本轮先修复的评测阻塞

1. Auto 合约漏报并行工具能力，带工具的 Responses 请求被入口校验直接
   拒绝为 400。评测合约与四个已验证候选现已声明该能力。
2. VSR 只识别嵌套的 Chat Completions 工具定义，丢弃 Responses API 的
   `type/name/parameters` 工具简写，导致 HTTP 200 但 `output` 为空。
3. VSR 不识别 Responses `input` 中的 `function_call` 和
   `function_call_output`，多轮请求会反复执行第一个工具。现在完整工具历史
   会转换为 assistant/tool 消息。
4. VSR 的 Responses 回译丢弃供应商 cache/billing usage。现在保留扩展字段，
   同时不允许上游别名字段覆盖标准 `input_tokens/output_tokens/total_tokens`。
5. `general-coding-unique` 的 verifier 把未修改的非 nil 空 slice 与 nil clone
   判为“修改输入”，使所有正确实现失败。该断言已改为比较元素内容。
6. DeepSeek 官方 Chat API 会严格校验并行工具历史：多个 tool call 必须位于同一
   assistant 消息，且 thinking 模式的工具调用必须在后续请求中回传
   `reasoning_content`。VSR v13 现在合并并行调用、保留标准 Responses reasoning
   item，并能在经过 new-api 网关时显式发送 DeepSeek `thinking` 开关。

## 当前完整矩阵

| 测试臂 | quick-edit | general-coding | quick-edit | general-coding |
|---|---:|---:|---:|---:|
| Opus 4.8 | PASS | PASS | 15.8s | 15.7s |
| Sonnet 5 | PASS | PASS | 63.7s | 33.8s |
| Opus 4.6 | TIMEOUT | PASS | 51.7s | 20.7s |
| DeepSeek V4 Flash | PASS | PASS | 4.1s | 7.6s |
| Semantic Auto | PASS | PASS | 13.5s | 27.5s |

Semantic Auto 的 quick-edit 四轮全部选择 `deepseekv4-flash`。general-coding
前两轮列举、读取文件时选择 `opus48`，后两轮写代码、运行测试时切换为
`deepseekv4-flash`。这证明当前路由不是固定模型，也不是每个会话强制粘住
一个模型；它能基于完整的当前 Agent 轨迹逐轮切换。

虚拟模型身份保持为 `coding-auto-eval`，实际候选只进入内部 header 和管理侧
评测记录。两个 Auto case 合计观测到 3,840 cache-read tokens，证明缓存 usage
已经跨过 VSR Responses 回译边界。本轮环境已预热，cache-write 为 0，因此还
不能评价冷启动写缓存和跨模型切换的缓存经济性。

## 结论

可用性方面，Responses 工具调用、多轮工具历史、虚拟模型身份、真实供应商
执行、逐轮语义切换和缓存计数已经组成一个可工作的端到端最小层。

效率方面仍不合格。最新 VSR v13 再次排除协议转换是主要损耗：general-coding
四轮请求转换合计 7ms。两个 Auto case 的 RouterDC 分别耗时 9.0s 与 9.2s，
general-coding 的推断上游时间为 17.3s。完整轨迹越长，单轮路由仍增长到约
4.0–4.4s；重复编码不断增长的 Agent 前缀依旧是首要网关性能瓶颈。

质量方面，2 个任务 × 1 次重复只能证明链路能正确完成，不能证明选择优于
最佳固定模型，更不能支持商用 SLA。

V13 矩阵中两个 Auto case 均通过，完整矩阵为 9/10；唯一失败是固定
Opus 4.6 在 quick-edit 中达到 45s turn timeout。这说明真实供应商波动
已经能改变一次小矩阵的总通过率，也再次证明必须增加重复次数并单独报告
网关、路由和供应商可靠性。

## 下一步

1. 已为不变的 24KiB 长上下文块增加有界 embedding 缓存；下一步用 256k
   holdout 验证命中与提速，并设计不改变 RouterDC 选择语义的短上下文增量
   表示，保持完整语义、不脱敏、不截断；
2. 做冷/热前缀和同模型/跨模型四组缓存实验，测命中率、token 与费用；
3. 扩充并冻结编码、调试、命令执行、长工具链、长上下文 holdout，至少重复
   10 次后计算 Auto 相对最佳固定候选的质量 regret；
4. 用 Claude Code、Codex、OpenCode 跑真实协议与行为矩阵；
5. 再测试并发、限流、供应商失败和输出前跨模型重路由。
