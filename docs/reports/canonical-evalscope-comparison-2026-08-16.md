# Canonical / EvalScope 组合测评报告（2026-08-16）

## 结论

本轮已经把 canonical-v1 从“仅格式转换时使用”推进到 OpenAI Chat、OpenAI Responses 和 Anthropic Messages 的统一出站边界。text/reasoning/tools/refusal 和明确支持的 typed media 可以跨协议投影；media 保留来源、detail 与内容顺序，并复用既有协议 converter。Responses built-ins 只允许同协议精确重放，跨协议没有明确等价映射时 route-ineligible；`PartError` 仍不可移植并在 publication/commit fail closed。Responses 工具续接不再原样重放不可移植的可见 reasoning item，固定 DeepSeek Agent 两个冻结任务均完成四轮、五次工具调用并通过 verifier。RouterDC selection-only 也按配置的目标协议选择路径，Responses 客户入口不再把 Chat payload 错发到 `/v1/responses`。

公开代码题上，三个 Claude 固定臂仍是质量上界；Auto 在 HumanEval 为 18/20、MBPP 为 19/20，均比本次最佳固定臂少一题。虚拟 exact-prefix 缓存的 cold/write、warm/read 和 A→B→A alias 隔离均有网关证据。BFCL 的单轮协议已通过，剩余 multi-turn 失败必须分成 CPU 冷 embedding timeout 与模型/scorer 质量两类，不能合并为协议失败。

后续底座收口已完成 durable canonical conversation：tenant + virtual model scope、immutable response snapshot、conversation-head revision/parent-response CAS、完整历史 prefix 冲突、delta 续接和 actual provider/profile/adapter branch 投影均进入真实 relay 生命周期。成功响应在 snapshot 持久化后才发布 body 或 terminal event；失败/incomplete/cancelled 终态不会创建可续接 snapshot。三种入站协议公开 virtual response ID 和 virtual cache usage 已统一，内部 provider usage 不被覆盖。bundled Compose 已显式接入 AOF Redis；真实 Redis stop/start 和 client 重建后的 canonical 恢复已通过。

## 本轮门禁边界

- refusal 已作为 portable typed part 投影，`PartError` 保持不可移植并在 publication/commit fail closed；direct converter 已加入 media source/type hardening。canonical typed media 已覆盖 Chat/Responses/Claude 可等价路径、revision、resolver context/cancellation 与内容顺序；Responses built-ins 只在 Responses exact replay，跨协议显式 route-ineligible。
- automatic compaction 的本地 deterministic process matrix 已覆盖 durable parent 超窗 pending detection、显式 `/v1/responses/compact` 绕过 pending trigger、portable output 的 revision-CAS checkpoint、opaque output 不提交 canonical head，以及冲突/取消路径。该证据使用 fake upstream 与本地 Redis；真实 provider 行为、供应商 invoice 和质量 generation 不在本轮结论内。
- 本地真实 Redis 已通过多 OS process、进程重启和 tenant isolation，并覆盖 stop/start 与 client rebuild；production Redis Sentinel/Cluster 的节点切换和故障转移仍是 external blocker。
- fake-upstream gateway process matrix 为 18 个场景 × 3 次，并通过对应 race；进程与测试状态清理已纳入门禁。它证明 local deterministic/fake-upstream 生命周期，不证明 production topology 或 real-provider quality。
- EvalScope validate/plan 的 36 项测试通过；`newapi-auto` 评测仍为 `BLOCKED`，机器结果明确为 `generation_invoked=false`。客户端 offline runners、Compose 解析和 build check 已通过；frontend lint/format 的既有全库失败不归因于本轮改动。

以下 HumanEval/MBPP 表格和冻结 fixed-arm join 是既有产物；本轮新增门禁没有调用 provider
generation，不能把离线 verifier、fake-upstream 或 deterministic routing 结果写成真实供应商
质量、invoice reconciliation 或生产收益。

## 固定条件

- EvalScope 1.8.0，固定 seed 42，每个 HumanEval/MBPP 臂 20 题。
- 五臂为 Opus 4.8、Sonnet 5、Opus 4.6、DeepSeek V4 Flash 和 semantic Auto。
- Router 镜像 `new-api-vsr-canonical-eval`，Envoy `new-api-vsr-canonical-envoy-eval`。
- gateway 评测配置为 `http://127.0.0.1:3000`、SQLite 为 `/private/tmp/new-api-auto-eval.db`；本轮 `newapi-auto` validate/plan 仍 BLOCKED，gateway/provider generation 未启动。
- EvalScope 与 BFCL SDK 隐式 retry 均关闭；失败不再由客户端重试掩盖。

