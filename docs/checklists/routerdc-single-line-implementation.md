# RouterDC 单线实施 Checklist

对应设计：[RFC 0003](../rfcs/0003-routerdc-virtual-model-runtime.md)

原则：生产始终只有一套当前 RouterDC。先冻结当前数字，再逐层修改同一实现；每层完成后立即跑隔离性能、协议回归和 EvalScope 质量，不保留旧实现开关。

## 0. 冻结当前基线

- [x] 固定 VSR commit、镜像 digest、配置 hash、patch 清单和部署参数。
- [x] 记录 encoder/tokenizer revision、22L/768d、dtype、pooling、CPU/GPU、容器资源和候选 profile。
- [x] 使用固定 fixture 隔离 provider 生成时间，测 cold、memo cold、warm prefix 和重复请求。
- [ ] 测上下文 2/8/24/32/96KiB 与接近 256k，Agent 轨迹至少八轮。已完成八轮及隔离 2/8/24KiB；24KiB 为 43.154s，96KiB 触发 30s gate，先修热路径再扩展 32/96KiB 与接近 256k。
- [x] 测并发 1/4/8/16/32 和相同 cold key burst。
- [x] 用 EvalScope 跑每个固定候选和当前 Auto；保存任务成功率、工具完成率、恢复率、延迟、token 和成本。已完成 HumanEval、MBPP 五臂各 20 题，BFCL v4 single/multi-turn gate、虚拟缓存 cold/warm，以及冻结 Agent 工具循环 smoke；完整结果与外部额度/CPU timeout 分类见 `docs/reports/canonical-evalscope-comparison-2026-08-16.md`。
- [x] 离线从同一 canonical state 让各候选分别执行下一轮，保存真实 verifier 结果。HumanEval/MBPP 各 20 题的固定候选 verifier 结果已冻结；后续 RouterDC 变化只重放选择并复用该矩阵，不重复调用 Claude。
- [x] 明确报告四轮累计约 9.2s 与各轮约 0.7s 到 4s，不能混成“单请求 9.2s”。
- [ ] 冻结公开 benchmark 的训练/校准集与 holdout；holdout 不参与调参。当前已固定 HumanEval、MBPP、LiveCodeBench、BFCL v4、SWE-bench Mini Agentic、TerminalBench 2.1 与性能/cache 配置，但现有 HumanEval/MBPP 40 行已参与视图与 margin 分析，只能作为 calibration；现有 routing-only holdout30 没有四候选 verifier 结果，不能充当质量 holdout。仍需记录不可变 dataset revision 并冻结新的 verifier holdout。
- [x] 产出基线报告及机器可读 manifest，确认不含密钥和客户内容。

退出条件：任何后续改动都能用同一命令、数据和硬件口径与本基线比较。

## 1. 先补观测，不改选择语义

- [ ] 增加 `semantic_view_build`、canonicalize、hash/lookup、singleflight wait、queue、tokenize、inference、pool/normalize、candidate score、route total 指标。已完成 semantic view、cache lookup、跨实例 coordination、embedding provider、pool/normalize、candidate score、route total、singleflight wait；Candle 把 tokenize/inference 封装在同一调用内，细分指标必须从后续 TEI/等价 provider 服务端采集。
- [ ] 报告 p50/p95/p99、encoded units/tokens/bytes、byte/token 加权命中率、eviction、队列和吞吐。已完成 provider 输入 chunk/bytes、按 cache outcome 的 byte counter、阶段 histogram 和 Eval 输出分位数；精确 tokenizer 已接入 hard gate，但 token/compressed-byte 指标尚未导出，provider queue、batch/throughput 等待正式 backend 现场数据。
- [ ] 记录 CPU、RSS、GPU 使用/显存、模型加载和预热时间。已记录 M3 Max Metal 短输入及 2K/4K/8K/16K 的 latency/MPS driver memory，并在并发长输入故障中采到 52.8GiB footprint、64.8GiB peak；仍需在最终 backend 上接常驻指标。
- [ ] 管理审计记录候选排除原因、排序、置信度、策略/profile revision 和阶段延迟。已修复缺失/非法/负 VSR latency 被伪造成 0 的问题，合法 0 保留，并单独记录 gateway-observed selection wall time；0029 已记录全部候选 calibrated/raw score 并保持最终 winner 位于首位，EvalScope join 已校验完整排名和 artifact SHA-256。当前管理员审计还记录 E2E/TTFT/response-header/TPOT 的独立样本数、short/long percentile overflow、durable/truncated 标志，以及 bounded operational decision；不复制 selection fact 数值或 Prompt。runtime key/ledger 已纳入 profile revision 并有隔离回归；精确 profile 与共享 context-capacity evidence 均为 append-only、24h freshness、revision-bound，channel_test 认证阶段已完成。Planner 现对两类证据 fail closed，只有 exact/fresh/eligible 候选才携带非零 profile identity；context 上限收窄为 declared capability 与 4096-token provider-usage 实测下界的较小值。完整 advertised context window 仍未认证。
- [ ] 审计只引用 canonical revision/hash，不复制 Prompt。
- [ ] 验证指标开销不显著改变基线。

