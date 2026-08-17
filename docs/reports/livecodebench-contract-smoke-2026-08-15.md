# LiveCodeBench 虚拟模型契约小样本报告

2026-08-15 使用 EvalScope 1.8.0 的 LiveCodeBench v6，对同一 new-api
虚拟模型契约做了三题、五臂的真实连通性测试。四个固定臂是单候选 Auto 渠道，Semantic
Auto 为 `coding-auto-eval`；所有请求都经过外层鉴权、契约、协议转换、状态、计费和身份隐藏。
这只是小样本 smoke，不是调度质量结论。

| 测试臂 | pass@1 | 平均 E2E | 平均 TTFT | 平均输出 token | 最大输出 token |
| --- | ---: | ---: | ---: | ---: | ---: |
| Opus 4.8 | 3/3 | 51.323s | 1.809s | 4444.0 | 13252 |
| Sonnet 5 | 3/3 | 31.124s | 1.783s | 2653.7 | 7881 |
| Opus 4.6 | 3/3 | 51.780s | 2.363s | 4294.7 | 12804 |
| DeepSeek V4 Flash | 1/3 | 18.207s | 1.996s | 1406.7 | 2048 |
| Semantic Auto | 3/3 | 41.686s | 6.488s | 3078.0 | 9154 |

Semantic Auto 的三个计分结果选择了 Opus 4.8 一次、Opus 4.6 两次，三题均落入实测
最优集合，质量 regret 为 0。和 MBPP 20/20 全选 Opus 4.6 相比，本批至少证明 RouterDC
会随完整请求改变选择；三题仍不足以证明选择策略优于固定模型。

## 暴露出的真实问题

第一题首次选择 Opus 4.8 后，VSR 执行返回 500，外层暴露虚拟模型 503。EvalScope
默认又发起一次请求，第二次才成功，所以表面的 3/3 实际对应四次网关调用：原始调用成功率
只有 3/4，任务重试后成功率才是 3/3。四次 RouterDC 延迟为 2293、0、2574、1454ms，
平均约 1580ms。路由日志导出器因“四个决策无法对应三个样本”而拒绝生成报告，这个
fail-closed 行为是正确的。评测配置现已把模型重试固定为零，并保留单样本错误，后续结果
不会再把网关失败藏在评测框架重试后面。

请求的输出上限是 2048 token。DeepSeek 遵守上限，但两题在到达上限时未完成答案；三个
Claude 固定臂和 Semantic Auto 却分别出现 7881 到 13252 token 的输出，说明当前 Claude
订阅 source 不遵守显式输出限制。pass@1 通过不能抵消这个契约违规：它会破坏客户对延迟、
成本和输出边界的预期。该 source 在 capability probe 证明合规前应被标记为不合格候选，
不能由虚拟模型静默接受。

标准渠道检测已复用同一请求链增加输出边界探针：要求生成明显超过 16 token 的内容，同时
发送 16 token 硬上限，并核对供应商 usage。真实复测中 Opus 4.8、Sonnet 5、Opus 4.6
都返回 97 completion tokens，三个单候选 Auto 和完整 Semantic Auto 检测均明确失败；
DeepSeek 返回不超过 16 token，检测通过。单候选 Auto 不配置 Router 时检测入口也已修正，
不再因空 Router 崩溃。

thinking/effort 本身没有在 VSR 往返中丢失。外层 new-api 通过签名内部控制传递虚拟契约，
内层在实际 provider 转换前重新应用。与此同时修复了一个边界：thinking=disabled 时，
现在会清除 VSR 请求中可能残留的 OpenAI Chat、Responses 或 Anthropic effort；
thinking=enabled 则必须携带合法 effort。disabled 和 medium 的真实 Semantic 请求均已返回
200，公开模型身份始终为 `coding-auto-eval`。

## 2026-08-16：选择与执行已经拆开

针对第一项阻塞，VSR 现在增加了内部 `selection-only` 路径。它仍使用完整请求和同一套
RouterDC 选择逻辑，但在调用任何模型供应商之前直接返回选择结果。new-api 验证选择结果
属于本轮合格候选后，把它放到物理执行链首位；其余合格候选保留为首包前 fallback。路由
请求本身不进入供应商尝试记录、不参与客户计费，也不改变公开模型身份。

真实链路复测中，RouterDC 为短请求选择 `deepseekv4-flash`，new-api 只记录一次物理供应商
调用并在约 1.5 秒内返回 200。随后临时把该测试渠道指向不可连接地址：第一尝试在任何客户
输出前发生 transport failure，new-api 自动切换到 `opus48`，第二尝试成功，整次请求约
4.5 秒并仍以 `coding-auto-eval` 返回。测试后 DeepSeek 地址已恢复为
`http://127.0.0.1:18000`。这证明了原报告中“VSR 选中供应商失败后外层无法 fallback”的
故障已经消除。路由审计也已修正：`suggested/planned` 保留 RouterDC 首选，
`actual_candidate` 记录真正成功的 fallback，而不是错误地继续记录首选。

当前接口只返回 RouterDC top-1；其余 fallback 暂按 new-api 已过滤后的可靠性顺序执行。
VSR 内部已有全候选分数，但官方没有 route-plan/ranked-candidates API。下一层应把当前最小
接口扩展为返回有序候选分数，再验证语义排序 fallback 是否优于可靠性排序；不能把
`/api/v1/eval` 的配置顺序误当成 RouterDC 排名。

## 当前结论与下一步

Semantic Auto 还不能上线。当前最重要的两个阻塞是：

1. capability probe 必须把 `max_tokens` 等输出契约作为硬验收项。无法遵守的 provider
   profile 应 fail closed；不能靠静默截断一个已经失真的流伪装合规。
2. selection-only 现已输出 RouterDC 的完整候选排序。new-api 不再用本地静态顺序补齐
   fallback，而是校验并执行同一份语义排序；缺项、重复、越权候选、top-1 不一致或响应
   过大都会让虚拟模型直接失败关闭。下一步仍需用 EvalScope 故障与质量矩阵扩大验证。

完成这两项和无隐式重试复测后，再扩大 LiveCodeBench、BFCL 和 Agent 样本，才有资格讨论
调度收益、稳定性与效率。
