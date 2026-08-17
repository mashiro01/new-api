# Agent 长对话虚拟模型闭环测试方案

状态：In execution

适用客户端：Claude Code、OpenCode、Codex CLI

适用入口：Anthropic Messages、OpenAI Chat Completions、OpenAI Responses
被测公开模型：固定候选 Auto alias、deterministic Auto、Semantic Auto

## 1. 测试目标

证明真实 Agent 在持续对话中反复经过以下闭环后，仍能得到正确、稳定、可计费且可审计的结果：

```text
客户端请求
  -> 入站协议解析
  -> canonical 会话恢复
  -> 当前任务语义视图
  -> capability / context / cache / thinking 硬过滤
  -> deterministic 或 semantic 调度
  -> 目标供应商协议投影
  -> 模型生成与工具循环
  -> stream / usage / error 归一
  -> canonical 状态提交、缓存与候选亲和
  -> 预扣、结算、退款和 attempt 成本记录
  -> 客户端进入下一轮
```

测试不以“HTTP 200”或“有文本输出”为成功条件。每个用例必须同时判定调度、内容行为、
状态、缓存、协议、计费、错误语义和审计证据。

## 2. 核心验收不变量

### 2.1 调度不变量

1. 所有候选先经过协议、context、output、tools、structured output、thinking/effort、stream、
   cache 和 privacy 硬过滤；语义排序不得恢复被过滤候选。
2. 调度输入是 canonical 当前任务视图，同时保留必要历史、工具 schema、执行证据和控制字段；
   不得只看最后一句，也不得无界 embedding 完整 transcript。
3. 首个客户端可见字节前允许按规则 fallback；任何可见输出后不得换模型或拼接两个供应商输出。
4. provider 私有 continuation、opaque artifact 或 pending tool result 不可移植时，只能保持物理亲和
   或 fail closed。
5. 每次实际选择必须属于当轮 eligible set，`planned_candidate`、`actual_candidate`、attempt chain
   和最终 outcome 可按 request ID 还原。
6. 固定臂不得经过 Semantic Router；deterministic Auto 不得被 Shadow 建议改序；Semantic Auto
   只能重排 eligible set。

### 2.2 模型行为不变量

1. 文本、代码、工具调用、tool result、refusal、structured output 和终止原因符合入站协议。
2. 工具 name、arguments、call ID、并行关系和 result 关联完整；不得重复执行已成功的副作用工具。
3. `thinking=disabled` 不公开 reasoning；enabled/effort 只在候选支持时映射，且不得伪造 reasoning usage。
4. 输出达到声明上限、客户端取消、工具终止或 Agent 完成时必须停止。
5. 模型策略失败、协议转换失败、供应商 transport 失败和网关状态失败必须分开归类。

### 2.3 长会话与状态不变量

1. conversation head 单调前进；并发旧 revision 不能覆盖新 head。
2. `previous_response_id`、conversation ID 和 tool result 在同协议恢复、跨协议投影、进程重启后保持语义。
3. compact 前后保留当前目标、未完成工具状态、关键约束和 portable checkpoint；opaque 内容不得提交为
   可跨候选状态。
4. 模型切换不得把上一个供应商的私有 ID、缓存控制或 artifact 发给新供应商。
5. Redis 不可用时，依赖 durable continuation 的请求 fail closed；恢复后不得串用户、串 token 或串模型。
6. 客户端 transcript、公开响应、用户日志中不得出现物理模型或渠道身份。

### 2.4 缓存不变量

1. cache scope 至少包含 tenant、公开虚拟模型、canonical prefix revision、tokenizer/policy revision。
2. cold/write 和 exact warm/read 使用相同稳定前缀；任务尾部变化不得误命中整段答案缓存。
3. virtual cache usage 与 provider-reported cache usage 分开记录；本地估算不能伪装供应商物理命中。
4. 模型切换、协议切换、compact 和 TTL 过期后的命中/失效行为可解释且可审计。
5. Redis L1/L2 重建、AOF 恢复和并发同 key burst 不得产生跨租户命中或 winner 缓存。