退出条件：`route_total - sum(stages)` 接近零，能准确指出当前增长来自哪里。

## 2. 中立 canonical state 与协议 seam

- [ ] 定义最小 typed parts：instructions、message/text、visible reasoning、tool definitions、tool-call batch、tool result、refusal、error、usage。已建立 relaykit 独立 canonical-v1 typed state 和稳定 revision；仍需补齐多模态、refusal/error/usage 的真实协议解析与响应提交。
- [ ] 定义虚拟 thinking/effort 意图和 candidate profile 映射，不透传供应商参数名。已接入虚拟 mode/requested/resolved effort，并保持显式 disabled；仍需完成各已认证 candidate profile 的出站 golden matrix。
- [ ] 定义 provider artifact envelope，按 provider/profile/adapter revision 保存原始位置和 payload。已建立带 provider/protocol/profile/adapter、turn/part 位置、source ID、原始 payload 和 lifecycle 的 envelope，并从 Anthropic signature 块提取；仍需接入 Responses/DeepSeek 响应和持久 branch commit。
- [x] 实现 OpenAI Chat、OpenAI Responses、Anthropic Messages 的入站解析与出站投影；同协议原生转发也强制经过 canonical 出站投影，Responses 省略 `type=message` 的合法输入可正确推断。
- [x] 覆盖 DeepSeek OpenAI-compatible 方言的 `reasoning_content`、thinking 和工具历史规则；未加密 Responses reasoning 不再作为可重放 provider artifact，冻结 Agent 两题均完成四轮工具循环。
- [ ] 验证同 provider 续接、跨 provider 切换、切回旧 provider、并行工具、流式 reasoning/tool 聚合。已验证 DeepSeek Responses 同 provider 四轮续接、并行工具历史和现有流式聚合单测；持久 provider branch、跨 provider 实际切换/切回及多 block 流顺序仍未完成。
- [ ] 客户提供虚拟 response/conversation ID 时严格匹配 branch；只有完整历史时不猜旧 artifact。
- [ ] 支持 Agent 提交 compact 后的 active checkpoint；旧历史不进入当前路由视图。
- [ ] 验证请求、响应、usage 和错误中的模型身份始终为虚拟模型。

可并行：OpenAI adapter、Anthropic adapter、provider-profile golden fixtures。  
退出条件：协议矩阵全绿，跨模型保持语义和工具轨迹，私有 artifact 不伪造、不串 branch。

## 3. selection-only route-plan seam

