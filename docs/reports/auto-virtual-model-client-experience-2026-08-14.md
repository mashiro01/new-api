# 从“能路由”到“像一个真正的模型”：Auto 虚拟模型的问题与修复

日期：2026-08-14

我们想做的 Auto，从来不只是把一个请求随机分给几个模型。
对使用 Claude Code、Codex 或 OpenCode 的客户来说，`coding-auto`
应该就是一个正常、稳定的模型：它有明确的上下文长度，支持工具调用、
thinking 和 effort，能续上一次对话，也能正确计算缓存和费用。
至于后面究竟是 Claude、DeepSeek 还是其他模型在执行，那应该是系统内部的事。

为了验证这件事，我们用一份 Manifest 将四个固定模型和 Semantic Auto
放进同一组 Responses Agent 编码任务。Manifest 本身只是内部评测配置，
但这轮真实的多轮工具调用，很快把“看起来已经可用”与“客户真的能用”
之间的差距暴露了出来。

## 第一个问题：工具调用看似成功，实际已经断了

最开始，Auto 连带工具的 Responses 请求都不一定能进入调度。
虚拟模型的能力声明漏掉了并行工具，因此一个候选模型明明能执行的请求，
会在入口直接被当成非法请求返回 400。这个问题修复得比较直接：
虚拟模型对外宣布什么能力，候选池中的可用 profile 就必须真的满足这个能力。

但请求进去之后，问题更隐蔽。VSR 当时只识别 Chat Completions
的嵌套工具定义，会丢掉 Responses 中常用的 `type/name/parameters`
简写。客户收到的仍然是 HTTP 200，但是 `output` 为空。从 API 监控看这是成功，
从 Agent 角度看，任务已经无法继续。

我们补全了 Responses 工具定义的转换，同时对首轮响应加了真实的
工具结构验证。修复后，200 不能只代表“链路没报错”，还必须带回客户协议中
合法的文本或工具调用。

紧接着，Manifest 又暴露了多轮工具历史丢失的问题。VSR 不识别 Responses
`input` 中的 `function_call` 和 `function_call_output`，后续请求中上一轮
的调用与结果会被遗忘。典型表现是 Agent 一直重复第一个工具，
看起来像模型陷入循环，其实是中间协议层把它的记忆丢了。

修复时，我们没有只补一个字段，而是把完整的工具轨迹恢复为
assistant tool-call batch 和与之配对的 tool result。这之后，Agent 才能正常经历
“查看文件—读取代码—修改文件—运行测试”这样的多轮过程。

## 第二个问题：切换模型绝不是换一个名字那么简单

当 Auto 开始真的在 Claude 和 DeepSeek 之间逐轮切换时，不同供应商对工具和
reasoning 历史的规则差异马上显现出来。

DeepSeek 会严格检查并行工具的排列：同一轮的多个 tool call 必须位于同一个
assistant 消息中，之后再跟上全部匹配的 tool result。thinking 模式下又多一层要求：
工具调用轮产生的 `reasoning_content` 必须在下一次请求中完整续传，
否则上游直接返回 400。Claude、OpenAI 和 Gemini 也各自有签名、块顺序或不透明
reasoning artifact 的要求。

我们先修复了 Manifest 真实触发的 DeepSeek 路径：连续的 Responses
`function_call` 会被合并成一个并行 assistant tool-call batch，之后完整跟上所有
tool result；`reasoning_content` 会被转成标准 Responses reasoning item，
在后续转回 Chat 时再恢复。

但对于“Claude 生成了一段工具历史，下一轮却切换到 DeepSeek thinking”这种情况，
系统不能凭空制造 DeepSeek 的 reasoning artifact。因此当前的测试 profile 显式关闭了
DeepSeek thinking，让 non-thinking 链路先保持正确。这不是最终答案，而是明确了一条
底线：Auto 只能在当前轮次能安全续传状态的候选中选择，不能为了切换而丢掉
reasoning，也不能伪造供应商签名。

下一步仍需要把这套处理扩展成通用的 provider artifact 契约，并用 OpenAI、
Anthropic、Gemini 和 DeepSeek 的官方载荷建立 golden round-trip 测试。

## 第三个问题：RouterDC 当时并没有看到完整任务

调度刚接入时，我们曾经看到请求几乎总是选中同一个模型。最初怀疑是
RouterDC 本身不够智能，但一组对照请求很快证明了真正原因：
当两个任务的最后一句都是 `Continue.` 时，即使其中一个前文是复杂账单审计，
另一个只是局部变量重命名，RouterDC 也会做出相同选择。

问题不在选择算法，而在数据边界：VSR 执行选择的时机早于 Chat 历史解析，
因此 RouterDC 实际只收到了最后一条用户消息。