## HumanEval

| 臂 | 通过 | 成功率 | 平均耗时 |
| --- | ---: | ---: | ---: |
| Opus 4.8 | 20/20 | 100% | 2.2227s |
| Sonnet 5 | 20/20 | 100% | 2.2159s |
| Opus 4.6 | 20/20 | 100% | 2.2403s |
| DeepSeek V4 Flash | 17/20 | 85% | 5.2622s |
| semantic Auto | 18/20 | 90% | 5.2418s |

原始产物：`/private/tmp/new-api-evalscope-canonical-matrix-20260816`。

## MBPP

| 臂 | 通过 | 成功率 |
| --- | ---: | ---: |
| Opus 4.8 | 20/20 | 100% |
| Sonnet 5 | 20/20 | 100% |
| Opus 4.6 | 20/20 | 100% |
| DeepSeek V4 Flash | 18/20 | 90% |
| semantic Auto | 19/20 | 95% |

Auto 平均耗时为 8.2818s。原始产物：`/private/tmp/new-api-evalscope-canonical-mbpp-20260816` 和 `/private/tmp/new-api-evalscope-canonical-mbpp-auto-20260816`。

## Stable-unit RouterDC 冻结矩阵重放

在完成 typed canonical stable-unit、raw-unit cache key 和 lazy compression
后，本轮没有再次调用任何 Claude 模型，而是复用上述固定候选真实输出的
verifier 分数，把当前 RouterDC 的选择与每题 acceptable candidate set 做
join。这是 current policy 的反事实质量测评，不是重新生成答案。

| 数据集 | 接受 | acceptable-set 命中 | 候选分布 | routing p50/p95 |
| --- | ---: | ---: | --- | ---: |
| HumanEval 20 | 20/20 | 20/20 | DeepSeek 8，Opus 4.6 12 | 366/479ms cold |
| MBPP 20 | 20/20 | 20/20 | Opus 4.6 20 | 2069/2369ms cold |
| MBPP 20 replay | 20/20 | 20/20 | Opus 4.6 20 | 1/1ms warm |

因此这两个冻结样本上的 routing regret 都是 0。HumanEval 已在便宜候选与
高质量候选间产生分流；MBPP 虽然质量无损，却 20/20 全选 Opus 4.6，尚未
达到价格平衡目标。Sonnet 在 20-row 多类别 seed 中为 0/20，也继续作为
候选分布风险记录。

当前不能给出可信 supplier-cost regret：生产候选已经携带认证后的 profile
identity/revision，基础配置成本也复用 new-api 定价定义，但它仍不是 reconciled
supplier invoice。RouterDC 只在版本化、同币种、同估算基准的 candidate selection
facts 完整时参与 Pareto 选择；unknown cost 保持 unknown，不按零成本参与排序。

0029 已把完整候选 calibrated score 与 raw cosine 写入结构化 decision log，
并由 EvalScope join 保留排名及 suite/manifest/routes/review SHA-256。冻结复跑的
HumanEval raw top-two margin p50/p95 为 0.000262/0.000649；MBPP full 3-shot 为
0.001214/0.001443。这些数据只用于后续校准，尚未定义 cost tie-break threshold。
冻结 manifest 声明的 suite hash 为 `95e4d703...`，当前 suite 为
`1499b6f7...`；报告已显式记录 `matches_manifest=false`。本次 join 所用 candidate
ID 映射未变化，但旧 suite snapshot 未随冻结产物保存，仍是 provenance 缺口。

0030 已把上述 candidate selection facts 落成 selection-only typed sideband：
CandidateID 是唯一 join key，profile ID/revision、pricing version 和 request-level
supplier cost 均为显式 nullable。VSR 在 continuation affinity 和 fast response 之前
校验版本、字段、数值边界、重复 ID 及与最终 eligible set 的精确一致性；facts 不进入
canonical routing view、embedding 或 cache identity。Responses 翻译也会保留 canonical
view 与 facts。当前生产没有可信 supplier estimator，因此所有成本事实为 null、RouterDC
仍保持纯语义选择，不启用价格 tie-break。