- [ ] 定义输入：完整/增量 routing view、合格候选、结构化执行状态、实时健康与预算。0031 将 selection-only sideband 升为 `_auto_selection_facts/v2`：仅以 CandidateID 关联最终 eligible set，显式传输 nullable profile/pricing/supplier-cost/observed p95 TPOT，Chat/Responses 协议等价；TPOT 只有在 durable、未截断、short >=20、long >=100、short/long p95 均为正且无 overflow 时才非 null。VSR 在 affinity/fast-response 前严格校验版本、字段、正整数边界、重复及候选全集。0032 已直接复用 new-api 的 tiered expression、固定 ModelPrice 和 ModelRatio + CompletionRatio，为整组候选产生同版本的 micro-USD 基础配置成本；未知/非法/溢出仍为 null，且不混入 group、订阅、折扣或客户 quota 换算。真实供应商账单校准、候选级 cache opportunity 与任务长度相关 latency estimator 尚未接入。
- [ ] 定义输出：候选排序、分数/置信度、排除与解释、policy/encoder revision、阶段耗时。0031 已返回 bounded `operational_decision`，new-api 会校验候选成员、shortlist、finite margin、reason/application/evidence 一致性，并只写管理员审计；selection-only 下 router learning 不得覆盖结果。完整 exclusions、policy/encoder revision 和 stage timing 输出契约仍未完成。
- [x] 在固定 VSR commit 上实现 selection-only 接口，返回最终选择及全部合格候选的语义排序；VSR 不调用生成、不计费、不拥有公开模型身份。
- [x] route-plan typed canonical 模式缺 unit 时必须补齐后再评分；保留非 canonical 的无状态 legacy 模式。稳定单元一次批量补齐全部 miss，损坏/空 schema、空 unit、维度漂移、零范数和非有限值均 fail closed。
- [ ] 普通路由硬超时初始 2s，超长上下文有限 5s；取消无用工作。已完成 Provider/request context 贯通、caller 及时取消、取消后不启动下一 batch、全部 waiter 离开即取消 shared work，以及 Auto/RouterDC 503、超时 504、取消 499、空语义 400 的 fail-closed 映射；decision engine 和 selector 均不再回到全局默认。仍需加入外层硬超时并做真实数据面门禁。
- [ ] 准备上游贡献；上游合并前保持最小 patch。

退出条件：new-api 能给出完整候选集，VSR 只返回可执行排序，现有嵌套数据面不再是长期接口。

## 4. 候选资格、认证与健康

- [ ] 在普通渠道检测入口中自动验证协议、流式、工具/并行工具、effort、上下文/输出、usage/cache、错误/取消和私有续接。Auto 管理员只选择渠道/模型，不维护档案、版本或批准状态；当前已复用真实 gateway transport，建立 bounded probe matrix、协议证据 evaluator、TOCTOU publication fence，并接入 scheduled/manual 共用的 channel_test SystemTask。网关 cancellation/error classification 已独立绑定 transport conformance revision；context 不再 deferred，先以一次共享的非流式 4096-token 探针和原生 provider usage 建立实测下界，再认证各 thinking/effort profile。完整 context 边界与私有续接仍待完成。
- [ ] 接入 EvalScope 最低质量与延迟门槛；不同 effort 是独立受测 profile。
- [x] 请求前按协议、上下文、工具、effort、数据策略和当前状态做硬过滤；profile/context evidence 缺失、过期、revision mismatch 或 ineligible 均在 transport 前排除，零合格候选返回虚拟模型 503。
- [x] 允许能力部分覆盖：候选只参与不超过 `min(declared context, verified context)` 的请求，不做有损适配。当前 verified context 是 4096-token 实测下界，不代表完整 advertised window。
- [ ] 持续探测确定性能力退化，连续违约自动退出 ready pool，复验后恢复。
- [ ] 实时健康、429/5xx、排队和容量只做有边界排除/重排。
- [ ] 数据保留/训练承诺不同的订阅与标准 API profile 分池。
- [ ] 一个合格候选继续服务并内部标记 degraded；零个返回虚拟模型 503。

退出条件：未认证或不履约候选无法进入 RouterDC，候选增删不改变虚拟模型公开契约。

## 5. Stable-unit embedding 与两级缓存

