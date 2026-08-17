# Auto 虚拟模型的权威会话状态与跨 Provider 延续

日期：2026-08-14

## 结论

`auto` 应当拥有一份与任何物理模型无关的、权威的会话状态，并在其旁边保存按 Provider 隔离的不透明 continuation artifact。这个架构可行，也比“遇到签名就锁死在原 Provider”更符合虚拟模型的产品目标。

但这里的保证需要说准确：`auto` 可以保证对话语义、工具执行轨迹、客户可见内容和任务阶段连续；它不能把 Claude、OpenAI、Gemini 等模型的私有思考状态翻译成另一个模型能够继续运行的内部状态。跨 Provider 时，新模型从完整通用状态重新开始本轮 reasoning；原 Provider 的私有 artifact 仍原样保留，以便以后切回。

因此，已有的 Provider artifact 通常不应成为切换模型的理由。只有当当前步骤本身尚未形成可移植的稳定状态时，例如流式工具调用只收到一半、Provider 托管工具尚未产出可携带结果，才应暂时排除不兼容候选。

## 状态模型

推荐把一条虚拟模型会话看成三个并列部分：

```text
VirtualConversation(auto)
  canonical_state       # auto 的权威、Provider 无关状态
  provider_branches     # 按 Provider/协议/账号范围隔离的原始 artifact
  execution_ledger      # 每轮路由、调用、流式提交、用量和幂等记录
```

### 可以统一管理的 canonical state

- `auto` 的公开模型 ID、契约版本和 256k 上下文规则；
- system/instructions 及其作用域；
- 有顺序的 user/assistant 消息和 text/image/file 等内容 part；
- 工具定义、tool choice、并行工具设置；
- 工具调用 ID、名称、完整参数、结果、错误及调用—结果配对；
- 客户请求的 thinking/effort 意图，而不是某一厂商的具体参数值；
- 客户可见的 reasoning part、最终文本、拒绝和 finish reason；
- usage、缓存读写、计费、响应状态和错误；
- 每轮的父 revision、请求幂等键和响应 ID。