我们将不可变的原始请求体转换成有序语义视图，把 system、user、assistant、
工具定义、工具结果、thinking/effort 以及缓存相关值都交给 RouterDC。
长内容按 UTF-8 安全的块进行 embedding 并聚合，但整体语义视图不脱敏、不截断。

修复后，两个同样以 `Continue.` 结尾的任务已经会产生不同的相似度分布：
局部重命名选中 DeepSeek，账单审计选中 Opus 4.8。在后续的真实 Agent 任务中，
Auto 也会在检查仓库时选择 Opus 4.8，在写代码和运行测试时切到 DeepSeek。
这至少证明了当前调度不再是写死模型，也不再是对整个会话强制粘住一个模型。

但完整视图也带来了新问题：我们每轮都在重复编码不断增长的 Agent 前缀。
现有两个四轮 Auto case 的 RouterDC 累计耗时约为 9.0 秒和 9.2 秒；
这是四轮累计，不是单次请求固定耗时。单轮从第一轮约 0.7 秒增长到第四轮约
4.0–4.4 秒。这是当前最明确的可控性能瓶颈。

## 第四个问题：聚合了多个模型，不等于有了虚拟模型

如果请求写的是 `coding-auto`，响应却突然显示 `claude-opus-4-8` 或
`deepseek-v4-flash`，那么对客户而言，Auto 并不是一个模型，只是一个不透明代理。
同样，如果客户明确指定的 effort 在转换中被删掉，或者不同轮次的默认 thinking
随选中的供应商变化，客户也无法对这个模型建立稳定预期。

现在，虚拟模型开始真正承担这层责任。客户显式给出的 thinking/effort
会优先于默认值，并通过内部传输穿过 VSR，不允许路由器擅自覆盖。
客户没有显式设置时，也是先按 `coding-auto` 的默认契约解析，然后再转成当前供应商的方言。
已经验证的 Responses 非流式响应会继续显示虚拟模型身份，真实候选只作为内部调度记录。

这一原则同样延伸到错误。RouterDC 超时、返回空选择或者选中未知候选时，
不能偷偷切换到一个写死模型，应该直接以虚拟模型故障返回
`503 auto_router_unavailable`。这样客户才能区分“请求本身不合法”与“Auto 服务当前不可用”。

## 第五个问题：缓存和账单不能在协议转换中消失

对 Agent 客户来说，长 system prompt、工具定义和不断增长的仓库上下文都可能反复出现。
缓存不只是一个性能优化，它会直接影响延迟和费用。

之前的 Responses 回译会丢掉供应商返回的 cache/billing usage，还存在别名字段覆盖标准
`input_tokens` / `output_tokens` / `total_tokens` 的风险。客户虽然收到了回答，
但用量记录和最终账单可能不完整。

我们修复了 Responses 回译边界，保留标准 token usage 和 provider 的 cache read/write
扩展，并阻止扩展字段反过来改写标准计量。在当前的两个 Auto case 中，
已经观测到总计 3,840 个 cache-read token 穿过整个 VSR Responses 转换边界。

但这仍然只能证明“用量传回来了”。这轮评测环境已经预热，没有观测到 cache write，
所以还不能说清冷启动时如何创建缓存，也不能证明切换物理模型后缓存能否被充分利用。
这部分需要用冷/热、同模型/跨模型四组受控实验单独测量。

## 第六个问题：上下文大小和上游行为也是虚拟模型的承诺

我们给 `coding-auto` 设定的起始公开上下文是 256k。这个数字不能只存在配置页上。
客户发送长对话、大工具输出或大型仓库内容时，请求必须真的能够穿过每一层。

早期 ExtProc 缓冲路径受 4MiB gRPC 消息上限影响，请求甚至可能还没到调度层就失败。
现在已经换成 128MiB streamed body 路径，解决了这个传输天花板。
但“能传输”不等于“256k 合约已经验证”。我们仍需要证明信息放在长上下文的开头、
中间和结尾时都能被正确使用，并且在并发和长时间使用下不出现内存或超时问题。

上游行为也不能被简单地当成 provider 自己的问题。测试中，某 Claude 订阅上游
明明收到了 `max_tokens: 1`，却报告了 6,672 个输出 token；另一次
`max_tokens: 32` 也报告了 455 个。对客户来说，这依然是 `coding-auto`
没有履行输出上限，不能用“上游返了 200”来宣称成功。

评测器现在会将这类响应标记为 `output_limit_violation`。真正的上线要求是：
不能稳定满足虚拟模型契约的 provider profile，就不应进入 ready pool。

## 评测自己也曾经误导了我们