- [x] 用 canonical instructions、message、完整 tool-call batch、tool result、tool observation、tool capability 和 thinking intent 定义稳定语义单元；随机 call ID 与整状态 revision 不进入语义输入。
- [x] cache key 绑定 tenant scope、routing/compression revision、encoder backend/tokenizer、dimension、schema、unit kind 和原始 canonical unit bytes；部署 embedding-cache revision 继续绑定 layer/dtype/pooling。key 不绑定绝对位置或整状态 revision，追加轮次和 current→history 可复用。
- [x] 使用已有 `golang.org/x/sync/singleflight` 合并相同 cold miss；补丁、并发回归和 fixture-only 现场复测均通过，8 路相同 cold key 的 CPU 增量较不同 key 对照低约 82.6%。
- [x] 将本轮 misses 合并为有界 embedding batch；当前每批最多 16 项/256KiB，相同 key 仍跨请求共享，provider 畸形返回、取消和 race 回归已通过。正式容量值必须随目标 TEI 硬件复测。
- [x] 当前 RouterDC 使用有界实例内 L1 和独立 Redis/Valkey L2 namespace；L2 以 encoder revision + dimension + tenant/virtual-model HMAC scope + content digest 隔离，二进制存储 768 维向量并设置 30 天 TTL。跨 VSR 重建的 context ladder 路由 p50/p95 为 6/11ms，冷启动为 8549/126431ms。
- [x] 禁止跨租户复用客户语义内容；stable-unit digest 继续使用现有 tenant HMAC scope，公共候选描述仍由独立启动缓存管理。
- [ ] assistant/tool unit 完成后后台预热；候选描述在 ready 前预计算。
- [x] 只缓存可重建的 exact semantic-unit embedding；不缓存 provider 私有 artifacts 或最终 winner。
- [x] 每轮仍从完整语义视图重新检查候选、计算评分和选模；缓存只跳过重复 embedding。
- [x] 注入 L1/L2 miss、eviction、重启、Valkey 超时和并发 burst。已覆盖 L1/L2 hit/miss、损坏 value 重算、读失败 fail-open、异步写入、tenant scope、进程重启、真实 Redis shutdown、双 VSR 同 key cold burst、owner 在 embedding 中途崩溃后的 5 秒有界恢复，以及 2MiB `allkeys-lfu` 压力下 4857 次 eviction；可重建 embedding 与 `noeviction` Responses 状态已分实例隔离。

退出条件：完整有效语义不丢失，重复编码显著下降，任务质量不低于冻结 holdout。

## 6. 多视图 RouterDC 与结构化状态

- [x] 从同一 canonical state 构造任务、历史轨迹、当前步骤和能力四个视图；相同 initial/current 会省略重复 current，能力视图只投影工具名称与描述，完整 schema 仍留在权威 state 供协议出站使用。
- [x] 将生产语义输入从协议 wrapper/完整 history 收敛为 typed canonical current-task views。RouterDC 按稳定 unit 独立 embedding，再以 context/current 先验做分层 exact-token pooling；评测器新增 `canonical-current-task-v1`，复用生产 `canonical.Parse -> RoutingViews -> CurrentTaskView`。2/8/24/32/96KiB canonical cold routing p50/p95 2.962/3.156s，warm 9/29ms，重启后 L2-warm 11/29ms 且 provider input 为零。长度梯度 5/5 Opus 属同一 billing incident；billing/rename 同尾句配对已正确分流，20-row seed 与 30-row holdout 的 Opus 占比分别由 11→7、18→15。复用冻结 fixed-arm verifier 后，HumanEval 与 MBPP 均为 acceptable-set 20/20，未调用 Claude。
- [ ] 保留工具原文，并提取成功/失败/超时、退出码、测试/编译结果、副作用和剩余预算。已保留 canonical 工具调用/结果及基础状态，完整副作用与预算类型仍待补齐。
- [x] 排除签名、encrypted content、随机 ID、usage、价格和协议包装噪声；opaque artifact 不进入 routing view 或虚拟 prefix identity。
- [x] 用 EvalScope 多候选逐轮结果离线校准视图组合与置信度。stable-unit replay 在 HumanEval/MBPP 各 20 题均命中冻结 acceptable set；识别出 MBPP 标准 3-shot 被压在单一 user message 后，以独立 routing projection 完成三臂消融。active target-only 为 DeepSeek 8/Opus 4.6 12、cold p50/p95 305/522ms；加入一个 completed example 即回到 Opus 4.6 20/20、870/1258ms，完整 3-shot 为 2070/2393ms。三臂 regret 均为 0，权威 canonical 内容未改变。
- [ ] 低置信度时选择预算内经评测最稳定的合格 profile，不写死模型。0031 已在 close-semantic-score shortlist 内实现条件式 Pareto operational tie-break：只有 shortlist 全员都有合格 TPOT 时启用 latency，只有全员成本非空且 pricing version 一致时启用 supplier cost；后续修正保证最终替换者自身必须直接支配语义 winner，不能从包含 tradeoff 候选的整个 Pareto frontier 误选。0032 已让四个默认候选都有版本化、同币种的基础配置成本估算。四候选 `max_tokens=2048` selection-only fixture 探针在 margin 0 下接受 v2 facts 并保持 canonical 语义 winner Opus 4.6，未调用 provider。现有 40 行 calibration 的 sensitivity 在 margin 0.0001/0.00025/0.0005/0.001/0.002 下分别得到 HumanEval 19/18/17/17/17 与 MBPP 20/20/20/20/18；该曲线不具 holdout 权威性且可能非单调，不能据此发布阈值。profile 仍为 `0/0`、durable ledger 默认关闭，基础估算也不是 reconciled supplier invoice，因此 production margin 保持 0；下一步是自动 candidate certification 闭环、冻结 verifier holdout，再用 VSR 本身校准非零 margin并核对真实 attempt cost 偏差。
- [ ] 未指定 effort 时联合选择模型与认证 effort；显式 effort 严格遵守。
- [ ] 检查单模型塌缩、模型切换率、任务阶段分布和关键类别 regret。已完成无付费生成的多类别分布、paired projection、MBPP task-boundary 三臂和冻结 verifier regret gate；0031 no-facts replay 的 HumanEval/MBPP 均为 acceptable 20/20、routing regret 0，分布保持 DeepSeek 8/Opus 4.6 12 与 Opus 4.6 20。MBPP 的塌缩已定位为 demonstration contamination：target-only 恢复 DeepSeek 8/Opus 4.6 12。Sonnet 在 seed 为 0/20 仍需继续观察；supplier cost regret 因缺少物理成本证据保持 unknown。