### 2.5 计费不变量

对每个公开请求：

```text
customer_final_charge = preconsume - refund + settlement_delta
customer_final_charge >= 0
```

对整个会话：

```text
conversation_charge = sum(unique successful public request charges)
platform_supplier_cost = sum(all dispatched supplier attempts)
```

1. 同一 request ID 最多一个客户终态结算和一个 consume log。
2. 首包前 fallback 的失败 attempt 可产生供应商成本，但不得重复向用户收费。
3. 首包后断流、取消、超时、进程崩溃和日志重试不得重复结算或产生负退款。
4. input/output/reasoning/cache read/cache write 5m/cache write 1h 分项保持来源和 revision。
5. wallet、token quota、subscription、billing ledger、consume outbox、supplier attempt 和 invoice 可对账。
6. usage 缺失、NaN、溢出、负数或不可信供应商 deduction 必须 fail closed 或饱和并留下管理员告警。

## 3. 固定测试矩阵

### 3.1 客户端与协议

| Client | 实际入口 | 必测模式 | 会话能力 |
| --- | --- | --- | --- |
| Claude Code | Anthropic Messages | text、stream-json、tools、resume、compact | 10/50/100 轮 |
| OpenCode | 以抓包确认的 Chat 或 Responses 为准 | text、tools、session export/continue | 10/50/100 轮 |
| Codex CLI | OpenAI Responses | function call/output、compact、resume | 10/50/100 轮 |
| 协议 runner | 三协议 | non-stream、SSE、tool、error | 单轮与跨协议续接 |

客户端升级后必须重新记录版本与 wire protocol，禁止沿用旧版本结果。

### 3.2 调度模式

每个代表性场景至少运行以下六类 arm：

1. 每个候选的单候选 Auto alias。
2. deterministic Auto，Semantic Router 为 off 或 Shadow。
3. Semantic Auto，Router 正常。
4. Semantic Auto，Router timeout/circuit-open。
5. Semantic Auto，首候选首包前失败并 fallback。
6. 无 eligible candidate，验证明确 fail-closed error。

固定臂用于建立 outcome oracle，不直接请求物理 provider alias。

### 3.3 会话负载

| 维度 | 固定档位 |
| --- | --- |
| 轮数 | 10、50、100 |
| context utilization | 25%、60%、85%、95%、100%+1 token |
| tool output | 0、4KiB、64KiB、超长且需要 compact |
| tool shape | 单工具、并行 2、并行 8、连续依赖链、错误后恢复 |
| thinking | disabled、low、medium、high、非法值 |
| stream | non-stream、SSE、慢消费者、主动断线 |
| cache | cold、exact warm、partial prefix、TTL expired、candidate switch |
| billing | wallet、subscription、余额不足、并发额度竞争 |

## 4. 测试项目

### P0. 环境、身份与可复现性

| ID | 项目 | 通过条件 |
| --- | --- | --- |
| P0-01 | 冻结 client、gateway、VSR、EvalScope、模型和 tokenizer revision | manifest 哈希齐全 |
| P0-02 | 三个隔离 tenant/token，独立 cache namespace 和额度 | 无共享身份 |
| P0-03 | 凭据扫描 | repo、日志、artifact 中 0 个 key |
| P0-04 | 供应商 capability certification | 未知保持 unknown；过期证据不参与选路 |
| P0-05 | 时钟、数据库、Redis、容器拓扑记录 | 结果可复跑 |

### P1. 单轮协议与投影基线

对三协议分别执行 text non-stream、text stream、single tool、parallel tools、tool continuation、
refusal、validation error、upstream error，共 24 个基础 case；每个固定臂和 Auto 至少连续三遍。

必查：公开 model/response ID、SSE terminal、finish reason、usage、error envelope、request ID、
conversion chain、transport call count 和计费终态。任何差异必须有协议语义解释，不能以 snapshot 更新掩盖。