0030 镜像真实数据面验证中，匹配的 Chat/Responses facts 均返回 200，不完整候选集
返回 503。复用冻结输出重跑质量 join 后，HumanEval 仍为 20/20、regret 0、
DeepSeek 8/Opus 4.6 12；MBPP 仍为 20/20、regret 0、Opus 4.6 20。没有调用
Claude 或其他生成模型。机器产物为 `/private/tmp/routerdc-0030-humaneval-quality.json`
和 `/private/tmp/routerdc-0030-mbpp-quality.json`。

0031 将 facts 协议升为 v2，并增加 qualified nullable
`observed_p95_tpot_micros`。new-api 只有在 durable、未截断、short TPOT 至少
20、long TPOT 至少 100、short/long p95 均为正且没有 overflow 时才发送数值；
VSR 明确拒绝零值。RouterDC 只在配置 margin 内构造 shortlist，仅当 shortlist
所有候选的某一维都完整时才启用该维，supplier cost 还要求 pricing version
一致；语义 winner 只有被显式 Pareto 支配时才改变。selection-only router
learning 不允许覆盖该结果，返回的 bounded operational decision 经 new-api
校验后只进入管理员审计。生产 margin 仍为 0。

profile revision 已进入 local/durable runtime identity 并通过隔离单测。正常 Auto
candidate builder 现在批量解析当前 thinking/effort 的精确 profile certification 与共享
context-capacity evidence；缺失、过期、revision mismatch、损坏或 ineligible 均 fail
closed，只有两类证据同时 exact/fresh/eligible 时才输出非零 profile identity。durable
ledger 仍默认关闭，production margin 仍为 0，因此不能声称 latency/cost tie-break 已在
生产生效。

0032 直接复用 new-api 现有 tiered expression、固定 `ModelPrice` 和
`ModelRatio + CompletionRatio`，为正常 Auto 候选填充同一 quote-set version 下的
micro-USD 基础配置成本。请求条件表达式复用原始 body/header；缺失、非法、非有限、
负数和超上限价格继续保持 null，真实零价则保留为 0。版本同时绑定整组价格定义、
币种单位、full-input/cache-miss 假设、8192 输出回退、ceil 和上限。客户 group、
订阅、折扣、quota 换算和 free-model policy 不进入该估算，因此它不是最终供应商
对账成本。生产 margin 仍为 0，尚需 holdout 校准后才能启用非零成本权衡。

本轮未调用 provider generation，只用 0031 routes 重放冻结 EvalScope fixed-arm
verifier。HumanEval 仍为 20/20、regret 0、DeepSeek 8/Opus 4.6 12；MBPP 仍为
20/20、regret 0、Opus 4.6 20。新报告位于
`/private/tmp/routerdc-0032-humaneval-quality.json` 和
`/private/tmp/routerdc-0032-mbpp-quality.json`，SHA-256 分别为
`716737353a7690b058b6f4a7678a12365c4dc04df3e41bf3659de6170f211cac` 与
`aa726877809653c616c06d9cbbc72f0050da5ca988877e1e12777c22657e6852`，与 0031
对应报告一致；既有 suite provenance mismatch 未改变。

四个默认候选现已全部具备基础价格定义：Opus 4.8/4.6 为 $5/M 输入、$25/M
输出，Sonnet 5 为 $2/M、$10/M，DeepSeek V4 Flash 为 $0.14/M cache-miss
输入、$0.28/M 输出。扩展后的 semantic-router evaluator 在携带 selection facts
时会使用真实 selection-only 内部控制头，并校验响应 attestation、winner 与完整候选
排名。一次 `max_tokens=2048` 四候选协议探针被 VSR 接受，margin 0 下保持 canonical
语义 winner Opus 4.6，未调用任何 provider generation；探针 dataset SHA 为
`940a526e671f7e36635e44fd1e8eb70729db669466e38cf61bf8a187fa31df`。

同时修复了 operational selector 的直接支配语义：最终替换候选自身必须在所有启用
维度上直接支配 semantic winner，不能从包含 tradeoff 候选的整个 Pareto frontier
另选。当前修正版 0031 patch SHA 为
`c3ca5be7fe8d3580acbb8a9f724c52dbdcccbdc6d49ad1940720dcd0e84570c0`，
在固定 VSR commit `dcfe31d59a3211c3eae09737c779de09d7af921d` 上顺序应用 0001-0031
后，`go test ./pkg/selection` 通过。该 hash 只描述当前源码，不能倒填到旧 fixture image；
远程 Docker 构建因 GitHub partial-file/early-EOF 网络故障未完成。