退出条件：holdout 真实任务结果不退化，并能证明多视图相对当前基线的价值。

## 7. GPU/TEI 性能验证

- [x] 建立 backend-neutral 测量身份和 cold/process-cold-L2-warm/warm/partial-hit/burst/timeout/overload harness；phase run 强制固定 backend/profile/runtime/device、model/tokenizer revision、layer/dtype/pooling/normalization/dimension、input/truncation、batch/queue 边界和 dataset SHA。
- [x] 在 Apple M3 Max 上动态验证 Infinity 0.0.77/Torch MPS：短输入 warm p50/p95 30.7/37.6ms，CPU/MPS 最大逐维误差 2.68e-7；2K/4K/8K/16K 为 0.342/1.028/3.677/18.045s，driver memory 2.76/5.44/11.20/41.21GiB。并发长输入出现 >300s、后续短请求阻塞、52.8GiB footprint/64.8GiB peak 且取消不停止计算，因此该 profile 标记 `validated_rejected`，不得接生产流量。详见 `docs/reports/routerdc-metal-infinity-validation-2026-08-16.md`。
- [x] 用未转换的固定权重验证第二套 Metal runtime：mlx-embeddings 0.1.1/MLX 0.32.0 两输入输出 `[2,768]`、norm≈1、peak 628MB；但 ModernBERT 实现物化两张 `seq×seq` mask，32K memory design 不合格，短向量也需完整 cosine/holdout 验证，故标记 `research_only`，不建立生产 fixture。
- [ ] 部署常驻预热的 Hugging Face TEI，固定模型 revision、layer、dimension、dtype 和 batch 参数。已固定 ARM64 image digest、公开模型文件 hash、22L/768d/float32/mean、无截断和 batch 契约，并提供 `/info`/双输入/32768/32769 验证器；当前 16.8GB ARM64 主机在单请求 32768-token warmup 即 OOM 137，必须换目标硬件后完成动态验收。
- [ ] 同样 stable-unit 工作负载比较当前 Candle 与 TEI CPU/GPU。
- [ ] 分别测 22L/768d 与 16L/768d；降层必须通过相同质量门槛。
- [ ] 测动态 batch、queue 上限、过载、取消、GPU 显存和吞吐。
- [x] GPU backend 未 ready 时不接流量；不自动降级到违反 SLA 的已知慢路径。Metal/Infinity 已按实测失败保持在 ready pool 外，短输入通过不覆盖长上下文和稳定性门槛。
- [ ] 需要时再测 ONNX Runtime/OpenVINO，不一次引入多个 runtime。

退出条件：选择一个经质量验证且满足延迟/容量目标的正式 embedding backend。

## 8. Fallback 与运行时计划

- [x] RouterDC 返回完整合格排序，new-api 严格校验版本、top-1、候选全集、唯一性和分数后，正常只执行第一名；排序响应缺失或越权时 fail closed。
- [x] 仅在客户输出前的连接、429、5xx、输出前超时等安全故障尝试下一名；真实连接失败注入已验证 RouterDC 首选失败后物理 fallback 成功。
- [x] 400、权限/额度、安全拒绝和已输出 stream 不自动重试；请求取消后也不再消耗下一候选。未知副作用工具仍需结合 canonical tool state 做端到端注入验证。
- [ ] 每个 attempt 独立记录物理成本、错误和是否产生输出；客户仍只看到虚拟模型。
- [ ] provider cache affinity 作为可量化切换成本，只在质量接近时影响排序。
- [ ] 注入每种错误验证不会重复工具副作用或重复客户计费。