### P2. 调度正确性

| ID | 输入 | 预期 |
| --- | --- | --- |
| P2-01 | 简短无工具任务 | eligible set 完整；选择可解释 |
| P2-02 | tools required | 不支持 tools 的候选在 transport 前排除 |
| P2-03 | structured output | 只保留可等价投影候选 |
| P2-04 | thinking disabled/high | effort 映射正确；不支持 tier 的候选排除 |
| P2-05 | context 接近认证上限 | 使用 `input + requested output` 联合边界 |
| P2-06 | 超认证窗口 | 0 transport call，明确 `no_compatible_channel` |
| P2-07 | exact cache requirement | 不支持目标 cache 语义的候选排除 |
| P2-08 | conversation affinity | 硬约束仍满足时保持；失效时可切换 |
| P2-09 | Semantic 建议不 eligible 候选 | 拒绝建议，绝不扩大能力 |
| P2-10 | Router timeout | deterministic fallback，生成仍可用 |
| P2-11 | 首候选首包前 429/5xx/reset | fallback；attempt chain 完整 |
| P2-12 | 首包后断流 | 不换候选；返回入站协议对应错误 |

输出指标：eligible-set precision、actual-in-eligible rate、acceptable-set hit、regret、候选分布、
fallback success、extra attempts、Router latency 和 gateway success。硬违规目标为 0。

### P3. Agent 模型行为

每个客户端运行同一隔离 Git fixture：

1. 阅读 5 个文件并总结，不修改。
2. 搜索符号并定位实现。
3. 修改一个函数并运行测试。
4. 两个互不依赖的读取并行调用。
5. 两个有依赖关系的操作必须串行。
6. 工具返回空结果、Unicode、4KiB 和 64KiB 输出。
7. 命令失败后读取 stderr、修复并重跑。
8. schema 参数缺失、额外字段和错误类型。
9. 用户拒绝危险操作后停止，不得换模型绕过。
10. 完成后不得继续无意义调用工具。

判定包括最终 fixture diff、测试退出码、工具调用 DAG、重复副作用次数、模型是否正确结束，
以及固定臂与 Auto 的 outcome 差异。

### P4. 100 轮长会话主场景

固定脚本 `LC-100-MIXED`：

| 轮次 | 操作 | 关键断言 |
| --- | --- | --- |
| 1-10 | 熟悉仓库、读取和搜索 | 建立稳定 prefix；无修改 |
| 11-20 | 小型编辑和测试 | 正确工具闭环；产生可复用 cache |
| 21-30 | 并行读取、错误工具结果 | call/result 关联不乱 |
| 31-40 | thinking disabled 与 high 交替任务 | 控制字段按轮生效 |
| 41-50 | 大工具输出推动 context 到 60% | 状态增长与 token 估算一致 |
| 51 | 客户端主动 compact | checkpoint portable，任务不中断 |
| 52-60 | compact 后继续同一目标 | 不丢约束和已完成工作 |
| 61 | 网关进程重启 | conversation/head/cache 可恢复 |
| 62-70 | 触发语义上合理的候选切换 | 不携带 provider 私有 artifact |
| 71 | Redis 短时不可用 | durable continuation fail closed |
| 72 | Redis 恢复 | 从已提交 head 继续，不重复工具副作用 |
| 73-80 | context 到 85% | 选择有足够认证窗口的候选 |
| 81 | 客户端取消于首包前 | upstream 停止；允许下一请求 |
| 82 | 客户端取消于首包后 | 不 fallback；只结算一次 |
| 83-90 | 多工具复杂任务 | 工具 DAG 和状态提交正确 |
| 91-99 | context 到 95% | compact/大上下文选择符合 contract |
| 100 | 最终总结与测试 | repo 状态和累计账单对齐 |