Vercel AI SDK 的 `ModelMessage` 是一个适合借鉴的形状：消息由 typed parts 组成，tool call/result 通过 `toolCallId` 关联，part 可以携带 `providerOptions`；输出 reasoning part 也可以携带 `providerMetadata`。这证明“通用 part + Provider 附属信息”是成熟实现已经采用的边界，但我们不能直接把一个无类型 map 当成无损协议存储。[ModelMessage](https://ai-sdk.dev/docs/reference/ai-sdk-core/model-message) [UIMessage](https://ai-sdk.dev/docs/reference/ai-sdk-core/ui-message)

### 必须按 Provider 原样保存的 branch

每个 artifact 至少需要记录：

```text
provider family
upstream account/channel scope
protocol and adapter revision
source response/item/block/tool-call ID
exact turn/item/block position
raw bytes or lossless structured payload
replay policy and lifecycle status
```

这里包括：

- OpenAI reasoning item 的 ID、summary、`encrypted_content` 以及 Responses continuation 关系；
- Anthropic thinking/redacted-thinking block、signature 及原始块顺序；
- Gemini thought signature 及其所在的准确 Part，尤其是并行函数调用时的位置；
- DeepSeek tool-call assistant turn 的完整 `reasoning_content`；
- Provider 托管工具、文件、容器等只能在原 Provider 范围内解释的引用。

这些数据可以存储、校验和在同 Provider 请求中重放，但不能伪造、概括后替换、移动到别的位置，或错误地包装成另一个 Provider 的内部 reasoning。

官方协议给出的边界很明确：

- OpenAI 支持手工回放完整 input/output items、`previous_response_id` 链和 Conversations 三种状态方式；手工管理状态时需要回放前序输入和 response output items，`store:false`/ZDR 场景还要携带返回的 encrypted reasoning item。[Conversation state](https://developers.openai.com/api/docs/guides/conversation-state) [Latest model / reasoning context](https://developers.openai.com/api/docs/guides/latest-model)
- OpenAI 工具续接依靠相同的 `call_id` 配对 `function_call` 与 `function_call_output`；reasoning model 在工具调用响应里产生的 reasoning item 也要与工具结果一起回传。[Function calling](https://developers.openai.com/api/docs/guides/function-calling)
- Anthropic 工具循环要求最后一条 assistant message 的完整 thinking/redacted-thinking blocks 原样、原序返回；signature 是不透明数据，修改或缺失会导致校验错误。官方允许 signature 在 Claude API、Bedrock 和 Vertex AI 上的 Claude 之间携带，但这不是跨模型厂商通用格式。[Extended thinking](https://platform.claude.com/docs/en/build-with-claude/extended-thinking) [Tool use](https://platform.claude.com/docs/en/agents-and-tools/tool-use/how-tool-use-works)
- Gemini GenerateContent 本身是 stateless；thought signature 是加密的 reasoning state，必须放回收到它的原 Part。Gemini 3 的并行调用只在第一项 function call 携带 signature，顺序多步则每步首个 function call 都要保留，不能把并行 call/result 交错重排。[Thinking](https://ai.google.dev/gemini-api/docs/generate-content/thinking) [Thought signatures](https://ai.google.dev/gemini-api/docs/generate-content/thought-signatures)
- DeepSeek 普通无工具轮次无需回传旧 `reasoning_content`；但请求携带 tools 时，必须完整回放工具调用轮次的 `reasoning_content`、tool calls 和 results，否则会返回 400。[DeepSeek thinking mode](https://api-docs.deepseek.com/guides/thinking_mode/)

## 跨 Provider 时的处理规则

### 可以重建

- 普通文本、图片/文件输入（目标模型能力和访问权限允许时）；
- system/instructions；
- 已完成的 assistant 文本；
- 已完成且参数 JSON 有效的工具调用；
- 已完成的工具结果与错误；
- thinking/effort 的客户意图，经目标模型 capability profile 映射为该 Provider 的参数。

这些内容从 canonical state 投影成目标协议。新的物理模型会看到相同任务事实和工具轨迹，然后重新开始自己的内部 reasoning。

### 可以不向目标 Provider 重放，但必须继续保存

- 旧 Provider 的签名、加密 reasoning、continuation token；
- 旧 Provider 的 prompt-cache handle；
- 旧 Provider 专属的内部 reasoning 文本或 block。

它们保留在旧 branch 中，切回该 Provider 时再按其规则重放。客户可见 reasoning 可以继续作为响应历史和审计数据存在，但默认不能冒充普通 assistant 文本注入另一 Provider；是否允许目标模型读取这类文字应是显式、经过评测的协议策略。

### 必须暂时阻止切换

- 流式响应尚未形成合法的完整 item，例如 tool-call 参数 JSON 尚未结束；
- 工具调用有副作用且执行结果未知，重试可能造成重复执行；
- Provider 托管工具仍在运行，且尚无可移植结果；
- 输入只含目标 Provider 无权访问的文件/容器引用，且没有保存原始内容；
- 目标候选不能表达当前请求的必需能力，例如必需的并行工具或模态；
- canonical revision 冲突，无法确定哪条会话分支是客户确认的历史。

这与“历史中出现过 Claude signature 就锁 Claude”不同：已完成的 Claude 轮次不会阻止下一轮选 DeepSeek；未完成且无法安全恢复的当前步骤才会形成短暂的候选约束。

## 两种客户端状态模式

### 客户端每次回传完整历史

收到请求后，将完整历史解析为 canonical parts，并对稳定前缀做内容哈希比较。客户端历史是本次请求的通用语义输入，但不是 Provider artifact 的完整来源：很多私有 artifact 不会通过统一协议暴露给客户。因此，若请求同时带有我们的虚拟 conversation/response 标识，应从服务端 branch 补回与该前缀严格匹配的 artifact；匹配失败时不能猜测或拼接旧 artifact。

没有任何服务端标识时，仍可跨 Provider 调度，因为完整通用历史足够让目标模型重新 reasoning；只是不能承诺继续利用旧 Provider 的私有 continuation 和原生 prompt cache。

### 客户端使用 `previous_response_id` 或 conversation ID

服务端状态是权威来源：先在 tenant + virtual-model 命名空间中解析父响应链，再追加本轮 input。VSR 的 `responsestore` 已提供 Response/Conversation 存储、`previous_response_id` 链解析、Redis backend、TTL 和 standalone/cluster 支持，适合直接作为持久化底座；其 Response Store 的 create 接口在 ID 已存在时返回错误。[VSR responsestore](https://pkg.go.dev/github.com/vllm-project/semantic-router/src/semantic-router/pkg/responsestore)

OpenAI Responses 还规定 `previous_response_id` 与 `conversation` 不能同时使用，并且通过 `previous_response_id` 续接时，上一响应的 `instructions` 不会自动带入下一响应。因此 `auto` 不能把 system/developer/虚拟模型契约委托给上游状态链；这些 instructions 必须保存在 canonical state，并在每一轮重新投影。[Responses API reference](https://platform.openai.com/docs/api-reference/responses)

不过 VSR 当前接口把 `StoreResponse` 与 `AddResponseToConversation` 分成两个操作，公开接口也没有 revision/CAS 参数。因此不能直接假设“保存响应、链接会话、提交 artifact”已经具备商业 API 所需的原子性；需要通过源码和并发测试验证，必要时在 Valkey 中增加 Lua/事务式原子 append 层，而不是重写整个 store。

两种模式同时出现时必须定义确定规则：完整历史不得与 `previous_response_id` 已包含的历史重复计入；若两者的 canonical prefix 不一致，应返回状态冲突错误，而不是静默选择其中一份。

## 流式状态、事务和幂等

流式协议不能等到最后才考虑状态。建议使用 append-only execution ledger，状态至少经历：

```text
accepted -> routing -> upstream_started -> streaming -> completed
                                             |-> incomplete
                                             |-> failed
```

具体要求：

1. 每个上游 stream event 先按 `(response_id, attempt, sequence)` 去重，再更新内存 accumulator；重连或重复事件不得产生第二份 tool call/reasoning。
2. text/reasoning delta 可以形成可恢复 checkpoint，但只有完整 item 才能进入下一轮 canonical projection。
3. tool-call ID、名称和参数必须聚合到协议完整边界；参数 JSON 未闭合时不得触发工具，也不得允许跨 Provider 继续。
4. Anthropic/Gemini 等 signature 可能在 block 后段到达，必须在 block 完成后把内容、位置和 signature 一起提交，不能先保存一个“无签名完成块”。
5. 完成响应、provider artifact、usage、父子链和 conversation revision 应作为一个逻辑提交；如果底层跨 key，使用 Valkey Lua 或数据库事务确保全成或全不成。
6. 客户重试使用 `(tenant, virtual_model, idempotency_key)` 定位同一 logical request；请求 payload hash 不同则报冲突，相同则返回已有进行中/完成结果，不能再次执行有副作用工具。
7. 同一父 revision 的并发继续默认只允许一个获胜，另一个返回 conflict；除非未来明确支持会话分叉并为分支分配新 ID。
8. 断流后不能把 partial assistant 内容当成 completed history。可以恢复同一上游 stream，或标为 incomplete 后由显式策略重试；任何重试都要保持 attempt ledger 和计费可审计。

LangGraph 的 checkpointer 设计可以作为事务语义参考：按 thread 保存逐步 checkpoint，并把 intermediate writes 与 checkpoint 关联；其文档也明确区分 thread-scoped checkpoint 与跨 thread store。它不应作为 Go 数据面的运行时依赖，但 checkpoint ID、parent、pending writes、状态历史这些概念值得迁移。[LangGraph persistence](https://docs.langchain.com/oss/python/langgraph/persistence)

## 成熟开源实现能复用什么

| 项目 | 可复用内容 | 不能直接当作最终答案 | 许可证 |
|---|---|---|---|
| VSR `responsestore` | Response/Conversation 接口、Redis backend、TTL、父响应链 | 尚需验证原子 append、revision CAS、artifact schema 和多租户隔离 | Apache-2.0 |
| Vercel AI SDK | typed content parts、tool call/result 关联、part-level provider metadata/options、流式 part 状态 | TypeScript 数据模型；generic map 本身不保证私有 payload 无损 | Apache-2.0 |
| Bifrost | Go Provider adapter 组织、统一 schema、stream accumulator、转换测试结构 | 日志存储不是权威 conversation store；通用 signature 字段不足以表达所有位置规则 | Apache-2.0 |
| LiteLLM | 大量 Provider 兼容样例、`provider_specific_fields`、reasoning/tool signature 转换案例 | 兼容映射可能有损，历史上也出现过 stream reasoning 丢失等问题；只作为 fixture donor | OSS core MIT，`enterprise/` 另有许可 |
| LangGraph | thread/checkpoint/parent/pending-write 模型、持久 checkpointer 思路 | Python graph runtime 与当前 Go/VSR 数据面不匹配 | MIT |

许可证来源：[VSR](https://github.com/vllm-project/semantic-router/blob/main/LICENSE)、[Vercel AI SDK](https://github.com/vercel/ai/blob/main/LICENSE)、[Bifrost](https://github.com/maximhq/bifrost/blob/main/LICENSE)、[LiteLLM](https://github.com/BerriAI/litellm/blob/main/LICENSE)、[LangGraph](https://github.com/langchain-ai/langgraph/blob/main/LICENSE)。如果迁移具体源码，应记录来源 commit、文件和改动，并保留许可证/NOTICE 要求。

## 对 `auto` 的产品承诺

客户始终只面对 `auto`：请求和响应的 model identity、256k 上下文、thinking/effort、工具行为、错误、用量和 SLO 都属于这个虚拟模型。内部 branch 名、签名和真实 Provider 不进入普通客户协议。

可以承诺：

- 完整对话事实、工具轨迹和任务阶段跨模型连续；
- 每轮都重新路由，历史 artifact 不会无故把会话锁死在单一模型；
- 切回旧 Provider 时，在协议允许且 artifact 仍有效的情况下继续利用其原生状态；
- 无法安全继续时返回 `auto` 的确定错误，而不是删除状态后碰碰运气。

不能承诺：

- 把某一模型的隐藏思维无损移植给另一模型；
- 跨 Provider 保持完全相同的内部推理路径；
- 在客户端不给完整历史、也不给虚拟响应 ID 时恢复未暴露的私有 artifact。

## 实施与验证顺序

1. 定义 canonical typed parts、artifact envelope、conversation revision 和 execution ledger；保持 `auto` 为唯一公开模型。
2. 启用 VSR Redis Response Store + Valkey，补齐 tenant/virtual-model 命名空间；验证重启和双实例读取。
3. 用官方 SDK/schema payload 建立 OpenAI、Anthropic、Gemini、DeepSeek 的非流式与流式 golden round-trip。
4. 加入同 Provider continuation、跨 Provider 切换、切回旧 Provider、并行工具、断流恢复和重复请求测试。
5. 对 response + conversation link + artifact commit 做故障注入和并发测试；不满足原子性时只补一个 Valkey 原子 append 层。
6. 最后把这份状态层接到 RouterDC：RouterDC 每轮读取 canonical routing view，选择物理候选，但不拥有会话状态，也不改变 `auto` 身份。
