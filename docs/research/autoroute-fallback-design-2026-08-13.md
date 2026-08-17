# AutoRoute 智能调度与 Fallback 设计调研

日期：2026-08-13  
资料范围：仅使用 vLLM Semantic Router、Aurelio Semantic Router、OpenRouter、LiteLLM、Portkey 和 Envoy 的官方文档或官方仓库；所有网页均于 2026-08-13 访问。

## 结论

AutoRoute 的主能力必须始终是：**根据每个请求的任务、能力、上下文、thinking/effort、会话状态和运行证据，智能选择最合适的模型。** Fallback 只是首选执行失败后的可靠性层，不能用固定 Control、固定默认模型或随机分流替代智能选择。

推荐执行顺序：

```text
请求归一化与硬能力过滤
  -> Semantic Router 分析请求并给合格模型排序
  -> 选择排名第一的模型
  -> 同模型、同能力的健康渠道/endpoint 执行
  -> 尚未输出且错误可重试：先做受限的同模型渠道切换
  -> 同模型渠道耗尽：在 Router 已排序的兼容候选中选择下一模型
  -> 已向客户端输出：禁止透明 fallback，按原协议发送终态错误
```

这保留了 Auto 的本意：正常请求永远采用智能首选；只有首选无法安全完成时，才沿**同一份请求分析产生的候选排序**降级。Fallback 不是重新随机选模，也不是退回一条长期固定路线。

## 两类行为必须分开

### 智能模型选择