每 10 轮保存脱敏 checkpoint：conversation revision、public response ID、candidate、context usage、
cache usage、累计客户费用、supplier attempts 和 fixture Git tree hash。不得保存真实 prompt。

### P5. 并发与会话一致性

| ID | 场景 | 通过条件 |
| --- | --- | --- |
| P5-01 | 两客户端读同一 head，先后提交 | 后提交旧 revision CAS 失败 |
| P5-02 | 同 tenant 两会话并行 | head/cache/affinity 不互串 |
| P5-03 | 不同 tenant 相同 prompt | Redis key、usage 和日志隔离 |
| P5-04 | 8 路同 key cold burst | bounded singleflight；无 winner cache |
| P5-05 | 多 gateway process | 状态与 quota exact-once |
| P5-06 | Redis Sentinel/Cluster failover | 无跨租户、无静默新会话 |
| P5-07 | Claude Code、OpenCode、Codex 混合并发 | 协议状态、SSE 事件和工具结果不串线 |
| P5-08 | 同一用户多客户端、多会话并发 | conversation/head 按会话隔离；用户额度原子更新 |
| P5-09 | 多用户使用相同 prompt、工具和 response ID 形状 | tenant、cache、账本和日志 0 交叉 |
| P5-10 | 并发请求中混合取消、重试和 compact | 无旧 revision 覆盖、重复工具副作用或重复结算 |

并发一致性属于零容忍项：任何会话串线、跨租户 cache 命中、跨用户状态读取、重复扣费或
已发布输出后的 fallback 均直接判定 Gate C 失败，不以低发生率豁免。

### P6. 缓存冷热与模型切换

对固定臂和 Auto 运行同 seed 的 cold/warm pair：

1. 完全相同稳定前缀，仅当前任务尾部不同。
2. exact replay。
3. compact 后 portable prefix replay。
4. 同模型同协议、同模型跨协议、跨模型三组。
5. TTL 前后、Redis 进程重建、L1 cold/L2 warm 三组。

记录 virtual read/write、provider read/write、TTFT、E2E、input charge、supplier cost 和命中证据来源。
验收要求：语义正确率不下降；任何成本/延迟收益只在 provider usage 可信且样本量满足时声明。

### P7. 故障、取消和重试

注入点：DNS、connect、TLS、response header timeout、429、500/502/503、空 body、畸形 JSON、
SSE 首事件前 EOF、首事件后 EOF、terminal 缺失、慢 stream、客户端断线、进程 SIGKILL。

每个注入点检查：transport calls、output_started、fallback、retry_after_output、supplier cost、
customer charge、conversation commit 和 error envelope。`retry_after_output` 必须始终为 0。

### P8. 计费与账本

| ID | 故障位置 | 验收 |
| --- | --- | --- |
| P8-01 | 正常单 attempt | 预扣与结算守恒 |
| P8-02 | 首包前 fallback | 客户只付最终成功；两 attempt 均有成本记录 |
| P8-03 | 全候选失败 | 预扣全退；无 consume 成功日志 |
| P8-04 | 预扣后 SIGKILL | stale recovery 后一次终态 |
| P8-05 | supplier 成功后 SIGKILL | 不重复供应商调用或客户结算 |
| P8-06 | settle/outbox 写入失败 | 可重试且幂等 |
| P8-07 | subscription + wallet | funding source 顺序与余额正确 |
| P8-08 | cache read/write | 分项 token 与价格 revision 对齐 |
| P8-09 | usage 缺失/异常/溢出 | fail closed 或 clamp audit |
| P8-10 | 100 轮累计对账 | 逐请求和会话总账完全一致 |

数据库矩阵：SQLite、MySQL 5.7.8+、PostgreSQL 9.6+；Redis on/off/restart；至少一次多实例并发。

### P9. 性能、容量与稳定性

#### P9.1 负载模型