退出条件：fallback 仍来自本轮智能排序，且所有重试都可安全解释和结算。

## 9. 虚拟 exact-prefix 缓存与计费

- [ ] 固定公开虚拟 tokenizer 及版本，用于上下文、input/output token 和虚拟缓存前缀。
- [ ] 定义租户隔离的 deterministic canonical prefix 与 HMAC key chain。已实现按 instructions、tool definition、turn 分单元的链式 HMAC checkpoint，绑定 tenant、virtual model、contract 和 tokenizer revision，并验证稳定前缀只使差异后的 suffix 失效；仍需接入正式 tokenizer 和 Valkey longest-prefix lookup。
- [ ] 用专用 Valkey namespace/deployment 实现 entitlement、TTL 和原子 quote/commit；billing key 不允许 eviction。
- [ ] 用 SQL billing ledger 保存 policy/tokenizer revision、read/write/miss、prefix evidence、客户金额和 provider usage。
- [ ] provider adapter 独立采集原生 prompt-cache read/write；不声称可跨远程模型迁移 KV。
- [ ] 禁止 Agent answer 和 tool-call response cache。
- [ ] 验证 virtual hit/provider miss 等四种组合，客户价格不随物理选择变化。
- [ ] Valkey 故障时推理 fail-open、计费 fail-safe，标记 degraded，不恢复后补扣。
- [ ] 测冷/热、A→B→A 切模、compaction、工具变化、TTL、重启、容量和跨租户隔离。已完成固定前缀 cold 4/4、warm 4/4、公开 usage 精确 write/read token 和 A→B→A 的 miss/miss/hit 隔离；compaction、TTL、容量、跨租户及完整重启矩阵仍待完成。

退出条件：客户 cache usage 与账单稳定可审计，物理 cache 差异只进入平台成本。

## 10. 离线策略训练与发布验收

- [ ] 只使用公开 benchmark 和专门协议回归；首期不使用普通客户内容训练。
- [ ] 多候选从同一状态执行，采集任务成功、首补丁通过、工具完成、恢复、延迟和成本。
- [ ] 训练/校准只使用非 holdout 数据；生产策略固定且不在线学习。现有 HumanEval/MBPP 40 行已明确降级为 calibration，不能再宣称 holdout。
- [ ] 必须比较每个固定候选、Auto 和 Pareto 边界，而不是只比较当前 winner 一致率。已有四固定臂 verifier 矩阵和 VSR operational breakpoint/sensitivity 重放路径；仍缺独立冻结 verifier holdout，故本项不能关闭。
- [ ] 关键 Agent、协议、billing/security、工具和身份测试不允许新增失败。
- [ ] 新策略的延迟、分布和塌缩验证全部在离线多候选执行中完成，生产不并行两套路由。
- [ ] 改进通过后直接更新当前 RouterDC；失败则继续修正或 Git 回退，不加旧实现开关。
- [ ] 发布记录 commit、镜像/config/policy/profile hash 和完整评测报告。

最终验收目标：

- [ ] 普通 warm 轮次 p50 ≤ 300ms、p95 ≤ 1s。
- [ ] 大工具结果或长上下文 p95 ≤ 2s。
- [x] 完全 embedding 命中 p95 ≤ 100ms。exact-token deterministic fixture 首次/再次 replay routing p95 为 62/61ms，provider call 与 input item counter 均未增长。
- [ ] 第一工程门槛：四轮 warm 累计 p50 < 3s、p95 < 5s。
- [ ] 虚拟模型身份和协议正确率 100%。
- [ ] frozen holdout 任务质量不退化，并相对最佳固定模型形成可证明的质量、延迟或成本优势。

## 明确延期

- [ ] Gemini 协议与 thought signatures。
- [ ] 会话分叉、revision/CAS 和复杂并发续传。
- [ ] 服务端自动 compaction。
- [ ] Agent answer/semantic response cache。
- [ ] 跨远程 provider KV 迁移。
- [ ] 数百候选的 ANN/语义粗排。
- [ ] 生产在线自学习。