已有 HumanEval/MBPP 40 行已参与视图和 margin 分析，只能作为 calibration。
margin 0.0001/0.00025/0.0005/0.001/0.002 的重放结果分别为 HumanEval
19/18/17/17/17 和 MBPP 20/20/20/20/18。首个便宜且无损的 HumanEval switch
gap 约 `5.7426e-6`，首个有损 switch 已在约 `4.775e-5` 出现，所以不能把 raw
p50 `0.000262` 直接用作阈值。现有 routing-only holdout30 没有四臂 verifier
结果，不是质量 holdout；production margin 继续保持 0，直到冻结新的 immutable
verifier holdout 并用 VSR 自身扫 exact breakpoint。

再次复用未改变的 0031 routes 与冻结 fixed-arm verifier matrix 做离线 quality join，
HumanEval 仍为 20/20、DeepSeek 8 / Opus 4.6 12，MBPP 仍为 20/20、Opus 4.6
20，二者 routing regret 均为 0。新产物
`/private/tmp/routerdc-post-direct-dominator-humaneval-quality.json` 与
`/private/tmp/routerdc-post-direct-dominator-mbpp-quality.json` 的 SHA-256 仍分别为
`716737353a7690b058b6f4a7678a12365c4dc04df3e41bf3659de6170f211cac` 和
`aa726877809653c616c06d9cbbc72f0050da5ca988877e1e12777c22657e6852`；没有调用
任何 provider generation。

0031 fixture image
`sha256:b84a09b8fbe8139050591a00404df95d22b7b14d5a76361313f845e458988497`
再次只重放选择并复用冻结输出，没有调用任何 provider generation。40 行均带
fixture attestation、accepted 且只返回一个 completion token。HumanEval 为
20/20 acceptable、regret 0、DeepSeek 8/Opus 4.6 12，routing p50/p95
373/504ms；MBPP 为 20/20、regret 0、Opus 4.6 20，routing p50/p95
2113/2516ms。机器产物为 `/private/tmp/routerdc-0031-humaneval-quality.json`
和 `/private/tmp/routerdc-0031-mbpp-quality.json`。suite SHA 不匹配的既有
provenance 限制仍然存在，不能用本轮结果补写缺失的原始 suite snapshot。

最终镜像上的严格数据面探针覆盖 Chat Completions 与 Responses：null、合格正值
和 nullable 不完整 TPOT facts 均返回 200，空 operational dimension 稳定输出
JSON `[]`；显式零 TPOT、缺 required candidate field、缺 eligible candidate 均
返回 503。fixture-only 临时 margin 0.01 配合完整 synthetic TPOT 事实，真实触发
DeepSeek V4 Flash 到 Opus 4.8 的 `semantic_winner_dominated` 切换；随后已删除
临时字段、重启 stack，并复验 margin 0 下恢复语义 winner。仓库配置没有残留
margin override，全部流量只到本地 deterministic fixture。0031 patch SHA-256 为
`1e97406b1b9e5e3b318998b3c7e8f1b3729f80da51b3bf233273be26cb6c0c61`。

进一步检查发现 MBPP 的三个已完成示例和当前题被 EvalScope 放在同一个 user
message。保持 canonical 原文不变、只替换 routing projection 的三臂无生成消融为：

| 路由视图 | 平均 routing/query bytes | 分布 | cold p50/p95 | warm p50/p95 |
| --- | ---: | --- | ---: | ---: |
| 当前目标 | 356.95/450.55 | DeepSeek 8，Opus 4.6 12 | 305/522ms | 0/3ms |
| 最近 completed example + 当前目标 | 931.95/1039.55 | Opus 4.6 20 | 870/1258ms | 0/1ms |
| 完整 3-shot | 1854.95/1999.55 | Opus 4.6 20 | 2070/2393ms | 1/2ms |

三臂 acceptable-set 均为 20/20、routing regret 均为 0。仅一个无关示例就会
恢复单模型塌缩并提高 raw margin，因此 completed demonstration 不能当作当前任务
证据；默认路由应只使用 active target，再按同一任务归属加入 typed tool/test
observation。完整 demonstrations 仍保留在权威 canonical 请求中供上游生成。