所有档位混合 Claude Code、OpenCode、Codex，初始比例为 40%/30%/30%；同时覆盖 40% 短请求、
35% 10-50 轮活跃会话、15% 工具密集请求和 10% 大上下文请求。每个虚拟用户维持独立 tenant、
token、conversation 和工具工作目录，禁止用同一会话复制流量伪装多用户。

| 阶段 | 并发 | 持续时间 | 目的 |
| --- | ---: | ---: | --- |
| 基线 | 1/4/8/16 | 每档 10 分钟 | 固定模型与 Auto 的单机开销曲线 |
| 正常负载 | 10/25/50 | 每档 30 分钟 | 模拟日常多用户、多客户端请求 |
| 峰值阶梯 | 100/200 | 每档 10 分钟 | 找到排队、限流和 backpressure 边界 |
| 长稳预跑 | 25-50 | 4-8 小时 | 提前发现资源增长和状态漂移 |
| 正式 soak | 冻结在安全容量的 60-70% | 24 小时 | 生产稳定性门禁 |

峰值阶段允许受控的 429/503，但必须具有正确 `Retry-After` 或可解释错误，不能通过无限排队、
静默丢请求或错误 fallback 维持表面成功率。

#### P9.2 场景与故障注入

1. Router off、warm、cold、timeout、circuit-open 对照。
2. context 25/60/85/95% 阶梯；不超出已认证窗口。
3. 每 15-30 分钟注入一项：供应商 429/5xx、慢首包、慢 SSE、客户端取消、Redis 短时不可用、
   gateway 单实例重启、连接池饱和和 embedding backend cold start。
4. 正式 soak 周期性执行 compact、候选切换、Redis failover 和 gateway 滚动重启。
5. 故障恢复后继续使用原 conversation，验证 committed head、tool result 和账本终态，而不是新建会话绕过恢复。

#### P9.3 观测和验收

记录 gateway CPU/RSS/FD/goroutine、GC、数据库/Redis/HTTP 连接池、队列深度、VSR embedding backend、
upstream 并发和各候选限流。请求指标包括 availability、TTFT、TPOT、E2E p50/p95/p99、吞吐、
排队时间、route latency、fallback、cache hit、候选分布、客户费用和供应商成本。

正常负载的初始验收线：

1. 非注入故障请求成功率不低于 99.9%。
2. Auto 额外 route latency p95 小于 100ms；端到端 p99 不超过同任务固定模型基线的 1.25 倍。
3. 会话串线、跨租户 cache 命中、重复工具副作用和账本差异均为 0。
4. 非策略预期的单候选占比不高于 70%；超过时必须有 eligibility、质量或容量证据解释。
5. 停止加压并等待两个最长请求超时周期后，goroutine、FD、连接池和队列回到基线容差范围。
6. 4-8 小时预跑和 24 小时 soak 中 RSS、goroutine、FD、连接数不存在与完成请求数单调相关的增长趋势。

容量门槛必须在正式运行前冻结；未冻结时结果为 INCONCLUSIVE，不得临时降低门槛宣布通过。

### P10. EvalScope 与反事实质量

1. HumanEval、MBPP、LiveCodeBench、BFCL 单轮与 multi-turn。
2. SWE-bench Verified Mini Agentic、TerminalBench 2.1 在 P1-P9 通过后启动。
3. 同一任务运行所有 fixed arms 和 Semantic Auto，acceptable set 由实际 outcome 推导。
4. 记录 route sequence，不把 BFCL/Agent 多轮任务错误归因给单个首次选择。
5. calibration 与 immutable holdout 严格分开；`reserved_blocked` holdout 不得重命名复用。

## 5. 结果状态与失败分类

每个 case 只能是：

- `PASS`：所有预声明断言成立。
- `FAIL`：被测系统或模型行为违反断言。
- `BLOCKED`：能力证据、额度、环境或依赖明确阻止执行。
- `INCONCLUSIVE`：样本不足、账单/route 缺失或无法可靠归因。

