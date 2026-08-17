# vLLM Semantic Router 是否提供独立选模接口

日期：2026-08-16  
资料范围：仅核对 vLLM Semantic Router 官方仓库 `main` 源码、官方运行说明与官方接口目录；源码基线为 2026-08-16 的 `251455d6d2c17de81d1ec12274548ccfa34d8de2`。

## 结论

当前官方实现**没有**一个公开、稳定的接口，可以在不执行上游推理的情况下运行完整的：

```text
signals -> decision -> model selection algorithm -> Router Learning/protection
        -> ranked candidates / final model
```

官方已有 `/api/v1/eval`，而且它确实不会调用 backend；但它只完成 signal 与 decision 求值，不运行 decision 内的 RouterDC 等具体模型 selector。它返回的 `recommended_models` 只是命中 decision 的 `modelRefs` 配置顺序，不是候选排序。[官方 CLI 说明](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/vllm-sr/README.md#L242-L275) [Eval service](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/services/classification_signal_contract.go#L11-L65) [Eval response 构造](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/services/classification_signal_response.go#L42-L85)

真正的模型 selector 只在 Envoy `ext_proc` 数据面路径中被调用。selector 内部已经产生了我们需要的 `SelectedModel`、`Score`、`Confidence`、`Reasoning` 和 `AllScores`，所以能力不是缺失，而是**没有被暴露为 selection-only API**。[Selector contract](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/selection/selector.go#L230-L285) [数据面调用 selector](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/extproc/req_filter_classification_selector.go#L79-L159)

因此，new-api 不能把 `/api/v1/eval`、`/classify/intent` 或 `recommended_models` 当成最终选模结果。若要让 VSR 负责智能排序、new-api 负责供应商执行与 fallback，需要增加一个很小但正式的 VSR 选模接口，或采用数据面回调拓扑。

## 逐项核对

### 1. Selection-only / route-only

- **有 decision-only 接口**：`POST /api/v1/eval` 强制评估全部 signals，匹配最佳 decision，并可按虚拟模型选择 recipe；官方 CLI 明确说明指定 entrypoint 时“不调用 backend model”。[CLI 文档](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/vllm-sr/README.md#L242-L275) [HTTP handler](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/apiserver/route_classify.go#L47-L71)
- **没有完整 model-selection-only 接口**：官方 API endpoint catalog 列出 classification、eval、embeddings、cache、memory、files 等接口，但没有 select、route-plan、rank-candidates 或同等接口。[官方 endpoint catalog](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/apiserver/routes_catalog.go#L38-L221)
- `/api/v1/eval` 的 response 只把命中 decision 的 `ModelRefs` 逐项复制到 `RecommendedModels`；该路径没有取得 selector registry，也没有调用 `Selector.Select`。[Eval response 构造](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/services/classification_signal_response.go#L59-L76) [Eval service](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/services/classification_signal_contract.go#L45-L65)
- `/classify/intent` 更不适合作为替代：它的 `recommended_model` 直接取命中 decision 的第一个 `modelRef`，不是运行算法后的 winner。[推荐模型源码](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/services/classification_signal_response.go#L115-L128)

### 2. Dry-run

- 官方所谓 prompt `eval` 可以视为 **signal/decision dry-run**，不能视为 **model selector dry-run**。返回的 algorithm 字段只是命中 decision 上配置的算法类型，plugins 也只是配置摘要。[Eval algorithm/plugins 构造](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/services/classification_signal_response.go#L88-L102)
- `trace=true` 会返回每个 decision 的规则树、matched 状态和 decision confidence；它不会返回每个模型的 selector score。[Decision trace](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/decision/trace.go#L8-L62) [Eval trace 接入](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/services/classification_signal_contract.go#L30-L65)

### 3. Ranked candidates

- selector 的内部 `SelectionResult.AllScores` 保存每个候选的分数，但类型本身没有 `RankedCandidates` 数组；如需排序，需要在明确处理并列、无效分数和 selector fallback 语义后，由服务端从 `AllScores` 生成稳定顺序。[SelectionResult](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/selection/selector.go#L230-L266) [selection result 校验](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/selection/selection_result.go)
- RouterDC 已对全部候选计算 similarity，再输出 softmax `AllScores` 和一个最终模型；因此新增 API 不需要重写 RouterDC，只需要复用现有 selector 结果。[RouterDC Select](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/selection/router_dc.go#L247-L328)
- 当前数据面只把最终 `selectedModel` 放入 `RequestContext`、metrics 和日志，`AllScores` 没有进入公开响应契约。[selector 调用结果处理](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/extproc/req_filter_classification_selector.go#L124-L158) [RequestContext 字段](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/extproc/request_context.go#L180-L205)
- 当前 Router Replay 的稳定 `RouteDiagnostics` 也只保存 method、reasoning、proposal/final model 等字段，没有 base selector 的 `AllScores`。因此不能通过“先执行，再读 replay”可靠获得完整候选排序。[Router Replay contract](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/routerreplay/store/store.go#L105-L153) [Replay diagnostics 构造](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/extproc/recorder_route_diagnostics.go#L17-L83)

### 4. 可利用的扩展点

- VSR 已定义统一的 `Selector` interface、`SelectionContext`、`SelectionResult` 和按 recipe 建立的 selector registry。这是实现独立 route-plan API 最应复用的正式内部边界。[Selector interface](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/selection/selector.go#L150-L285) [每 recipe registry](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/extproc/router_selection.go#L16-L66)
- 当前 selector registry 和完整 `SelectionContext` 构造都位于 `extproc`，而 `/api/v1/eval` 位于 classification service。若向上游增加接口，应抽出双方共享的 route-planning service；不应在 apiserver 复制一套 RouterDC、learning 或 session protection。[SelectionContext 构造](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/extproc/req_filter_classification.go#L217-L286) [selector registry](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/extproc/router_selection.go#L38-L66)
- ExtProc 会把 top-1 选择写成 `x-selected-model` 请求头，并改写请求中的 model，然后由 Envoy继续转发；这能支持“所有候选 backend 指向一个可信 new-api 内部回调”的无 fork 原型，让 VSR 选 top-1、new-api 执行实际供应商。[header contract](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/headers/headers.go#L14-L47) [路由请求构造](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/extproc/processor_req_body_routing.go#L153-L185)
- 上述回调拓扑只能得到 top-1，不能得到语义排序后的第二、第三候选；所以它可以验证协议与额外代理延迟，却不能单独满足跨模型 fallback。[数据面只保存 top-1](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/extproc/req_filter_classification_selector.go#L124-L158) [路由 header 只携带 model](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/extproc/processor_req_body_routing.go#L373-L382)

## 对 new-api 的建议

### 推荐：给 VSR 增加正式的 route-plan API

接口名称尚未由官方定义；可向上游提议 `POST /api/v1/select` 或 `POST /api/v1/route-plan`。它应在**不调用任何候选模型 backend**的前提下复用真实数据面的 recipe、signals、decision、selector 和 Router Learning/protection，并至少返回：

```json
{
  "recipe": "coding-auto",
  "decision": "coding-agent",
  "algorithm": "router_dc",
  "selected_model": "opus46",
  "score": 0.41,
  "confidence": 0.83,
  "reasoning": "...",
  "ranked_candidates": [
    {"model": "opus46", "score": 0.41},
    {"model": "sonnet5", "score": 0.34},
    {"model": "deepseekv4-flash", "score": 0.25}
  ],
  "selection_fallback_reason": null
}
```

这是新增契约建议，不是当前官方接口。实现时应直接消费现有 `SelectionResult`；排序必须稳定，并把 selector 自身 fallback、Router Learning 调整后的 proposal/final model、session hard lock 和未评分候选明确区分。[SelectionResult](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/selection/selector.go#L230-L266) [selector fallback](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/extproc/req_filter_classification_selector.go#L251-L295)

### 可并行验证：共享 backend 回调原型

不修改 VSR 时，可把候选模型的 backend 都指向 new-api 的可信内部 relay，由 VSR 改写 model 并发送 `x-selected-model`，new-api 再执行对应真实渠道。该方案使用的是 VSR 官方数据面行为，但“所有 backend 指向同一回调”是本项目集成推论，不是 VSR 官方部署建议。[model/backend 解析](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/extproc/processor_req_body_routing.go#L28-L61) [selected model header](https://github.com/vllm-project/semantic-router/blob/251455d6d2c17de81d1ec12274548ccfa34d8de2/src/semantic-router/pkg/extproc/processor_req_body_routing.go#L373-L382)

这个原型适合测量多一段 Envoy/VSR 转发后的 TTFT、stream、协议和内部鉴权，不应被当成 ranked fallback 的最终方案。

## 最终判断

| 能力 | 当前官方状态 | 是否满足 new-api |
| --- | --- | --- |
| 不调用 backend 的 signal/decision eval | 已提供 `/api/v1/eval` | 只能用于诊断 |
| 完整 selector 的 top-1 | 数据面内部提供 | 直接代理时可用 |
| 每候选分数 | selector 内部 `AllScores` | 未公开 |
| ranked candidates | 无公开契约 | 不满足 |
| selection-only + Router Learning/protection | 无公开接口 | 不满足 |
| top-1 sideband | `x-selected-model` | 可做回调原型 |
| 同一排序驱动 new-api 跨模型 fallback | 无 | 需要新增 route-plan API |

结论不是放弃 VSR，也不是在 new-api 重写 RouterDC。最小且长期正确的方向，是把 VSR 已有的内部 selector 结果正式暴露出来，让 VSR 保持唯一智能选模核心，new-api 根据有序候选负责渠道健康、供应商调用、首输出前 fallback、协议与计费。