这轮 Manifest 不仅发现了系统问题，也发现了测试集自己的问题。
`general-coding-unique` 的 verifier 曾经把“非 nil 空 slice”与“nil clone”
的差异判断为模型修改了输入，所有正确实现因此都会失败。

修正断言后，四个固定模型和 Auto 都能通过这个任务。这个插曲非常重要：
调度质量不能建立在手工猜测的标签和未验证的 verifier 上。在调整 RouterDC 之前，
我们必须先确定评测任务真的在测我们想测的能力，并通过各候选模型真实执行
来建立可接受候选集。

## 现在到了哪里

当前的 Auto 已经不是最初那个写死 Sonnet、只调分类接口或只看最后一句话的实现。
RouterDC 已经进入真实请求数据面，会根据完整 Agent 轨迹逐轮选择。
Responses 工具定义、多轮工具历史、并行工具、非流式虚拟模型身份和缓存 usage
已经组成一条能完成真实 Agent 任务的最小链路。

最新的十个 case 矩阵为 9/10，两个 Auto case 全部通过。唯一失败是固定 Opus 4.6
在 quick-edit 中触发 45 秒超时。这证明最小链路已经可工作，但两个任务、
一次重复远远不足以证明 Auto 的质量、稳定性或商用可用性。

## 现在仍然面临的问题

首先是调度质量。现在可以证明 RouterDC 确实使用了完整语义视图，也确实会切换模型，
但还不能证明它每次都选得更好。当前的候选相似度大量集中在 0.999 左右，
说明候选区分度和置信度还需要校准。我们需要更大的可执行编码、调试、命令执行、
长工具链和长上下文 holdout，才能计算 Auto 相对最佳固定模型的质量 regret。

其次是调度效率。完整语义视图解决了“没看到前文”的正确性问题，但导致前缀被反复编码。
现有 exact cache 对完全相同的请求很有效，实测已经从 889ms 降到 2–7ms；
但 Agent 每轮都会追加新内容，短轨迹在当前 24KiB chunk 下几乎不会命中。
下一步需要真实测试 stable-unit embedding cache、singleflight 和 miss batch，
并且与冻结的当前基线对照，确保原地更新后提速没有换来调度质量退化。

第三是会话持久性。VSR 的 Responses 状态当前仍使用内存存储。单进程不重启时可以续传，
但路由器重启、多副本切换或并发 continuation 时还没有可以对客户承诺的一致性。
这部分预计使用 VSR 自带的 Response Store 和 Valkey，而不是在 new-api 里重新造一套会话存储。

第四是完整协议矩阵。当前已经打通的是最小且真实的 Responses Agent 链路，
但 Chat Completions、Responses 和 Anthropic Messages 的流式/非流式、并行工具、结构化输出、
thinking 各模式、effort 各档位、同 provider 续传和跨 provider 切换仍需要组合验证。
特别是已经开始流式输出之后，不能再切换模型拼接另一段回答；只有在输出开始前，
且状态、幂等性和协议都安全时，才能考虑内部重路由。

最后是真实客户端和商用保证。内部评测器能证明协议字段和工具轨迹，
但不能代替 Claude Code、Codex 和 OpenCode 的长任务、断线恢复、并发会话和客户取消行为。
上游限流、超时、5xx、输出限制违约、缓存费用和虚拟模型计费也都需要单独对账。

## 我们最终希望客户感受到什么

对客户来说，理想的 Auto 不应该让人意识到背后有多个模型。客户只需要选择
`coding-auto`，按它公布的 256k 上下文、工具、thinking/effort、流式和缓存契约发送请求。
系统在每一轮选择更合适的模型，但保证前后的工具轨迹、reasoning 状态、用量和计费连续。
响应里的模型仍然是 `coding-auto`，出现问题时也返回稳定、可理解的虚拟模型错误，
而不是偷偷换成另一个模型继续。

我们现在已经完成了这个目标的第一条真实链路，也通过 Manifest 找到并修复了一批
原本会直接破坏客户体验的问题。但现阶段更准确的描述仍然是“可工作的端到端最小层”，
而不是“已经可以对外承诺的商用模型”。接下来的重点是用更完整的协议矩阵、更大的执行评测、
真实的缓存/延迟数据和多客户端长时间运行，把这个最小层逐步变成一个客户可以信任的模型。

## 相关记录

- [Agent 调度质量 Smoke 报告](./agent-quality-smoke-2026-08-14.md)
- [Auto route 数据面报告](./auto-route-data-plane-2026-08-14.md)
- [商用 Auto 路由 RFC](../rfcs/0002-commercial-auto-routing.md)
- [RouterDC 延迟优化与 Benchmark 方案](../research/routerdc-latency-optimization-2026-08-14.md)