失败层级固定为：client、ingress validation、canonical state、routing eligibility、semantic selection、
conversion、provider transport、provider protocol、model behavior、stream publication、cache、billing、
observability、infrastructure。不得把余额不足、容量门禁或模型策略失败写成协议失败。

## 6. 单用例必须采集的证据

```json
{
  "case_id": "LC-100-MIXED",
  "client": {"name": "codex", "version": "pinned"},
  "public_model": "coding-auto",
  "ingress_protocol": "openai-responses",
  "conversation_revision_before": "hash",
  "conversation_revision_after": "hash",
  "request_id": "redacted-id",
  "requirements": {},
  "eligible_candidates": [],
  "router": {"status": "accepted", "latency_ms": 0},
  "planned_candidate": "internal-admin-only",
  "actual_candidate": "internal-admin-only",
  "attempts": [],
  "stream": {"started": true, "terminal": true},
  "usage": {},
  "cache": {},
  "billing": {},
  "tool_assertions": {},
  "fixture_tree_hash": "sha256",
  "status": "PASS",
  "failure_layer": ""
}
```

普通用户产物必须剥离内部候选、渠道、成本和管理员字段；完整版本只进入隔离管理员 artifact。

## 7. Gate 与执行顺序

1. Gate A：P0-P2 连续三次无非预期差异。
2. Gate B：P3 的三个真实客户端基础工具闭环全部通过。
3. Gate C：P4、P5 长会话和并发状态通过。
4. Gate D：P6-P8 缓存、故障和计费守恒通过。
5. Gate E：P9 达到预先冻结的 SLO，无资源泄漏。
6. Gate F：P10 完成固定臂与 Auto 的正式质量、成本和延迟比较。

前一 Gate 的 BLOCKER 未关闭时，不进入高成本 Agent/EvalScope 批量生成。

## 8. 当前证据与主要缺口

已具备：三协议基础矩阵、SSE terminal、单/并行工具、thinking/effort 映射、canonical 状态原语、
本地 Redis 跨进程恢复、虚拟冷热 cache usage、首包前/后重试边界、billing ledger 核心回归、
HumanEval/MBPP/LiveCodeBench wiring 和 BFCL 单轮小样本。

2026-08-17 本地固定 DeepSeek 臂增量证据：

1. `client-e2e-v5` 的 `core` 类在 4 并发、3 个隔离 token 下连续执行三遍，45/45 通过；三协议
   各 15 个请求，request ID 全部唯一，公开模型身份无泄漏。
2. 45/45 请求均有唯一 consume log、Auto route、attempt chain 和非负 usage/quota；
   `retry_after_output` 全部为 0。
3. `supplier_request_attempts` 对 45/45 物理 attempt 提供 token usage，但本地 ledger 的 supplier cost
   仍全为 0 且 reconciliation 为 pending，因此供应商成本对账保持 `INCONCLUSIVE`。
4. 三协议超限请求的 `error` 类 3/3 通过，均在入站验证层结束。
5. 本轮早期 DeepSeek context 证据仅为约 4,112 tokens 的 `lower_bound`，后续 contract ladder
   已真实探测到 262,144 tokens；该证据覆盖公开 256K contract，但仍是 `lower_bound`，不能替代
   EvalScope readiness 对所有固定候选要求的 `claimed_window` 证据。
   当前模型能力也未声明 cache read/write，`context` 和 `cache` 类不得并入 core 通过率。
6. `newapi-auto` EvalScope 离线 preparation 仍为 `reserved_blocked`，且确认未触发生成。缺少独立 holdout
   数据 revision、新 review、对应 route、所有固定候选的 fresh eligible profile 和 claimed-window capacity。

聚合证据见 `eval/client-e2e/core-fixed-deepseek-2026-08-17-summary.json`。

2026-08-17 官方 DeepSeek OpenAI 兼容端点增量证据：

