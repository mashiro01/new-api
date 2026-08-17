# RouterDC 固定默认与 fallback 审计

日期：2026-08-15

## 结论

审计最初确认了三类固定路径：Semantic Router 配置中的 `providers.defaults.default_model: sonnet5`、RouterDC 低于阈值时选择候选列表第一项，以及 selector 异常或非法结果时由 extproc 选择首个有效候选。后两类已由 `0012-router-dc-fail-closed.patch` 删除；`0013-auto-route-decision-fail-closed.patch` 又清除了 selector 之前“无 recipe、无 decisions、classifier/decision engine 无结果”时回到全局默认的路径。RouterDC/Auto 不可用返回 503，deadline 返回 504，客户取消返回 499，无可路由语义返回 400，并且错误响应不写入已选模型 header。`default_model` 仍是 VSR 的通用配置必填项，但对外 Auto 路径不再把它当作失败兜底。

这次修正没有引入另一套路由或写死新的“稳定模型”。低置信度的长期策略仍应由同一套公开 EvalScope 结果选出预算内最稳定的合格 profile；在该数据可用前，明确失败比伪装成语义选择更诚实。

## 证据

- `deploy/semantic-router/config.yaml:17` 将 `default_model` 固定为 `sonnet5`。
- `deploy/semantic-router/config.yaml:95` 定义公开虚拟入口 `coding-auto`。
- `deploy/semantic-router/config.yaml:114-116` 的候选 recipe 同时包含 Sonnet 与 DeepSeek；它们是可选候选，不等于静态选择。
- `deploy/semantic-router/fixture-only/config.yaml:13` 也将 fixture 环境默认模型设为 `sonnet5`。这是测试部署配置，但可能掩盖空决策路径。
- 固定 VSR 上游的 `src/semantic-router/pkg/selection/router_dc.go` 原先在最高分低于 `MinSimilarity` 时调用 `defaultSelection`，返回 `CandidateModels[0]` 并伪造均匀分数；`0012` 已删除该函数，阈值未命中和 embedding 维度不一致现在都返回 `ErrRouterDCUnavailable`。
- 固定 VSR 上游的 `src/semantic-router/pkg/extproc/req_filter_classification_selector.go` 原先会在 selector 不可用、返回 error、invalid result 或 unknown model 时吞掉失败并返回首个有效候选；`0012` 已让这些 RouterDC 分支向上返回错误，并覆盖无有效候选、非法 selection context 和空 modelRefs。
- selector 之前的 decision engine 原先也会在 Auto recipe 未命中、classifier/decision 缺失或执行失败时返回 `default_model`；`0013` 已让 Auto 请求明确返回 503，空语义请求返回 400，同时保留显式物理模型 passthrough。
- 对非测试 Go 文件搜索“固定模型名与 default/fallback 同行”的结果只命中 provider 协议注释和阿里渠道的模型族默认列表，没有命中 auto 路由决策。

## 后续验证要求

1. 在 RouterDC 结果中单独计数正常语义决策、明确失败和生成阶段的安全 fallback，不能把它们合并成“选择 Sonnet”。
2. 每个 EvalScope 样本保存虚拟模型、实际选择模型、选择原因和 fallback 链的关联标识；面向客户仍只暴露虚拟模型身份。
3. Auto 请求不得触发全局默认路径；相关计数一旦非零就是基础设施/路由回归，必须阻断发布。
4. 调整默认策略前先跑同一份公开基准，比较质量、协议错误、p95/p99 和成本；不建立并行 v1/v2，直接在当前版本上持续迭代。