机器产物：

- `/private/tmp/routerdc-stable-units-evalscope-humaneval-routes.jsonl`
- `/private/tmp/routerdc-stable-units-evalscope-mbpp-routes.jsonl`
- `/private/tmp/routerdc-stable-units-evalscope-mbpp-routes-warm.jsonl`
- `/private/tmp/routerdc-raw-ranking-humaneval-quality.json`
- `/private/tmp/routerdc-raw-ranking-mbpp-quality-cold.json`
- `/private/tmp/routerdc-mbpp-routing-view-ablation-0029/`

## 虚拟缓存

| 场景 | 通过 | 平均耗时 | TTFT |
| --- | ---: | ---: | ---: |
| cold | 4/4 | 5.966s | 4892.9ms |
| warm | 4/4 | 5.134s | 4561.2ms |

EvalScope 1.8.0 自身不持久化 cached-token 明细，但网关公开 usage 和内部 quote/commit 证据一致：首次请求产生 write tokens，完全相同的第二次请求产生等量 cached tokens。A→B→A 顺序为 A miss、B miss、A hit，未发现 alias 间污染。

原始产物：`/private/tmp/new-api-evalscope-cache-fixed-cold-20260816` 和 `/private/tmp/new-api-evalscope-cache-fixed-warm-20260816`。

## BFCL v4

Gate4 的 7 个 single-turn case 为 7/7；当时 4 个 multi-turn case 为 0/4。修复工具 continuation affinity 后，Gate5/Gate6 的 multi-turn 都稳定为 1/4：

- `multi_turn_base` 通过。
- `multi_turn_long_context` 和 `multi_turn_miss_func` 在新的用户轮触发 60s RouterDC timeout。工具 continuation 本身已稳定绕过重复语义选模；失败来自本机 CPU embedding 的未完成冷 tail batch。
- `multi_turn_miss_param` 没有网关错误，是模型输出未通过 BFCL scorer 的质量失败。
- warm exact replay 没有修复被取消且从未写入 L2 的冷 tail work，因而不能把 Gate6 解释为缓存回归。

Gate5 完成请求的 mean/p50/p90/p99/max 为 8.403s / 2.731s / 20.971s / 57.418s / 58.127s；Gate6 为 8.661s / 2.674s / 25.955s / 56.562s / 57.220s。

原始产物：`/private/tmp/new-api-evalscope-canonical-bfcl-gate4-20260816`、`gate5` 和 `gate6-warm`。

## Agent 工具循环

冻结 manifest：`/private/tmp/new-api-agent-quality-canonical-smoke-manifest.json`。

| 臂 | 结果 | 说明 |
| --- | ---: | --- |
| fixed DeepSeek V4 Flash | 2/2 | 两题均 4 turns、5 tool calls；耗时 6.469s 和 6.953s；无 visible model mismatch |
| semantic Auto | 0/2 blocked | 首题经 RouterDC 选择后，Claude 订阅上游返回 401 `额度不足`；harness 隔离该臂，第二题未执行 |

成功产物为 `/private/tmp/agent-quality-canonical-smoke-rerun3-20260816.jsonl`。该结果证明 Responses omitted-message-type、同协议 canonical 出站投影、reasoning/tool history 和 affinity continuation 已打通；它不能证明 semantic Auto 的 Agent 质量，因为上游额度在执行前阻塞。

## 本轮修正

- Responses 输入 item 在省略 `type` 且存在 `role` 时按合法 message 解析。
- Router selection-only 按 `auto.router.target_protocol` 使用 Chat 或 Responses 路径和 envelope。
- canonical 投影覆盖同协议 native adaptor，不再只覆盖跨格式 converter。
- 只有含 `encrypted_content` 的 Responses reasoning 才进入可重放 provider artifact；普通可见 reasoning 保留为 canonical 语义，但不把 SDK 输出对象原样发给另一物理实现。
- 有有效 affinity 的工具续接保持 deterministic plan，避免在增长中的工具 transcript 上重新跑 RouterDC。
- routing capability view 的工具只含 name/description，完整 parameters 仍留在 canonical state 供物理协议投影。
- BFCL 隐式 OpenAI SDK retry 已在安全 launcher 中关闭。

## 验证