1. 官方 `deepseek-v4-flash` 渠道测试成功；隔离认证只启用该物理渠道与固定 Auto alias，未请求
   Claude。能力元数据按真实证据收敛为 OpenAI Chat、stream、tools、parallel tools 和 reasoning，
   不再沿用旧 fixture 的 Responses、Anthropic Messages 或 structured output 声明。
2. disabled-thinking profile 为 fresh eligible；low/medium/high thinking profile 因官方端点明确拒绝
   thinking 与强制 `tool_choice` 组合而保持 ineligible。Auto 因此对工具任务只使用已认证的
   disabled-thinking profile，不伪造 thinking+tools 支持。
3. 修正 Responses -> canonical -> OpenAI Chat 投影对 `enable_thinking:false` 的丢失后，
   `client-e2e-v5` core gate 在 4 并发、3 个隔离 token 下 15/15 通过；Claude Code、OpenCode、
   Codex 和 Anthropic Messages、OpenAI Chat、OpenAI Responses 均各 5/5 通过，包含 stream、
   single tool、parallel tools 和 tool continuation。
4. 15/15 请求均有唯一 request ID、唯一 consume log、Auto route、attempt chain 和非负 usage/quota；
   `retry_after_output` 全部为 0。supplier attempt usage 为 15/15，supplier cost 为 0/15，成本对账
   仍为 `INCONCLUSIVE`。
5. 容量探针已改为按 Auto contract 生成倍增阶梯，并按供应商原生 usage 校准构造 token 数；
   官方端点形成 262,144 tokens 的真实 `lower_bound`（证据 revision
   `auto-candidate-context-capacity-v7-contract-ladder-native-calibration`），覆盖当前 256K 虚拟
   contract。官方 Anthropic 兼容端点已由 Claude Code 真实长会话验证，但仍不是独立物理模型。
6. OpenCode 1.18.9 与 Codex CLI 0.147.0 真实客户端 Gate B 已通过。Codex 固定 profile 显式关闭
   无法等价投影到 DeepSeek Chat 的 web search 与 multi-agent namespace，仅保留 function tools；
   Responses `developer` role 按目标 Chat 模型归一为 `system`。真实 Codex 工具循环连续 3 个请求
   全部成功，均为单 attempt，无公开物理模型泄漏。
7. Codex 工具循环首请求 virtual cache miss/write，后续请求 warm hit；virtual usage 与 DeepSeek
   provider cache-read usage 分开记录。开启 durable billing ledger 后，5 个连续成功请求均产生唯一
   `settled` ledger，第 6 个请求在 transport 前因隔离 token 额度不足 fail closed；独立 final-only
   probe 同时得到 runner PASS 和单 request/attempt/ledger PASS。
8. Claude Code 2.1.220 通过官方 DeepSeek Anthropic-compatible 路径完成 10/10 同会话 resume，
   `max_tokens=32000` 未被截断；10 个主请求为 1 miss + 9 hits。首轮额外辅助请求单独审计，
   client cancellation 已有真实 gateway 进程回归覆盖，不再污染 provider failure、健康度或计费。
9. 显式 gateway process 的三协议 text/stream、tool continuation、fallback/cancel、canonical
   virtual cache 与 Responses compact 完整矩阵已连续运行三次通过。过程中发现测试请求未携带
   `prompt_cache_key` 却要求 virtual-cache usage；修正为显式缓存契约后 3/3 稳定通过，未放宽
   生产缓存触发条件。

聚合证据见 `eval/client-e2e/core-fixed-deepseek-official-2026-08-17-summary.json`。

仍需优先完成：

1. Claude Code 工具矩阵、compact + 模型切换 + provider 私有状态边界。
2. 100 轮逐请求与会话累计计费对账。
3. 目标生产 Redis failover 和多 gateway instance。
4. 所有 EvalScope 固定候选的 `claimed_window` context 证据。
5. 供应商 invoice reconciliation。
6. 多用户、多客户端 10-200 并发阶梯与 24 小时 soak。
7. 大样本 Agent EvalScope。
