# Semantic Router 原生选模能力与 new-api 集成边界

日期：2026-08-14  
资料范围：仅使用 vLLM Semantic Router 官方文档、官方仓库源码与 canonical config，以及 Aurelio Labs Semantic Router 官方文档与仓库。

## 结论先行

当前 `category -> new-api candidate` 的静态映射应删除。它绕开了引入 vLLM Semantic Router（下文简称 VSR）的主要价值。

VSR 原生并不只是分类器。它把路由拆成：

```text
signals -> projections -> decision -> modelRefs -> selection algorithm
                                      -> Router Learning/protection -> final model
```

- signals、projections 和 decisions 判断请求是什么、需要什么；
- 一个 decision 可以声明多个 `modelRefs`；
- `decision.algorithm` 在这些候选中做真正的动态选择；
- Router Learning 可以再根据历史效果、工具循环、会话连续性、prefix cache、切换成本、延迟和可靠性调整模型；
- 最终结果是一个模型，不是只返回一个 category。

官方文档明确说明 algorithm 只在 decision 暴露多个 `modelRefs` 后生效，并用于避免“硬编码一个 winner”。[Decision 文档](https://vllm-sr.ai/docs/tutorials/decision/overview/) [Algorithm 文档](https://vllm-sr.ai/docs/tutorials/algorithm/overview/)

但当前 new-api 使用方式存在一个关键陷阱：VSR 的控制面分类接口不是完整选模接口。官方源码中 `/classify/intent` 的 `recommended_model` 直接取 matched decision 的第一个 `modelRef`；`/eval` 返回的是所有 `modelRefs`，不会执行并返回 RouterDC/Multi-Factor 的最终选择。[classification_signal_response.go](https://github.com/vllm-project/semantic-router/blob/main/src/semantic-router/pkg/services/classification_signal_response.go) 真正的 selector 在 VSR 数据面请求处理中运行。[req_filter_classification_selector.go](https://github.com/vllm-project/semantic-router/blob/main/src/semantic-router/pkg/extproc/req_filter_classification_selector.go)

因此，不能通过继续扩展 `decision -> category -> candidate` 映射修复问题。必须先决定如何让 new-api 获得 **VSR 完整 selection pipeline 的最终结果**。

## 两个同名项目不是同一层能力

### Aurelio Labs Semantic Router

Aurelio 的 `SemanticRouter` 是 embedding route classifier：用 route utterances 表示语义类别，调用后返回 `RouteChoice(name, score, ...)`；无匹配时可以返回空。它支持返回多个达到阈值的 route 及其 similarity score。[SemanticRouter 指南](https://docs.aurelio.ai/semantic-router/user-guide/guides/semantic-router) [v1 多 route 返回方式](https://docs.aurelio.ai/semantic-router/user-guide/guides/migration-to-v1)

它原生支持：

- dense embedding 路由；
- dense + sparse 的 `HybridRouter`，用 `alpha` 调整语义与关键词权重；
- 全局或逐 route 阈值；
- 用标注的 `(utterance, target route)` 数据执行 `fit` 和 `evaluate`，优化每条 route 的阈值；
- 动态增删 route；
- dynamic route：route 命中后用 LLM 抽取函数参数。

[Router 类型与阈值](https://docs.aurelio.ai/semantic-router/user-guide/components/routers) [阈值优化](https://docs.aurelio.ai/semantic-router/user-guide/features/threshold-optimization) [Dynamic Routes](https://docs.aurelio.ai/semantic-router/user-guide/features/dynamic-routes)

它不原生提供模型质量/成本/延迟/负载的候选模型 selector，也不承担供应商协议、渠道健康、fallback、计费或完整推理网关。它适合借鉴 route 样本、dense+sparse、阈值校准和 `no_match`，但不能替代 VSR 的模型选择层。

另外，Aurelio 文档中的 “dynamic route” 指 LLM 为函数调用生成参数，不是动态选择 LLM。[Dynamic Routes](https://docs.aurelio.ai/semantic-router/user-guide/features/dynamic-routes)

### vLLM Semantic Router

VSR 是完整的 signal-driven model routing control plane。它把 route eligibility、模型候选和选模算法分开；支持单模型选择和多模型 orchestration。[官方介绍](https://vllm-sr.ai/docs/intro/) [Algorithm 总览](https://vllm-sr.ai/docs/tutorials/algorithm/overview/)

这正是本项目应继续采用的基础设施。

## VSR 原生智能能力

### 1. Signals：识别请求事实

VSR 的 signal 层支持 heuristic 和 learned detectors。官方目录包括 domain、complexity、embedding、keyword、language、context、structure、conversation、modality、preference、user feedback、PII、jailbreak 等。[Signal 总览](https://vllm-sr.ai/docs/v0.3/tutorials/signal/overview/)

对编码与 Agent 请求，应该让 VSR 判断：

- coding/debug/review/architecture/research 等任务语义；
- 难度、结构、多阶段特征和 reasoning 需求；
- 长上下文、工具循环、会话阶段、模态和用户偏好；
- 多个弱信号的置信度，而不是只返回一个粗粒度 `coding-route`。

### 2. Projections：组合多种信号

Projection 可以把多个 signal 值组成 score，再映射为命名区间。它适合构造 `request_difficulty`、`latency_sensitivity`、`agentic_complexity` 等派生信号，而不是把所有判断塞进关键词或单一 category。[Projection 总览](https://vllm-sr.ai/docs/tutorials/projection/overview/) [Projection Scores](https://vllm-sr.ai/docs/tutorials/projection/scores/)

### 3. Decisions：产生候选集合，而非唯一模型

Decision 支持稳定优先级及 AND/OR/NOT/composite 规则，并通过 `modelRefs` 声明该策略允许的候选模型。官方明确把 deployment binding、decision matching、model selection algorithm 和 plugins 分开。[Decision 总览](https://vllm-sr.ai/docs/tutorials/decision/overview/)

正确的 normal coding decision 应类似：

```yaml
modelRefs:
  - model: sonnet5
    use_reasoning: true
    reasoning_effort: medium
  - model: opus48
    use_reasoning: true
    reasoning_effort: high
  - model: opus46
    use_reasoning: true
    reasoning_effort: high
  - model: deepseek-flash
    use_reasoning: false
algorithm:
  type: router_dc  # 示例，最终算法须经评测确定
```

候选不应分别挂在互斥的 `general-coding -> sonnet5`、`complex-agent -> opus48` 静态别名上。正常业务 route 应有重叠候选池，硬策略 route 才可能只有一个模型。

### 4. Algorithms：真正的候选模型选择

VSR 最新官方算法目录包含：

- `router_dc`：按 query embedding 与模型描述/capability embedding 的相似度选模；
- `multi_factor`：组合 quality、latency、cost、load，并先执行可选 SLO 淘汰；
- `latency_aware`：按 TTFT/TPOT 运行指标选择；
- `hybrid`：组合多种 selector/learning evidence；
- KNN/KMeans/SVM/MLP：离线数据驱动的 selector；
- `prompt`：用一个 helper LLM 在受限候选中选择；
- AutoMix：小模型先运行、按验证结果升级；
- Confidence/Fusion/Ratings/ReMoM/Router Flow：多模型级联或编排。

[Algorithm 总览](https://vllm-sr.ai/docs/tutorials/algorithm/overview/)

`router_dc` 会给每个候选计算相似度和 softmax score，再选择最高项；官方源码的 `SelectionResult` 同时保存选中模型、置信度、解释与全部候选分数。[RouterDC 文档](https://vllm-sr.ai/docs/tutorials/algorithm/selection/router-dc/) [router_dc.go](https://github.com/vllm-project/semantic-router/blob/main/src/semantic-router/pkg/selection/router_dc.go) [SelectionResult](https://github.com/vllm-project/semantic-router/blob/main/src/semantic-router/pkg/selection/selector.go)

`multi_factor` 对每个候选计算：

```text
score = quality_weight * quality
      + latency_weight * inverse_latency
      + cost_weight * inverse_cost
      + load_weight * inverse_load
```

质量来自 model card 的 `quality_score`，延迟来自运行时 percentile，成本来自 pricing，负载来自 inflight；可在打分前用 TTFT、TPOT、cost 和 inflight SLO 剔除候选。[Multi Factor 文档](https://vllm-sr.ai/docs/tutorials/algorithm/selection/multi-factor/) [multi_factor.go](https://github.com/vllm-project/semantic-router/blob/main/src/semantic-router/pkg/selection/multi_factor.go)

因此，“VSR 是否只返回一个路由决策、不支持多模型评分”的答案是：

- decision 层只产生匹配策略和候选集；
- selection 层原生支持候选模型评分并选择最终模型；
- selector 内部保留 `AllScores`；
- 数据面默认响应暴露最终 decision、algorithm、confidence、model，详细 candidate scores 进入 Router Replay；
- `/classify/intent` 和 `/eval` 是分类/eval helper，不等于数据面 selection API。

[VSR Headers](https://vllm-sr.ai/docs/troubleshooting/vsr-headers/) [Router Apiserver API](https://vllm-sr.ai/docs/api/apiserver/)

### 5. Reasoning / effort

每个 `modelRef` 可配置 `use_reasoning` 和 `reasoning_effort`；provider defaults 定义默认 effort 及不同 model family 的协议字段，例如 chat-template parameter 或 OpenAI-style reasoning effort。canonical config 同时展示了这两层配置。[Canonical config](https://github.com/vllm-project/semantic-router/blob/main/config/config.yaml)

VSR 应决定语义上的 `reasoning on/off + low/medium/high`，但 new-api 仍需验证实际 channel/profile 是否支持，并完成 Claude/OpenAI/DeepSeek 等具体协议的无损转换。VSR 的 model-family mapping 不能替代 new-api 对每个商业上游的实测能力契约。

### 6. Router Learning、会话与反馈

Router Learning 位于 base selector 之后：adaptation 根据跨请求经验提出更优模型，protection 决定工具循环、会话、prefix cache、handoff cost 和 switch history 是否允许切换。[Router Learning](https://vllm-sr.ai/docs/tutorials/learning/overview/)

当前 `routing_sampling` 可以使用 quality seed、`good_fit`/`underpowered`/`overprovisioned`/`failed` outcome、延迟、cache reuse、effective input cost 和可靠性证据；候选集可选择 decision、同 tier 或全局模型集合。[Adaptation](https://vllm-sr.ai/docs/tutorials/learning/adaptations/)

这意味着会话粘性和学习不应由 new-api 再写一套竞争性“智能分数”。new-api 应提供可信 session/conversation identity 与 outcome，并只保留协议/副作用等不可切换门禁。

Router Learning 不会在请求路径直接改写 recipe；官方提供离线 recipe-learning，从 replay/outcome 产生 findings、experiment results、recipe patch 和 experience seed pack。[Router Learning：Offline Recipe Learning](https://vllm-sr.ai/docs/tutorials/learning/overview/)

## 任意数量和可替换候选

VSR 的候选数量不是写死的：

- `providers.models[]` 是共享部署模型列表；
- `routing.modelCards[]` 是模型描述、capability、context、quality 等路由画像；
- 每个 decision 的 `modelRefs[]` 是该策略的候选集合；
- `entrypoints` 和 `recipes` 可以暴露多个自定义虚拟模型，每个 recipe 有独立 signals/projections/decisions，同时共享 providers 与 model cards；
- 请求命中 entrypoint 后不会把虚拟模型名转发给真实 backend。

[VSR Configuration](https://vllm-sr.ai/docs/installation/configuration/)

所以从 4 个模型改成 3、5、6 或更多模型，不需要修改路由核心代码；需要更新 provider binding、model card、相关 decision 的 `modelRefs`，并补充该算法需要的 description、capabilities、quality seed、训练样本或 runtime evidence。

“配置驱动”不等于“无需验证”：不同 selector 对候选数据有不同要求，新增模型必须经过固定评测、profile probe 和 shadow/replay 检验。

## 不同层的职责边界

| 能力 | VSR | new-api |
| --- | --- | --- |
| domain/intent/complexity/context/structure 信号 | 主责 | 生成协议无关、最小必要的可信输入 |
| 多信号融合与 decision 匹配 | 主责 | 不再做 category 静态模型映射 |
| decision 内候选模型评分、排序和最终建议 | 主责 | 只接受当前请求 eligible set 内的结果 |
| reasoning/effort 语义建议 | 主责 | 校验真实 profile 并转换 provider 参数 |
| Router Learning、stay/switch 智能 | 主责 | 提供可信 session/outcome；保留不可迁移门禁 |
| 客户协议、tools、schema、stream、continuation | 可识别 signal | 硬契约主责 |
| context/output 安全预算 | 可作为 signal/模型画像 | 按真实渠道、协议和 adapter 做最终硬校验 |
| 租户权限、地域、隐私、商业许可 | 可作为二次 policy signal | 鉴权与硬门禁主责 |
| provider/channel 健康、429/5xx、重试 | 若 VSR 直接拥有 backend 可执行 | 当前体系由 new-api 主责，禁止两层重复重试 |
| 推理 fallback 与流式重放安全 | selector failure 可选第一个 candidate | 商业请求 attempt、首输出后禁止换模、计费一致性主责 |
| 语义路由指标、candidate scores、replay | 主责 | 保存 replay id 并关联商业 request id |
| usage、预扣、结算、退款、发票 | 可提供成本优化特征 | 唯一账务真值 |
| provider prompt cache | 可使用 affinity evidence | provider cache 参数与 usage 主责 |
| semantic response cache | 可选 route plugin | new-api 决定哪些商业 workload 允许启用 |

VSR 与 vLLM Production Stack 的官方边界也采用“语义选模型 vs 基础设施选 worker/副本”的双层结构：VSR 选最合适模型，Production Stack 负责服务发现、故障节点摘除、负载与 KV/prefix-aware 调度。[Production Stack 集成提案](https://vllm-sr.ai/docs/v0.1/proposals/production-stack-integration/)

## 当前集成的关键问题

### `/classify/intent` 不能作为完整选模 API

官方 Router Apiserver 把 `/classify/intent` 和 `/eval` 定位为“不发送 chat completion 的 classification helpers”。数据面则是 `/v1/chat/completions` 与 `/v1/responses`。[Apiserver API](https://vllm-sr.ai/docs/api/apiserver/) [Router API](https://vllm-sr.ai/docs/api/router/)

源码进一步确认：

- intent response 的 `recommended_model` 是 matched decision 的第一个 `modelRef`；
- eval response 的 `recommended_models` 是按配置顺序复制全部 `modelRefs`；
- selector 的 `Select()`、fallback、Router Learning 和最终模型只在数据面过滤器中执行。

[classification_signal_response.go](https://github.com/vllm-project/semantic-router/blob/main/src/semantic-router/pkg/services/classification_signal_response.go) [req_filter_classification_selector.go](https://github.com/vllm-project/semantic-router/blob/main/src/semantic-router/pkg/extproc/req_filter_classification_selector.go)

这正是“所有请求最终都是 Sonnet 5”的结构性原因：即使 VSR decision 配置多个模型，只读取 intent `recommended_model` 仍会固定拿第一个。

### 官方当前没有独立的 preflight selection endpoint

官方 Apiserver endpoint index 没有一个“执行完整 signals -> decision -> algorithm -> learning，但不调用上游模型”的公开 route-plan API。详细 selection scores 主要进入实际数据面请求的 Router Replay。[Apiserver API](https://vllm-sr.ai/docs/api/apiserver/) [VSR Headers](https://vllm-sr.ai/docs/troubleshooting/vsr-headers/)

因此必须从以下接入方式中做明确选择，不能继续模糊处理：

1. **VSR 进入真实数据面**：new-api 完成外层鉴权/契约处理后，把规范化请求交给 VSR；VSR 选模并把请求发送到 new-api 的可信内部 concrete-model relay。优点是不修改 VSR、完整获得 selector/learning/replay；缺点是引入内外两段 new-api/VSR 转发，需要严格处理 streaming、usage、内部鉴权、避免重复计费和重复重试。
2. **为 VSR 增加官方化 route-plan API**：在 VSR 侧复用同一 selection pipeline，返回 final model、reasoning、effort、confidence、algorithm、all scores 和 replay context，但不调用 backend。应优先向上游贡献；在合入前需要维护一个很小、严格 pin 版本的 patch。优点最符合 new-api 现有网关分层和 Claude/Responses/Chat 协议；缺点是短期存在上游补丁维护成本。
3. **把 VSR selection 重写进 new-api**：不推荐。它会复制 RouterDC/Multi-Factor/Learning，并再次形成两个相互冲突的智能核心。

## 推荐方向

推荐采用方案 2：让 VSR 拥有完整语义选模权，通过 selection-only route-plan contract 与 new-api 对接；同时准备方案 1 作为无需 fork 的对照原型，实测额外代理层的协议和延迟成本。

目标调用链应是：

```text
new-api: auth + virtual-model contract + hard eligibility
  -> VSR: signals + projections + decision + selector + learning/protection
  -> new-api: verify selected model is eligible
  -> new-api: channel health/capacity + provider adapter + billing
  -> VSR: replay-linked outcome
```

new-api 只能因以下明确原因否决 VSR 结果：

- 不满足 endpoint/protocol/tools/schema/modality/context/output/reasoning 能力；
- 不满足租户授权、地域、隐私或价格上限；
- 当前所有对应渠道不可用或已熔断；
- continuation/tool side effect/provider state 使跨模型迁移不安全。

new-api 不应再用 rank、default candidate 或 category 映射覆盖一个合法的 VSR final model。若 VSR 超时、无匹配或输出无效，使用单独版本化的 emergency baseline，并明确记录 `router_fallback_reason`；它是故障退化路径，不参与正常智能选择。

## 需要 grill-with-docs 的决策

### G1：接受哪种 VSR 集成拓扑？

必须在“VSR 真实数据面”与“向 VSR 增加 selection-only route-plan API”中选择。继续调用 `/classify/intent` 无法得到官方 selector 的最终结果，是已由源码确认的错误路径。

建议答案：选择 route-plan API，并以向上游贡献为目标；并行做一次真实数据面小原型作为性能/协议对照。

### G2：最终正常选模权是否明确归 VSR？

建议答案：是。new-api 先发布 eligible candidates，VSR 对其中候选评分并给 final model；new-api 只保留硬门禁否决权，不再二次软评分。

### G3：第一版 base selector 采用什么？

- RouterDC 最贴近“根据当前请求语义与模型能力动态选择”，但依赖可靠的 model descriptions/capabilities 和校准数据；
- Multi-Factor 能稳定组合全局 quality、实时 latency/cost/load，但其 quality 是模型级静态分，不天然反映某类 coding task 的适配度；
- Hybrid 可以组合两者，但配置与验证复杂度更高；
- Prompt selector 用 helper LLM 判断候选，能力直接但增加延迟、成本与新的失败面。

建议答案：先用 `router_dc` 作为请求语义 base selector，Router Learning 先 `observe`；待模型画像和在线指标可信后，再评测 `hybrid` 或 `router_dc + protection/adaptation`。Multi-Factor 可用于 latency/cost profile，不应单独承担编码质量判断。

### G4：模型画像的质量真值从哪里来？

VSR `multi_factor` 的 `quality_score` 是配置输入，不会自动变成可信质量；RouterDC 的模型描述也必须由评测证据维护。[Multi Factor](https://vllm-sr.ai/docs/tutorials/algorithm/selection/multi-factor/) [Model Performance Evaluation](https://vllm-sr.ai/docs/training/model-performance-eval/)

建议答案：公开 benchmark 只作冷启动先验；本项目固定 coding/Agent eval、协议 probe 与 replay outcomes 形成版本化 model card。没有证据的数据保持 unknown，不能用默认零值参与排序。

### G5：是否允许 Router Learning 在线 exploration？

官方 adaptation 的 `routing_sampling` 支持 posterior sampling，protection 可以在工具循环/会话风险下禁止切换。[Adaptation](https://vllm-sr.ai/docs/tutorials/learning/adaptations/)

建议答案：商业流量第一阶段只 `observe`，离线 seed + replay eval；达到质量门槛后才对明确可迁移的低风险请求开启有限 `apply`。这不是用静态路由替代智能，而是将学习的证据成熟度与正常 base selection 分开。

### G6：是否允许 VSR 决定 thinking/effort？

建议答案：允许 VSR提出 `use_reasoning + effort`，但它必须落在虚拟模型公开契约和 selected profile 支持范围内；new-api 负责具体 provider 字段映射、降级或拒绝，并记录任何转换。

### G7：多个自定义虚拟 Auto 模型怎样隔离？

VSR 已有 `entrypoints + recipes`：每个外部虚拟模型绑定独立 recipe，而 providers/modelCards 共享。[Configuration](https://vllm-sr.ai/docs/installation/configuration/)

建议答案：一个 new-api Auto channel/profile 对应一个 VSR entrypoint/recipe；不同优化目标用不同 recipe/weights/候选上限，不复制模型或写新的映射代码。

## 验收条件

修正后至少要证明：

1. 同一个 matched decision 内至少有两个 eligible `modelRefs`，且 selector 确实运行；
2. 固定异质请求集能产生非单一模型分布，且每次选择都有 candidate scores/algorithm/reason；
3. 候选从 4 改成 3/5/6 时只改配置、model cards 与评测证据，不改 new-api 路由代码；
4. `/classify/intent` 的首 `modelRef` 不再被当作最终选择；
5. VSR timeout/invalid output 才触发 emergency baseline，正常请求不走静态 fallback；
6. new-api 的每次否决都有硬约束 reason code，不能出现静态 rank 覆盖；
7. thinking/effort、tool loop、context、stream 和协议转换有跨模型契约测试；
8. VSR replay id 与 new-api request/attempt/billing 记录可关联；
9. 固定评测集报告路由选择质量、任务成功率、延迟、成本、fallback、模型集中度与协议损失；
10. 真实数据面与 route-plan API 两种拓扑有同请求一致性测试，证明 selection pipeline 没有漂移。

## 第一方资料索引

- [vLLM Semantic Router 官方仓库](https://github.com/vllm-project/semantic-router)
- [VSR 官方介绍](https://vllm-sr.ai/docs/intro/)
- [Signals](https://vllm-sr.ai/docs/v0.3/tutorials/signal/overview/)
- [Projections](https://vllm-sr.ai/docs/tutorials/projection/overview/)
- [Decisions](https://vllm-sr.ai/docs/tutorials/decision/overview/)
- [Algorithms](https://vllm-sr.ai/docs/tutorials/algorithm/overview/)
- [RouterDC](https://vllm-sr.ai/docs/tutorials/algorithm/selection/router-dc/)
- [Multi Factor](https://vllm-sr.ai/docs/tutorials/algorithm/selection/multi-factor/)
- [Router Learning](https://vllm-sr.ai/docs/tutorials/learning/overview/)
- [Adaptation](https://vllm-sr.ai/docs/tutorials/learning/adaptations/)
- [Configuration](https://vllm-sr.ai/docs/installation/configuration/)
- [Router data-plane API](https://vllm-sr.ai/docs/api/router/)
- [Router Apiserver API](https://vllm-sr.ai/docs/api/apiserver/)
- [VSR Routing Headers](https://vllm-sr.ai/docs/troubleshooting/vsr-headers/)
- [Canonical config](https://github.com/vllm-project/semantic-router/blob/main/config/config.yaml)
- [Aurelio Labs Semantic Router 官方仓库](https://github.com/aurelio-labs/semantic-router)
- [Aurelio SemanticRouter](https://docs.aurelio.ai/semantic-router/user-guide/guides/semantic-router)
- [Aurelio Router 类型](https://docs.aurelio.ai/semantic-router/user-guide/components/routers)
- [Aurelio 阈值优化](https://docs.aurelio.ai/semantic-router/user-guide/features/threshold-optimization)
- [Aurelio Dynamic Routes](https://docs.aurelio.ai/semantic-router/user-guide/features/dynamic-routes)