- `go test ./...`：97 个包、1876 项通过；`go test -race ./...` 同样 1876/1876 通过。
- `python3 -m unittest discover -s eval/evalscope -p 'test_*.py'`：36/36 通过。
- `cd relaykit && GOWORK=off go test ./...` 与 `go build ./...`：通过。
- `go test ./eval/client-e2e/...`：37/37 通过；三个协议的等价 continuation fixture 有确定性覆盖，三个客户端 runner shell syntax 通过且必须显式指定 `NEW_API_PUBLIC_MODEL`。
- `web/` 下 `bun run build`：通过。
- candidate certification focused/race：16/16 通过；普通失败继续无关 probe、cache prime 仅阻断对应 read、父取消零发布、candidate/execution/capability revision 变化拒绝发布，且启用 supplier-attempt ledger 时 channel-test probe 仍不写 attempt。
- context capacity 认证：共享 identity/revision、append/replay/latest、损坏证据拒绝、singleflight、planner fail-closed、非流式原生 OpenAI usage、estimated/local usage 拒绝及 Anthropic base/cache-read/cache-creation 求和均通过；SQLite integration 通过，MySQL/PostgreSQL 在无 DSN 环境跳过。
- `go test -race ./controller ./service ./model -run 'AutoCandidate|PlanAutoChannel|DeterministicPlanner'`：143 项通过。
- 使用冻结 routes、manifest 和 fixed-arm reviews 离线重算，未调用 provider：HumanEval 20/20（DeepSeek 8 / Opus 4.6 12）、MBPP 20/20（Opus 4.6 20），routing regret 均为 0；报告 SHA-256 仍为 `716737353a7690b058b6f4a7678a12365c4dc04df3e41bf3659de6170f211cac` 和 `aa726877809653c616c06d9cbbc72f0050da5ca988877e1e12777c22657e6852`。
- 0031 clean post-0030 apply-check、VSR Docker focused tests、Chat/Responses strict probes：通过。
- logger 全局计数/初始化和 task polling 测试时序竞争已修复；全仓 race 首轮额外发现的 Gin `SetMode` 测试全局竞争也已移除，最终 `go test -race ./...` 全绿。
- canonical/virtual-cache/Auto-route focused race：173/173 通过；真实 Redis AOF stop/start、不可用时 fail closed、重建 client 后按 response/conversation ID 恢复通过，并加入 CI integration contract。production/dev Compose 配置解析通过。

## 尚未完成

- [x] Auto resumed durable parent 超窗会在 route/transport 前返回 deterministic pending compaction action；显式 `/v1/responses/compact` 不触发该 pending 分支并可进入 deterministic plan。portable output 才推进 revision-CAS durable head，opaque provider compaction 透明返回但不伪造 canonical checkpoint。
- [x] 完成 typed media、Responses built-ins、refusal/error 边界与 multi-block stream ordering：可等价 media 复用 direct converter，Responses built-ins exact replay；无等价媒体/内建工具跨协议 fail closed，`PartError` 不提交。
- 生产可用的长上下文 embedding backend；本机 CPU cold path 仍可超过 60s。
- Router latency 审计已区分缺失值与合法 0，并增加 gateway-observed selection wall time；focused controller/service 与 race 测试通过。完整线上分布仍需在正式 embedding backend 上重采。
- semantic Auto Agent 臂需在 Claude 上游额度恢复后，用同一 manifest 原样重跑，不能以固定 DeepSeek 结果代替。
- 完整 advertised context window 尚无真实 provider 证据；自动探针现按 4096→8192→16384→32768 阶梯发布保守 `lower_bound`，只有覆盖 advertised claim 才能发布 `claimed_window`，不能把 32k 下界外推为 128k/256k 认证。
- `newapi-auto` verifier suite 和独立 holdout identity 已生成，但仍为 `reserved_blocked`：精确 dataset revision/sample IDs、新 reviews/routes、fresh profile certification 和 claimed-window capacity evidence 尚未冻结。当前评测库也没有 `newapi-auto` channel，`generation_invoked=false`，专用评测凭据未注入，因此尚未调用 provider generation。
- 本地真实 Redis 的多 OS process、进程重启和 tenant isolation 已通过；本地单容器 AOF 与 fake-upstream 证据不能替代目标生产 Redis Sentinel/Cluster 的节点故障转移、多实例并发验收。