它回答“这个请求最适合哪个模型”。OpenRouter Auto 会先给请求分类，再根据任务类型、模型能力、工具支持、成本层级和实时市场信号排序，最终把筛选后排名靠前的模型组成 primary 与 fallback；分类/排名系统不可用时才使用默认集合。[OpenRouter Auto Router](https://openrouter.ai/docs/guides/routing/routers/auto-router)

vLLM Semantic Router 的职责同样是把 signals、projections、decisions 和 selection algorithms 组合成模型选择。其 session protection 还会考虑 tool loop、不可移植的 provider state、prefix cache、切换成本和会话漂移，而 endpoint 选择与负载均衡仍属于 Envoy/Kubernetes 层。[vLLM Semantic Router 配置](https://vllm-sr.ai/docs/installation/configuration/)、[Session-aware routing](https://vllm-sr.ai/docs/v0.3/tutorials/algorithm/selection/session-aware/)

Aurelio Semantic Router 更接近轻量意图分类器：低于 route threshold 时可以不返回匹配，阈值可通过标注数据优化；它不提供完整的商业网关故障恢复闭环。[官方 Router 文档](https://docs.aurelio.ai/semantic-router/user-guide/components/routers)、[Threshold optimization](https://docs.aurelio.ai/semantic-router/user-guide/features/threshold-optimization)

### 执行 Fallback

它回答“首选模型或渠道现在无法安全完成，下一次 attempt 去哪里”。OpenRouter、LiteLLM 和 Portkey 都把 provider/deployment failover 与跨模型 fallback 分层：先在同一模型的 provider/deployment 集合内消化瞬时故障，再在同模型整体不可用时进入跨模型链。[OpenRouter provider routing](https://openrouter.ai/docs/guides/routing/provider-selection)、[OpenRouter model fallbacks](https://openrouter.ai/docs/guides/routing/model-fallbacks)、[LiteLLM Router](https://docs.litellm.ai/docs/routing)、[Portkey fallbacks](https://portkey.ai/docs/product/ai-gateway/fallbacks)

因此 new-api 应把两个结果分别记录：

- `selected_model`：智能调度的首选模型；
- `executed_model`：最终成功执行的模型；
- 中间每个 provider/channel attempt 独立入账，并记录为什么从首选发生了偏移。

## Fallback 触发规则

### 可以自动 fallback

仅当**尚未产生任何客户端可见输出，也没有不可逆的工具副作用**时，允许对这些瞬时故障自动切换：

- 连接建立失败、DNS/TLS/网络断开；
- 首 token 前超时；
- 408、429；
- 500、502、503、504；
- provider overloaded/unavailable；
- 空响应或可证明无有效输出的上游协议故障。

Portkey 默认 retry 码是 429、500、502、503、504，fallback 可限制到明确状态码；OpenRouter 也把 rate limit、downtime 和 provider unavailable 纳入切换。[Portkey retries](https://portkey.ai/docs/product/ai-gateway/automatic-retries)、[OpenRouter errors](https://openrouter.ai/docs/api/reference/errors-and-debugging)

### 不应自动跨模型 fallback

- 400/422 参数、schema 或协议错误：先选错能力的模型是路由/档案缺陷，盲目换模型会掩盖问题；
- 401/402/403：鉴权、余额、权限或合规问题不能靠切模型修复；
- 客户明确禁止模型/供应商切换；
- tool loop 中存在待回传的模型专属 tool-call IDs；
- Responses `previous_response_id` 等不可移植 provider state；
- 已经发出任何文本、thinking、tool call、usage 或其他 SSE 事件；
- 已执行可能产生副作用的工具调用。

OpenRouter 明确区分 pre-stream 与 mid-stream：首 token 前仍可静默切换；一旦 HTTP 200 和部分输出已提交，就不能透明 failover，只能通过原协议的流内终态错误结束。[OpenRouter streaming errors](https://openrouter.ai/docs/api/reference/errors-and-debugging)

上下文超限原则上也不应在执行现场才发现。候选资格阶段应按 `input + requested output + safety headroom` 排除窗口不足的模型。LiteLLM 虽支持专门的 `context_window_fallbacks`，但也要求启用 pre-call checks 并掌握模型输入上限；对我们而言，运行时 context fallback 只能是模型档案漂移的最后防线，而不是正常调度路径。[LiteLLM reliability](https://docs.litellm.ai/docs/proxy/reliability)

## Retry 与 Fallback 预算

Retry 是对同一个 endpoint/deployment 的短暂重试；provider fallback 是同模型换渠道；model fallback 才是换模型。三者必须共享一个请求级总预算，避免嵌套后形成乘法放大。

建议首版约束：

- 单请求最多 3 次上游 dispatch：首选 1 次 + 最多 2 次恢复 attempt；
- 同 endpoint 最多重试 1 次，且仅对明确瞬时错误；
- 同模型优先换健康渠道，再进入 Router 的下一名模型；
- 所有等待和执行受客户 deadline/网关总 deadline 约束；
- 尊重合法的 `Retry-After`，但超过剩余 deadline 就立即切换或失败；
- 每次 attempt 都扣除剩余延迟预算、成本预算和输出风险预算；
- 全局再设置 retry concurrency budget，防止故障期间重试风暴。

Portkey 使用 1/2/4/8/16 秒指数退避，最多 5 次，并把累计等待封顶 60 秒；这说明成熟网关一定设置上限，但这个默认值对交互式 Agent API 太慢，不宜照抄。[Portkey retries](https://portkey.ai/docs/product/ai-gateway/automatic-retries)

Envoy 把 per-try timeout、backoff、retry trigger 和总请求 timeout 分开，还提供相对活跃流量的 retry budget；这是我们请求级 attempt budget 和全局并发 budget 的直接参考。[Envoy Gateway retry](https://gateway.envoyproxy.io/v1.2/tasks/traffic/retry/)、[Envoy retry budget](https://www.envoyproxy.io/docs/envoy/latest/api-v3/config/cluster/v3/circuit_breaker.proto.html)

## Fallback 后是否重新分类

**同一个请求失败后不应重新做语义分类。** 请求语义、工具和上下文并没有变化；再次分类只会增加延迟，并可能因非确定性产生另一套无法审计的结论。

正确做法是一次分析生成：

1. 硬过滤后的候选集合；
2. 首选模型；
3. 带分数和理由的兼容候选排序；
4. 每个候选的 thinking/effort、协议转换和上下文计划。

发生故障时，只更新运行时事实（渠道健康、剩余 deadline、已产生输出、会话锁、成本预算），然后从原排序中取下一个仍合格的候选。只有下一轮新的用户/tool 请求才重新分析；即便在同一会话中，也要受到 tool-loop 与不可移植状态硬锁保护。

vLLM 的 Router Learning 也把语义 decision 与跨请求 adaptation/protection 分开：运行时结果可以调整 stay/switch，但不需要把一次执行错误重新解释成新的用户意图。[Router Learning](https://vllm-sr.ai/docs/tutorials/learning/overview/)

## 健康、熔断与恢复

候选排序前先应用 endpoint 健康门禁：

- 按物理 channel/endpoint 统计连接错误、429、5xx、首 token 超时和成功率；
- 同一模型的一个坏渠道不能污染整个模型的效果评级；
- 达到最小样本量后用滚动失败率打开 circuit；
- OPEN 时从实时执行池移除，冷却后用少量 probe/half-open 请求恢复；
- 所有渠道都不健康时 fail closed 或进入一个明确标注的最后兜底，不应悄悄绕过熔断。

Portkey 支持按 strategy path 的绝对失败数或“失败率 + minimum_requests”开路，cooldown 后恢复；但它在所有目标均不健康时会绕过 breaker 重新使用所有目标，我们不应照搬这一行为。[Portkey circuit breaker](https://portkey.ai/docs/product/ai-gateway/circuit-breaker)

Envoy 则对每个 backend reference 独立维护 circuit breaker 计数，并通过 retry budget 限制恢复流量；这更符合渠道级隔离。[Envoy circuit breaker](https://gateway.envoyproxy.io/v1.2/tasks/traffic/circuit-breaker/)

## 会话与缓存亲和

Agent 会话不能每轮贪心切模型。稳定的 `session_id` 应建立：

- tool loop 和 provider-managed continuation 的硬锁；
- 模型与渠道的软亲和；
- prefix/prompt cache 的切换成本；
- 健康故障时允许逃逸，并记录 `route_changed`；
- 任务明显漂移或长时间 idle 后允许重新选择。

OpenRouter Auto 每轮仍从头排名，只在上次模型仍位于新请求的 top candidates 时复用；provider stickiness 用同一 session 保持缓存，sticky provider 失败时允许切到下一个 provider。[OpenRouter Auto session stickiness](https://openrouter.ai/docs/guides/routing/routers/auto-router)、[OpenRouter prompt caching](https://openrouter.ai/docs/guides/best-practices/prompt-caching)

vLLM Semantic Router 进一步明确：活跃 tool loop 和 `previous_response_id` 等不可移植状态应硬锁；普通会话把 prefix-cache、handoff 和近期切换作为 stay/switch 成本，而任务 decision 漂移后允许重选。[Session-aware routing](https://vllm-sr.ai/docs/v0.3/tutorials/algorithm/selection/session-aware/)

不要把 semantic **response** cache 默认用于 coding Agent。LiteLLM 官方指出多轮请求每次只增加少量内容，embedding 极相似，容易错误重放旧回答；provider prompt cache 与语义响应缓存必须分开治理。[LiteLLM caching](https://docs.litellm.ai/docs/proxy/caching)

## 对 new-api AutoRoute 的具体建议

### 1. 继续强化智能调度，不用 Canary/Control 替代它

每个 `auto` 请求都走真实智能分析和首选模型。Shadow、离线对照和流量实验只是验证方法，不应成为运行时长期把大多数请求送回固定规则的产品机制。

首要优化对象应是：

- coding/Agent 任务类型和复杂度分类；
- tools、structured output、协议和上下文硬过滤；
- thinking/effort 规范化及模型实际支持度；
- 按任务桶的质量、成功率、延迟、成本和缓存证据排序；
- 多轮 session 的 stay/switch 决策；
- Router confidence 校准和低置信度候选排序。

### 2. Fallback 使用 Router 排名，不另建固定模型链

Router 响应应成为一个 execution plan，而不仅是一个模型名：

```text
decision + confidence + ranked eligible candidates
+ per-candidate protocol/thinking/context plan
+ session lock/switch evidence
+ router config/profile revision
```

Fallback 只消费这份计划。若某候选在故障发生后因健康、剩余时间或协议约束失效，就跳过并记录原因；不能越过硬过滤，也不能退到配置中一个不透明的“万能默认模型”。

### 3. 保持两级 fallback

1. **渠道级：** 同一物理模型的兼容渠道之间切换，保持语义能力、thinking 和协议尽量不变；
2. **模型级：** 同模型全部渠道不可用后，才进入 Router 排名中的下一兼容模型，并重新执行该候选的参数/协议转换计划。

### 4. 让每个 attempt 可解释、可收费、可复盘

每个 dispatch 记录：首选/实际模型、渠道、attempt index、触发错误、输出是否开始、重试或 fallback 类型、Router 排名与 revision、session 切换、cache 影响、token/cost 以及最终 reconciliation。一个失败 attempt 也可能产生 prompt 成本，不能只记录最终成功模型。[OpenRouter errors](https://openrouter.ai/docs/api/reference/errors-and-debugging)

### 5. 先测试这组关键契约

- 429/503 在首 token 前能从同模型坏渠道切到健康渠道；
- 同模型耗尽后按 Router 第二名执行，而不是固定 default；
- 400/401/403 不跨模型盲重试；
- 首个 SSE 事件后任何错误都不透明切换；
- tool loop、`previous_response_id` 与有副作用工具触发硬锁；
- fallback 候选仍满足 tools/schema/context/thinking/effort；
- 3 次 dispatch 总上限与 deadline 能终止所有嵌套路径；
- breaker 隔离单个渠道，half-open 恢复不制造流量尖峰；
- session 正常时保持 cache affinity，渠道故障时可逃逸；
- Router 超时只降级到版本化、可审计的合格候选排序，不绕过硬门禁。

## 最终边界

Semantic Router 负责“理解请求并给模型排序”；new-api 负责“验证候选、执行、故障恢复、协议、会话、计费和审计”；底层 Envoy/负载均衡器可负责具体 endpoint 的连接、健康和受预算重试。

Fallback 的价值是保护智能调度的结果不被瞬时基础设施故障破坏，而不是取消智能调度。正常路径应尽可能一次选对并一次成功；Fallback 发生率越高，越说明模型档案、健康过滤或调度策略需要优化，而不是说明应该扩大 fallback 链。
