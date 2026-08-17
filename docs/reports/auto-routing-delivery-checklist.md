# Auto 路由推进 Checklist

状态：已完成用 [x]，待完成用 [ ]。标记 BLOCKER 的项目未通过时不得进入下一 Gate。
同一并行批次中的工作可交给不同 subagent 同时推进。

目标依次证明：客户端兼容、效果可度量、协议/重试/计费正确、生产性能可控，以及
Semantic Router 相对确定性基线确实有收益。

## 当前唯一优先级：虚拟模型能力底座

在以下项目闭环前，暂停新增 EvalScope 矩阵、路由质量优化、候选扩容和外围运营能力：

- [x] 虚拟模型 contract 始终存在，由后端统一定义 context、output、协议、thinking/effort、tools、stream 与 cache 行为；配置和运行时均对缺失 contract fail closed，渠道表单不再伪造这些能力。
- [x] 候选静态能力只有一个来源：现有模型管理。Auto 只保存渠道与模型引用，运行时观测只能收窄，不能扩大静态边界。
- [x] 模型管理后端已增加结构化 capability 边界和校验，支持 exact/prefix/contains/suffix 规则，并按 exact 优先、最长规则优先稳定解析；unknown 保持 unknown。
- [x] Auto 规划接入该 capability 来源，并删除 `AutoChannelCandidate` 中重复的 context/tools/cache/reasoning 声明。
- [x] 建立 OpenAI Chat、OpenAI Responses、Anthropic Messages 的 text/reasoning/tools canonical 请求语义、公开模型/response ID、错误与 usage 身份；provider 私有 artifact 只按实际 physical branch 投影。
- [x] 未实现等价投影的 Chat 多模态和 Responses/Claude typed part 在 transport 前 fail closed，不再静默删内容、跳过恢复历史或把 public continuation ID 发给物理 provider。
- [x] 补齐纳入虚拟 contract 的 typed media、Responses built-ins、refusal/error 边界：media 保留类型、来源、detail 和顺序并复用现有协议 converter；Responses built-ins 只在 Responses exact replay，跨协议无明确等价映射时 route-ineligible；refusal portable，`PartError` 不可移植且 publication/commit fail closed。
- [x] 建立虚拟会话与缓存原语：稳定前缀、候选亲和、cache key/TTL、三协议 public cache usage、租户隔离、immutable response snapshot、conversation-head CAS、双 client 共享 head；带 ID 续接在 Redis 不可用时 fail closed。
- [x] bundled production/dev Compose 已注入 virtual-cache Redis，并启用 AOF/持久卷；本地真实 Redis 的多进程、跨操作系统进程和租户隔离，以及 stop/start、client 重建后的 response/conversation ID 恢复均已通过。
- [ ] 在目标生产 Redis/节点拓扑验证故障转移、多进程并发和不串租户；本地原语、miniredis 双 client 与单容器 AOF 重启不能替代该证据。
- [x] 本地 deterministic Auto 已覆盖 durable parent 超窗 pending detection、显式 compact 绕过 pending trigger、portable checkpoint、opaque output 不提交和 revision-CAS 过程；该矩阵使用 fake upstream/本地 Redis，不等同真实 provider 或 invoice 证据。
- [ ] 对 256k `input + requested output`、compact 透传/portable checkpoint/opaque 不提交、取消、首包前 fallback、首包后不换模做真实 provider 组合测试。
- [ ] 通过固定模型和 Auto 的基础协议、长会话、缓存、故障与资源测试后，才恢复 Semantic 路由质量评测。

2026-08-17 验收快照：虚拟模型代码底座已基本闭环，但发布验收尚未完成。Gate 0A
安全环境仍为 BLOCKED；Gate 1 本地 HTTP gateway process 矩阵已连续三次通过；A1 仅证明
三个真实客户端的基础/长会话子集，工具、compact、100 轮与真实断线矩阵仍缺；A3 仍缺
真实供应商账单守恒和部分三数据库证据，A3.1 本地确定性故障矩阵已闭环；正式
Semantic/EvalScope verifier 仍缺独立
冻结样本、fresh reviews/routes，以及所有固定候选的 profile 与 claimed-window 证据。

2026-08-18 验收快照：正式 verifier 的六套数据集已按 immutable upstream revision、
精确 sample ID 和 calibration 零重叠冻结，formal plan 为 55 runs。候选证据与 readiness gate
已升为 v2：逐个公开 thinking/effort profile 校验同一候选的 fresh eligible profile、
131072 output、262144 claimed-window capacity 和物理渠道可用性的交集，且精确绑定四个
fixed candidates。首轮证据中 DeepSeek disabled profile 与 1,000,000 claimed window 已通过，
实测 verified 为 1,000,003；enabled low/medium/high 因 required tool probe 错配均为 0 个
ready candidate，因此 gate 正确保持 BLOCKED，未执行 holdout generation。

DeepSeek enabled-thinking profile 的阻塞已用官方 API 最小对照确认：相同 low-effort tool
请求在 `tool_choice=required` 时稳定返回 `Thinking mode does not support this tool_choice`，
改为 `tool_choice=auto` 则正常产生目标 tool call。当前不是“thinking 不支持 tools”，而是
generic tools 与 forced choice 的能力边界不同。该边界现已用最小的
`supports_required_tool_choice` 布尔能力贯通公开 contract、模型能力、canonical requirements、
profile identity、认证 probe 和路由硬过滤：普通 tools profile 使用 `auto`，只有公开 contract
承诺 required 时才运行 `required`/Claude `any` 探针；不支持者在 transport 前以
`required_tool_choice_unsupported` 精确排除。provider probe revision 已提升，禁止复用旧认证
结果。全仓 1,986 项与带 race 的 60 项 gateway process 合同通过。新二进制随后完成真实
channel test 10/10；8 个认证工作全部 eligible，0 deferred/failed/ineligible。v3 candidate
evidence 已无 blocker，DeepSeek 对 disabled、enabled low/medium/high 四个公开 profile 均为
ready，并继续满足 1,000,003-token claimed-window。Claude 渠道仍禁用且未消耗额度；正式
EvalScope 现在只剩新冻结样本的 fresh reviews 和同请求 routes，候选 profile/capacity blocker
已消除。

单项验收按“组件先通过、组合最后执行”重新运行：真实 gateway 子进程的完整协议矩阵、
service/routeplan/relay 的 815 项、relaykit 10 个转换包、client runner/audit/session/load 的
75 项和三个 fake CLI wrapper 均通过；EvalScope 64 项通过。billing dispatched 后 SIGKILL/
restart 的 fail-closed 测试最初被宿主 99.6% 磁盘保护和含连字符的旧 token fixture 提前
拦截，夹具隔离这两个非业务变量并增加非 200 错误体诊断后连续两次通过。上述仍是本地
单项证据，不替代真实 provider、真实 Redis failover 或最终多客户端组合矩阵。

最新进程矩阵进一步覆盖 Anthropic Messages、OpenAI Chat、OpenAI Responses 三种入口发布
canonical snapshot 后，用公开虚拟 response ID 通过 Responses 续接；无状态上游逐项验证
`原 user -> 原 assistant -> 新 user delta` 顺序，且未收到物理 response handle 或虚拟 ID。
该批同时修复 Chat 非流式与 SSE 仍发布物理 response ID 的不一致，并通过 handler 到 Redis
的成功流式 commit、同 parent 两个并发 child 恰好一胜一冲突、真实 Redis stop/start 与
client rebuild 后 canonical state 和 virtual-cache entitlement 同时恢复的合同测试。完整
gateway process 矩阵、`service/controller/relay/...` 和根模块构建复测通过；该证据仍不替代
目标 Redis Sentinel/Cluster failover 或真实供应商组合测试。

同一提交的真实 `newapi-auto` 隔离闭环随后完成。三客户端/三协议 core 矩阵单并发与
`4 virtual users / 3 token slots` 两批均为 15/15 PASS，p50/p95 分别为 681/1160 ms 与
717/897 ms；30 个请求均有唯一 request ID、成功 Router evaluation、单次物理 attempt、
单次 ledger/consume log、非负 usage/quota，且输出后无重试。Codex、Claude Code、OpenCode
原生客户端各完成同一会话 10/10 轮；数据库审计分别对齐 10、11（含 Claude 首轮辅助请求）、
10 条 evaluation/attempt/ledger/log。Codex 与 Claude 均为 1 次 virtual-cache miss + 9 次
hit，OpenCode Chat 按未请求缓存审计为 zero/skipped，三者均未泄漏物理模型。当前 30 条
core 请求及三个原生会话实际候选都只有 `deepseekv4-flash`，因此只证明闭环稳定性，不证明
多模型调度收益或选择多样性。用户计费已按 new-api ledger/consume log 完整通过；内部成本
直接使用 new-api 现有模型定价估算，不再要求供应商 invoice 才能通过。隔离数据库为对齐
已验证候选而启用 Router transport、为 DeepSeek
声明 `allow_lossy`、补齐虚拟 cache contract 和测试 token 模型权限，这些是测试夹具配置，
不是仓库代码或生产配置结论。

## 当前基线

- [x] Auto 逻辑渠道、候选硬过滤和确定性规划器。
- [x] vLLM Semantic Router v0.3.0 Shadow 接入。
- [x] 三个 Claude 模型和 DeepSeek V4 Flash 真实基础请求。
- [x] Anthropic Messages、OpenAI Chat、OpenAI Responses 基础 E2E。
- [x] 非流式、SSE、函数工具、并行工具、工具结果续传。
- [x] Claude 缓存 usage 跨协议转换和对外模型身份隐藏。
- [x] 管理员路由、转换和 Shadow 审计。
- [x] 根模块 1,960 项及全仓 race、relaykit 独立 test/vet/build 与 focused race、client-e2e 37 项、EvalScope 36 项及前端生产构建通过。
- [x] Holdout v1：接受率 93.3%，接受结果匹配率 100%，p95 117 ms。
- [ ] Semantic Router 接管生产选择。当前明确不允许。

## Gate 0：安全、环境与实验契约

0A 涉及外部系统，需要环境或密钥负责人；0B、0C 可与其并行。

### 0A. 安全环境（BLOCKER）

- [ ] 轮换并撤销聊天中暴露过的 Claude 密钥。
- [ ] 验证仓库、构建产物、数据库导出和日志无旧密钥。
- [ ] DeepSeek 增加 API 鉴权或严格私网 ACL。
- [ ] Semantic Router 配置 TLS/鉴权、出站 allowlist，禁止访问 metadata endpoint。
- [ ] 完成 send_prompt 的隐私审批、DPA、保留周期和关闭策略。
- [ ] 创建隔离数据库、测试用户及三个独立低额度 token。
- [ ] 设置 RPM、TPM、并发、日额度和 Auto kill switch。

### 0B. 实验契约（BLOCKER）

- [x] 定义任务分类：quick edit、general coding、code review、complex agent、formal reasoning。
- [x] 定义交叉维度：tool loop、long context、cache sensitive、protocol conversion、failure。
- [x] 定义 outcome：任务成功、工具闭环、schema 校验、重试/改写、取消及错误分类。
- [x] 固定 experiment ID、候选配置 hash、Router image/config hash、阈值和标签版本。
- [x] 定义脱敏和保留规则；普通日志不保存 Prompt。
- [x] 定义 PASS、FAIL、BLOCKED、INCONCLUSIVE，禁止只以“有输出”判定通过。

### 0C. 可复用 Harness

- [x] 新建 eval/client-e2e，包含 fixture、runner、结果 schema 和脱敏汇总产物。
- [x] 使用独立临时 Git fixture，避免 Agent 修改本仓库。
- [x] 固定客户端版本：Claude Code 2.1.220、Codex CLI 0.147.0、OpenCode 1.18.9。
- [ ] 统一断言退出码、request ID、TTFT、结果、工具数、usage、模型、重试和余额。
- [x] 保存脱敏证据摘要作为 oracle；原始 transcript 仅在临时目录中解析并销毁。
- [ ] 生成完整 client × protocol × stream × tool × continuation 结果矩阵。

## Gate 1：可重复 HTTP 协议基线

依赖 Gate 0B、0C；在真实客户端测试前顺序完成。

- [x] Messages、Chat、Responses 各跑非流式和 SSE 文本。
- [x] 三种协议各跑单工具、并行工具和工具结果续传。
- [x] 验证错误 envelope 符合入站协议。
- [x] 公开成功响应、SSE 和验证错误中只能出现 coding-auto。
- [x] 按 request ID 对齐 15 条管理员日志、Auto 审计、usage 和非负费用。
- [x] 将现有一次性 curl 请求固化成 runner。
- [x] 本地显式 gateway process 矩阵连续运行三次无非预期差异；覆盖三协议 text/stream、三种 tool continuation、首包前后 fallback、取消、canonical virtual cache、Responses compact，以及 429/502/空/畸形响应、连接拒绝、TLS、TCP reset 和首响应头 timeout。该证据使用 fake upstream，不替代真实供应商矩阵。

## 并行批次 A

Gate 1 后同时启动 A1、A2、A3。

### A1. 三个真实客户端 E2E

使用不同 token、fixture 和日志前缀，由三个 subagent 并行。

#### A1.1 Claude Code

- [x] 本地 Anthropic endpoint + coding-auto 的文本和 stream-json。
- [ ] 文件读取、搜索、编辑、命令工具闭环及并行工具。
- [ ] 工具失败、空结果、Unicode 和超长结果。
- [ ] 多轮、resume、长上下文和自动压缩。
- [ ] 输出前/后取消与断线。
- [x] 重复稳定前缀，核对 cache creation/read。
- [x] 输出、事件和会话文件无物理模型泄漏。

诊断结论：Claude Code 2.1.220 自定义网关必须设置 `CLAUDE_CODE_USE_GATEWAY=1`。
固定官方 DeepSeek、disabled-thinking 的 10 轮 resume 已 10/10 PASS；主请求为 1 miss + 9 hits，
另有 1 条首轮辅助请求被独立审计。客户端取消不再伪装成 provider 500：确定性进程测试证明
首包前取消为 `canceled evaluation + canceled supplier + refunded billing + zero consume log`；
首包后取消则必须结算并记录消费，不能获取免费输出。工具、compact、
100 轮和真实输出前/后断线矩阵仍未完成。

#### A1.2 Codex CLI

- [x] 临时 CODEX_HOME、自定义 Responses provider、环境变量注入 key。
- [ ] codex exec 的文本、文件、shell、编辑及并行工具闭环。
- [ ] function_call / function_call_output 多轮。
- [ ] Responses compact、长会话、压缩和 resume。
- [ ] 取消、断线、错误工具结果及 Codex headers/亲和性。
- [x] 事件 JSON 和最终结果无物理模型泄漏。
- [ ] Codex-only 候选不能服务 Chat/Messages 请求。

#### A1.3 OpenCode

- [x] 隔离 provider 配置并记录实际 Chat wire protocol。
- [ ] 文本、文件、shell、编辑及并行工具闭环。
- [ ] 错误工具结果、continue/session、长上下文、取消和断线。
- [ ] JSON 事件、session export 和日志无物理模型泄漏。
- [x] usage 与管理员日志一致。

#### A1.4 统一审计

- [x] 归一 core/原生会话结果，并按 experiment/request ID 对齐客户端和网关；完整工具、
  故障与 continuation 组合矩阵仍待补齐。
- [ ] 核对公开/物理模型、选路、重试、TTFT、总耗时、usage 和费用。
- [ ] 重复请求核对缓存；取消/错误请求无重复结算或负费用。
- [ ] 失败归类为配置、转换、上游、路由、流处理或计费。

早期 Claude Code 503 已定位为自定义网关缺少 `CLAUDE_CODE_USE_GATEWAY=1`，不再是当前
blocker。当前固定官方 DeepSeek 证据包括 Claude Code 10 轮、Codex 10/50 轮、OpenCode
10/50 轮和三客户端各 5 条 core 请求；所有已审计请求保持公开模型身份、唯一 request ID、
单 attempt/ledger/consume-log 和非负 usage/quota。Codex 100 轮在第 67 轮因测试额度停止，
Claude 工具/compact/真实断线以及 Codex/OpenCode 的完整异常矩阵仍未完成。现有结果证明
真实客户端闭环子集，不证明生产拓扑或 Semantic 质量收益。

最新 `newapi-auto` 原生客户端复测进一步得到 Codex、Claude Code、OpenCode 各 10/10 PASS。
三份脱敏 summary 均通过只读 SQLite session audit：共 31 条成功 evaluation、31 条 supplier
attempt、31 条 billing ledger 和 31 条 consume log 精确对齐；Claude 的第 11 条为已独立结算
的首轮辅助请求。一次 OpenCode 首跑虽 10 个网关请求全部成功，但客户端只完成 9/10 的
context marker，稳定性复跑已 10/10；Claude 前次 8/10 停止源于测试 token 不足以预扣
32K output，改用隔离 unlimited token 后 10/10。两者分别归类为模型/会话行为和测试夹具
quota，而非 transport、协议转换或重复计费故障；不通过无限重试掩盖首跑事实。

### A2. 效果度量与模型档案

A2.1、A2.2、A2.3 可由三个 subagent 并行。

#### A2.1 效果账本

- [x] 关联确定性选择、Semantic 建议、实际成功候选和 attempt chain；独立主库账本按 request ID 幂等。
- [ ] 记录 task outcome、工具/schema、用户重试/改写和取消。
- [ ] 记录 TTFT、TPOT、总耗时、p50/p95/p99。
- [ ] 记录 input/output/reasoning/cache token、用户收费和供应商成本。
- [ ] 按任务、协议、客户端、工具、长上下文和失败类型分层。
- [x] 保留 request ID 唯一请求视图及失败 attempt 明细；物理模型和渠道只进入主库审计，不进入用户日志 JSON。
- [ ] 增加 cancellation 分母、confidence 分箱、ECE、Brier 和误路由成本。
- [ ] 建立 append-only 实验快照；当前路由账本已在缺 Router/taxonomy/experiment 版本时固定为 INCONCLUSIVE，外部实验版本的可信注入尚未完成。

#### A2.2 后台候选能力状态

- [x] 从已选择的渠道/模型、协议适配器和标准渠道检测自动建立候选能力状态，不要求管理员维护第二套档案；EvalScope 质量/延迟门槛仍单独待接入。
- [ ] 结构化记录协议/方言、context/output、tools/schema/stream/cache/privacy；未知值保持 unknown，不伪造支持。
- [ ] 记录价格、配额和实测延迟/稳定性；动态观测不覆盖静态能力边界。
- [ ] Benchmark 证据携带 harness、effort、budget、数据集 revision 和可信等级。
- [ ] 不可比的供应商 headline 不合成路由权重。

#### A2.3 Capability Contract Probe

- [x] 复用普通渠道检测入口，对每个候选真实探测 tool、parallel tool、JSON Schema、stream 和 cache。
- [ ] 探测所有候选的 context/output 边界。（output 已进入标准渠道检测：16-token 探针核对供应商 usage，
  超限直接失败；context 使用 4096→8192→16384→32768 有界阶梯并绑定 advertised claim，
  只有 verified 覆盖完整 claim 才发布 `claimed_window`，否则仅发布 `lower_bound`；DeepSeek
  已完成 1,000,000 claim 的真实全窗认证，Claude 候选仍缺完整 advertised-window 证据）
- [x] 自动能力状态与检测结果不一致时，后台将候选排除并给出直接原因。
- [x] Auto 渠道检测已复用普通渠道 transport：先检查 Semantic Router，再逐个检查所选渠道/模型；任一失败即返回对应错误。
- [x] Semantic Router 检测通过后，候选模型检测使用同一请求上下文并以最多 8 路有界并发执行；任一失败会取消其余检测，检测耗时不再随候选数量线性累加。
- [x] 删除独立 profile materialize、商用审批、激活和版本切换界面；Auto 保持“选择模型、保存、检测”的渠道交互范式。

现有渠道检测已现场识别 Claude source 不遵守显式输出上限。加入硬探针后，Opus 4.8、
Sonnet 5、Opus 4.6 均在 16-token 请求下报告 97 completion tokens，三个固定 Auto 和完整
Semantic Auto 检测 fail closed；DeepSeek 检测通过。接近 context 上限、完整错误/取消、
私有续接和多能力矩阵仍待在同一检测入口下补齐。

### A3. P0 生产正确性

A3.1、A3.2、A3.3 可并行。

#### A3.1 重试与故障注入（BLOCKER）

- [x] 注入首响应前 timeout、连接拒绝、TLS/reset、429、5xx、空/畸形响应；全部通过真实本机 gateway process → primary fault → secondary success 链，并从 supplier attempt ledger 验证一条 failed、一条 succeeded。纯 `DialContext` deadline 与拒绝/TLS/reset 在当前产品路径统一映射为 `do_request_failed`，没有独立重试分支，因此不增加只替换底层错误字符串的重复测试。
- [x] 注入 SSE 首事件前/后断流、畸形事件和客户端取消；取消在输出前后均不得继续消费候选。
- [x] 首个客户端可见字节前允许重试；任何输出后绝不换候选。
- [x] 代码级保护：任何客户端可见输出后 `shouldRetry` 必须为 false，并在 attempt 审计标记 `output_started`；15 条真实 Gate 1 日志的 `retry_after_output_zero` 全部通过。
- [x] 不得拼接两个模型的 SSE。
- [x] OpenAI Chat、Responses 与 Anthropic Messages 的裸 EOF 不再视为成功；缺少 `[DONE]`、`response.completed/done` 或 `message_stop` 时返回 upstream stream failure。首输出后仍由全局规则禁止 fallback。
- [x] 修复 Claude→OpenAI Chat 已收到 `message_stop` 却因无转换输出而漏记 terminal 的分支；真实 EvalScope 请求现在同时返回 `finish_reason`、usage、`[DONE]` 并按 Anthropic cache usage 结算，裸 EOF 规则未放宽。
- [x] Auto fallback 候选链不再被全局 `RetryTimes=0` 截断；执行前被删除/禁用的 target 记录 route-ineligible、transport_calls=0 并继续下一候选。
- [x] 全候选耗尽统一返回虚拟模型 503；最多尝试候选数量与 Auto 三次硬上限的较小值，最后一个物理供应商的 429/5xx 不直接泄漏为虚拟模型最终状态。请求错误、内部错误、客户端取消和已输出响应不被错误改写。
- [x] conversion-ineligible 只跳当前候选且 transport call 为 0；route-scoped 转换失败映射为 `no_compatible_channel`，request/internal scope 不参与跨候选重试。
- [x] 管理统计已增加 gateway samples/success、fallback success、failure after output 与 retry_after_output；无 Semantic 配置的确定性 Auto 也进入效果账本。
- [x] fake-upstream gateway process matrix 已完成 26 个场景 × 3 次，并通过对应 race 检查；进程/测试状态清理已纳入门禁。该证据限定为本地 deterministic/fake-upstream，不代表真实供应商质量、发票或生产拓扑。

#### A3.2 new-api 计费（BLOCKER）

- [x] Public model 预扣 → 最终候选结算 → 失败退款复用 new-api durable ledger，并已覆盖完整 HTTP 网关 upstream dispatched 后 SIGKILL/重启、reserved/dispatched 恢复和终态幂等。
- [x] 用户计费唯一真相为 new-api `billing_ledgers.actual_quota`；consume log 是一致性审计投影，真实客户端运行已逐请求核对二者一致、非负且 exact-once。
- [x] 每个 Auto supplier attempt 独立记录 usage、协议与 profile/price revision；内部候选成本直接复用 new-api fixed price、model ratio/completion ratio 或 billing expression 的现有估算，不新建第二套价格表。
- [x] 供应商 invoice reconciliation 仅是可选运营/毛利数据，不属于用户计费、虚拟模型可用性或 EvalScope 门禁。
- [x] 测结算/退款失败、预扣后崩溃和并发额度竞争。（模型层 reserved/dispatched SIGKILL、完整 HTTP 网关 dispatched SIGKILL/重启、真实 Redis shutdown/restart、结算 enqueue 回滚与并发额度竞争均已通过）
- [ ] 验证饱和、NaN、溢出、负数保护和管理员告警。（本批新增负预扣/负结算拒绝；其余已有部分回归，完整矩阵待补）
- [x] 用户余额、token/订阅额度、ledger actual quota 与日志 quota 保持 new-api 既有守恒；BillingLedger 成功结算与 consume-log outbox 同事务，日志失败可重试。

#### A3.3 三数据库（BLOCKER）

- [x] Auto 渠道配置与消费日志持久化集成测试已运行 SQLite、MySQL 8.0、PostgreSQL 15；最低支持版本矩阵仍需 CI 扩展验证。
- [x] BillingLedger dialect contract 已纳入 SQLite、MySQL 8.0、PostgreSQL 15 CI，覆盖 request-id 冲突、并发预扣、订阅选择、stale recovery 与终态幂等；三种数据库均已在本地临时容器/文件库实际运行通过。
- [x] SupplierAttempt、AutoCandidateHealth、AutoRouteEvaluation 已加入三数据库 integration contract，并在本地临时 SQLite、MySQL 8.0.42、PostgreSQL 15 实际运行通过；PostgreSQL 复测发现唯一键冲突后同事务查询会进入 aborted 状态，AutoRouteEvaluation 幂等创建已改为事务外读取并复测通过。
- [x] 本地临时 MySQL 8.0、PostgreSQL 15、Redis 7 实际运行通过；MySQL 并发测试发现 1213 deadlock 后，已按数据库契约增加完整事务有限重试并复测通过。
- [ ] 覆盖 Auto CRUD/迁移、配置持久化、启停、缓存失效和重启恢复。
- [ ] 覆盖 consume/error log、Auto stats、limit/truncated 和 request ID 去重。（Auto stats 已改为 Evaluation 主账本与旧日志补洞合并，同 request ID 以 Evaluation 为准并有 10,000 条上限；error log outbox 与跨数据库完整矩阵仍待补）
- [ ] 覆盖多实例并发配置更新和重启后一致性。

## Gate 2：受限确定性 Auto 试运行

依赖 Gate 0、Gate 1、A1、A3 全部通过；Router 仍为 Shadow。

- [x] 每个 Auto 虚拟模型可用 `rollout.groups` / `rollout.token_ids` 限定灰度 cohort；两维同时配置时必须同时命中，配置有数量、重复值与非法 ID 校验。
- [x] 开启效果账本、Auto kill switch 和单候选隔离；外部告警规则仍待部署环境接入。
- [x] 已提供默认关闭的 `AUTO_ROUTE_KILL_SWITCH` 运维总开关；`retry_after_output` 硬违规、窗口失败率和 p99 延迟可持久化触发虚拟模型自动停止线，Root API 可查看/复位。
- [ ] 生产响应、SSE、错误和用户日志无物理模型泄漏。
- [ ] 观察期内 retry_after_output 始终为 0。
- [ ] Semantic 建议不得改变实际候选顺序。

### 当前优先级：可用性与效率

- [x] Semantic Shadow 与确定性规划解耦，Router timeout 不再串联到 supplier 请求前。
- [x] 候选健康和 supplier attempt 明细账本改为显式开关、默认关闭，不在当前验证阶段增加热路径数据库事务。
- [x] 上下文采用 input + requested output 联合硬边界，超限候选在 transport 前排除。
- [x] Cache read、5m write、1h write 已进入 request requirements 和 candidate/profile capability 硬约束；协议 preflight 继续阻止无等价缓存转换。
- [x] Auto 已在现有 Agent session/channel-affinity 规则上保存最后成功候选；下一请求仍先进入公开 Auto 渠道，硬约束失效时不粘滞，Active Semantic 明确建议可切换，fallback 成功后更新候选。
- [x] 已开启候选健康时，规划阶段批量读取熔断快照并排除仍在 open/half-open lease 的候选，避免已知故障消耗一次 supplier attempt；过期状态仍由原子 probe lease 控制恢复。
- [x] 运行时视图按 channel + physical model + profile revision + protocol/dialect 隔离：immutable supplier-attempt ledger 提供跨实例五分钟短窗与一小时长窗，进程内状态仅补充实时 in-flight；只纳入已派发的成功/失败终态，查询上限 50000 行并缓存 5 秒，截断证据不得改序。
- [x] 运行时排序低于硬约束和 session affinity、早于静态 default，Active Semantic 明确建议仍可最终改序；短窗少于 20 个样本保持 neutral，durable 目标还要求双方长窗至少 100 个样本。可靠性至少改善 5 个百分点才切换；流式请求优先比较按单请求 `(end-first-byte)/(output_tokens-1)` 归一化的 p95 TPOT，双方短/长窗 TPOT 样本不足时不使用该指标，否则才回退到 p95 E2E。原因审计为 `runtime_reliability`、`runtime_generation_speed` 或 `runtime_latency`。
- [x] success、provider failure、429、5xx、response header、TTFT、E2E、streaming TPOT、output throughput、in-flight 与可信 cache read 已进入运行时证据；非流式响应和不足两个 output token 的请求不伪造 TPOT。成本排序使用带 pricing version 的 new-api 现有定价估算，不依赖供应商 invoice。
- [x] 候选可用 `max_concurrency` 声明同一 channel + physical model 的容量上限；Redis Lua 在执行前原子清理过期租约并 admission，满载候选在规划和执行竞态两处均安全转入 fallback。活动租约每 30 秒续期、两分钟失效，实例崩溃不会永久占槽；Redis 不可用时容量保持 unknown，不用单机计数伪装跨实例 headroom。
- [x] 默认候选 headroom 不高于 20% 时，可在候选短窗成功率至少 95%、证据样本达标且 headroom 至少多 20 个百分点时提前分流，审计原因为 `capacity_headroom`；同一物理目标的多个候选必须配置一致上限，防止通过 profile/协议变体绕过容量限制。
- [x] Evaluation/Canary readiness 已输出 Applied/Control 的总耗时与 TTFT p50/p95/p99、fallback、额外 attempt、transport retry，以及工具/schema 请求的网关成功率；内部估算成本和 cache hit 按证据覆盖率返回 measured/partial/inconclusive，内容级工具/schema 正确性仍保持 INCONCLUSIVE。
- [x] Canary readiness 已按 request ID 连接 settled customer charge、主库 consume outbox cache usage 与全部 supplier attempts；成本使用 new-api pricing version 的内部估算，estimated/local cache usage 不计为可信 hit。
- [x] Applied/Control 已分别输出 Router classifier latency；只有同步 Canary 接管计入 critical-path latency/share，异步 Shadow 不伪装成客户延迟。上下文预留、可信实际 input/output、context/output limit violation 和利用率已按虚拟模型 contract 汇总。
- [x] Applied/Control 已按有效 thinking、effort、入口协议、tools、structured output 和 cache requirement 输出有界 segment；每段包含成功率、p50/p95 总耗时与 TTFT、fallback 和 transport retry，未知值归并为 other，禁止自由文本和物理候选成为维度。
- [ ] 完成 Claude Code、Codex、OpenCode 的固定模型 / deterministic Auto / Semantic Auto 对照测试。
  固定模型 Gate C 只证明客户端到虚拟模型、canonical session/cache/protocol、账单和审计闭环；它不证明 Semantic Auto 的质量或多模型收益。
- [ ] 输出 availability、TTFT、总延迟、fallback、工具/schema、cache preserve/hit、context utilization 和成本对照报告。

2026-08-15 已完成 HumanEval 20 题 × 五臂真实 smoke：Opus 4.8 / Opus 4.6 /
Sonnet 5 / DeepSeek / Auto 的 pass@1 分别为 100% / 95% / 95% / 85% / 95%。
Auto 平均 E2E 3.046 秒，实际正式请求的路由最优集合命中 18/20、平均 regret 0.10；
选择分布为 Opus 4.6 12、DeepSeek 7、Opus 4.8 1、Sonnet 0。当前只能作为 smoke：
两个 route miss 的 Auto 独立生成仍通过，唯一 Auto 失败的物理候选固定臂又通过，说明
单次 pass@1 方差不可忽略。另确认 Claude 订阅上游忽略显式 `max_tokens=1`，new-api
wire conversion 正确；该供应商协议缺陷仍需进入候选健康/能力检测。

同日 MBPP 20 题五臂 smoke 也已完成：三个 Claude 固定臂与 Auto 均为 100%，
DeepSeek 为 80%；Auto 20/20 全选 Opus 4.6，最优集合命中 100%、regret 0。
但 Auto 平均 E2E 10.023 秒，RouterDC mean / p95 为 5.383 / 6.197 秒，当前不可上线。
根因证据指向 24 KiB 整块 semantic cache 粒度：MBPP 的稳定 3-shot 前缀与题目落在同一
chunk，任一题目变化都会让整块缓存失效。下一轮优先实现稳定语义单元 embedding cache，
再用同批 MBPP 做选择一致性、质量、延迟和 cache hit 组合回归。
DeepSeek 四个失败均为 2048 reasoning tokens 耗尽输出预算、最终 text 为空；当前固定臂
绕过 VSR 的虚拟 thinking 映射，因此候选间并非完全同条件。正式 oracle 必须改为经过同一
虚拟 contract 的强制候选评测，直连固定臂只保留为 provider 诊断。

DeepSeek 已切换到本机 `127.0.0.1:18000/v1` 提供的
`DeepSeek-V4-Flash-0731`，对外仍只暴露 `deepseek-v4-flash`。同批 MBPP 20 题在供应商
默认 thinking 下仍为 80%，平均延迟从旧源 9.047 秒升到 24.123 秒，四个失败仍是
2048 token 全部消耗于不可见推理而正文为空。通过 OpenAI Chat 的
`reasoning_effort=none` 映射到 vLLM 非 thinking 模式后，EvalScope 复测为 90%，平均延迟
1.599 秒、平均 TTFT 0.949 秒、平均输出 58.6 token，空正文和预算耗尽均消失。这证明新源
可用，也证明 thinking/effort 必须由虚拟模型 contract 明确解析并按候选协议映射；不能把
供应商模板默认值当成虚拟模型行为。下一轮需分别冻结非 thinking 与 high-effort 请求条件，
再通过同一虚拟 contract 的强制候选路径建立可比较 oracle。

随后发现此前 EvalScope 的 `semantic-auto` arm 直接请求 Envoy/VSR 的 `coding-auto` transport，
实际绕过了 new-api 外层虚拟 contract、状态、计费和模型身份，因此已有 Auto 数字只能视为
RouterDC 数据平面结果。评测 arm 已改为从 new-api 请求公开虚拟别名 `coding-auto-eval`；真实
E2E 探针保持该模型身份，VSR 选择 `opus48`，router latency 153ms，并在审计记录中保留
`thinking=disabled`、空 effort 和实际候选。此前直连固定候选的结果降级为 provider 诊断，
不再作为 Auto oracle。

隔离评测环境现已建立四个单候选 Auto alias，均复用 `coding-auto-eval` 的 256K contract、
外层计费/状态/身份和协议转换，但不经过 Semantic Router；确定性选择唯一候选，隔离 Router
选择与延迟对候选 outcome 的干扰。四个渠道标准检测均通过，EvalScope 默认 fixed arms 已
切到这些 alias，后续 oracle 不再直连物理模型。

同一虚拟 contract、`thinking=disabled` 的 MBPP 20 题正式 oracle 已完成：Opus 4.8、
Sonnet 5、Opus 4.6、DeepSeek 分别为 95% / 95% / 95% / 90%，平均 E2E 分别为
2.186 / 2.516 / 2.670 / 1.877 秒，平均 TTFT 分别为 1.614 / 1.643 / 1.859 /
0.999 秒。真实 Semantic Auto 为 95%，平均 E2E 8.882 秒、TTFT 8.197 秒，20/20
全部选择 Opus 4.6；它与三个 Claude 固定臂都只在样本 9 失败，因而本批质量 regret 为 0，
但没有产生任何候选多样性。RouterDC 平均 5.408 秒、p95 6.342 秒，是明确的主延迟来源。
结论不是“调度已经合格”，而是：五臂已经经过同一虚拟 contract 路径；当前 MBPP 小样本
无法证明 Semantic 选择带来收益，而且供应商是否真正遵守输出边界仍须单独验收。下一轮必须
用更有区分度的 EvalScope 编码/Agent 数据集验证选择质量，同时把 RouterDC 热路径延迟降到
可上线范围。

LiveCodeBench v6 三题五臂小样本随后完成：三个 Claude 固定臂和 Semantic Auto 均为
3/3，DeepSeek 为 1/3；Auto 选择 Opus 4.8 一次、Opus 4.6 两次，实测质量 regret 为 0。
但 Auto 第一题首次请求在 VSR 选中 Opus 4.8 后返回 503，EvalScope 隐式重试才得到表面
3/3，因此原始网关调用成功率实际为 3/4。Harness 已将模型重试强制为 0 并保留失败样本。
本批还发现 Claude source 在请求 `max_tokens=2048` 时输出最高 13252 token；这属于候选
contract 不合规，不能被正确率掩盖。完整事实见
`docs/reports/livecodebench-contract-smoke-2026-08-15.md`。当前下一阻塞是让 new-api 在 VSR
选中供应商首包前失败时拥有跨候选 fallback，以及在标准渠道检测中对输出边界 fail closed。

2026-08-14 已启动执行型 Agent quality smoke。简单修复任务在 fixed-a、fixed-c 与 deterministic
Auto 上通过，fixed-d 稳定返回 502。正式矩阵因两个硬阻塞主动停止：`run_tests` 通过后旧
harness 多发一轮（已修），以及客户端取消未及时终止 upstream transport，观察到请求继续执行
3 分 39 秒且 usage 超过声明的 max output。详见
`docs/reports/agent-quality-smoke-2026-08-14.md`；修复取消传播和输出上限前不得恢复批量测评。

## 并行批次 B

Gate 2 后，B1、B2、B3 并行。

### B1. 性能与韧性

- [x] 非流式/SSE 阶梯压测，记录 TTFT、p50/p95/p99、吞吐和错误率。
- [x] 记录 CPU、内存、FD、连接池，并比较 Router off/正常/超时。
- [x] 在显式 `NEW_API_RUN_SOAK=1` 门禁下完成非流式与 SSE 各 1024 次、并发 16 的本地稳定性 soak，核对 request ID、evaluation/attempt/ledger/log/outbox、余额守恒和资源恢复。
- [x] 增加 Router circuit breaker、bulkhead、独立连接池和并发上限。
- [x] gateway process 覆盖约 70 KiB 输入的三协议投影，确认内容尾部不丢失；Claude Messages 保留 `max_tokens=32000`，Chat/Responses 保留公开 `131072` 输出上限，且不出现 8K 特例降级。
- [x] 约 70 KiB tool result 通过 Auto canonical 投影保持完整；relay scanner 已覆盖 128 KiB 单事件、1000 个连续 SSE chunk、慢上游 ping 和终态顺序。
- [x] 首包前取消与首包后中断均已覆盖，核对不换模、attempt、退款/结算和 consume log 边界。
- [ ] 在 RouterDC 运行栈验证 semantic view 的 bounded compression/完整性，并压测持续连接但不读取响应的慢客户端；该证据不能由 gateway fake Router 或已覆盖的断线取消代替。
- [ ] 定义容量 SLO、告警和自动回滚阈值。

RouterDC 源码位于独立仓库 `semantic-router/src/semantic-router`；本机关闭 CGO 后，
`pkg/config` 389 项和 `pkg/promptcompression` 101 项纯 Go 测试通过，但
`pkg/extproc` 与 native backend 测试因缺少
`nlp_binding`、`candle_semantic_router` 动态库无法链接。该环境阻塞只影响 RouterDC
运行栈证据，不影响 new-api 网关侧测试；需在已构建 native backend 的 RouterDC 环境复测。

2026-08-17 本地无付费 1/4/8/16 阶梯已复用 `client-e2e/runner` 与 `load-report`，每档
64 个请求、4 个独立用户/token，全部 64/64 成功且 request ID 唯一。fixture barrier 另行证明
实际并发达到各档目标；每个请求均核对唯一 succeeded supplier attempt、2 input + 2 output、
settled ledger `actual_quota=4`、唯一 consume log、outbox drain，以及用户/token 双余额守恒。
第二次复测的本地 p50/p95/p99 分别为 c1 6/7/7ms、c4 13/59/160ms、c8 19/125/208ms、
c16 56/276/473ms。该非流式证据仅代表 synthetic upstream 下的网关/SQLite/计费闭环；
不代表真实供应商延迟、容量、模型质量或生产吞吐，且未覆盖资源曲线与 soak，因此不关闭 B1。

同日补齐独立 SSE 1/4/8/16 阶梯，每档同样 64/64 成功并通过全部逐请求计费守恒；runner
现按协议强制终态，OpenAI Chat 缺 `[DONE]`、Anthropic 缺 `message_stop`、Responses 缺
`response.completed/response.done` 均失败。SSE 第二次 p50/p95/p99 分别为 c1 7/8/9ms、
c4 14/88/166ms、c8 47/145/168ms、c16 92/312/589ms；TTFT 分别为 c1 3/4/5ms、
c4 8/62/152ms、c8 25/135/162ms、c16 56/278/585ms。吞吐、CPU/内存/FD/连接池与 soak
仍未形成门禁，因此 B1 保持未完成。

随后在同一八档加入 gateway 子进程 250ms 资源采样与恢复门禁：记录 elapsed、requests/s、
CPU peak、RSS baseline/peak/post、FD/TCP baseline/peak/post；停压并完成账本/outbox 后，
FD/TCP 必须回落到基线加本档连接池上限以内。八档均通过，短跑吞吐为 86.84–134.02 req/s，
最高档 SSE 的 FD 为 46/64/47、TCP 为 20/37/21。Linux 使用 gopsutil 原生计数；当前 macOS
因旧版 gopsutil 未实现 NumFDs/Connections，使用限定 child PID 的 `lsof` 估算并显式标记。
CPU/RSS 尚无冻结阈值，因此仍只作描述性数据。

同一管理端点现以显式白名单输出主库、独立日志库、共享 Redis 和虚拟缓存 Redis 的连接池
快照，不暴露 DSN 或凭据。八档负载均在 baseline/peak/post 采样这些指标，并硬性要求主库
`WaitCount`/`WaitDuration` 不增长、停压后 `InUse=0`、虚拟缓存 Redis `Timeouts` 不增长；本地
SQLite + miniredis 矩阵全部通过。Router 对照另以相同 Chat 请求各运行 8 次：合法的 off
基线是单候选 `deterministic-v1`（多候选无 Router 会被配置校验拒绝），normal 是双候选
`vllm-semantic-router` accepted，timeout 是 Router 返回 504 后网关 503
`auto_router_unavailable` 且 supplier attempt 为 0。三组均为 8/8 合同通过、request ID 唯一、
连接与数据库池恢复。该对照证明控制流和 fail-closed 合同，不证明真实 Router 延迟或选择质量；
长上下文资源曲线、容量 SLO/告警和生产拓扑 soak 仍缺，因此 B1 整体未完成。

扩展本地 stability soak 已在同一 gateway process 完成：非流式与 SSE 各 1024 请求、并发 16，
两组均 1024/1024、request ID 唯一、evaluation/attempt/ledger/consume/outbox 守恒通过。非流式
p50/p95/p99 为 46/340/1104ms，SSE 总耗时为 59/527/1183ms、首包为 31/336/859ms；非流式
吞吐 125.88 req/s，SSE 100.49 req/s。最高 goroutine 99，post 42（SSE baseline 42），FD
40→57→40、TCP 13→29→13，DB `InUse=0` 且 wait 不增长，Redis timeout 不增长。该结果仍是
本地 SQLite/miniredis/synthetic upstream 稳定性证据，不替代生产节点拓扑 soak、真实供应商
容量或质量证据。

最终本地回归再次通过：根模块 `go test ./... -count=1` 覆盖 99 个包共 1,960 项，
`go test -race -tags=integration . -run '^TestGatewayProtocolMatrixWithExplicitAutoProcess$' -count=1`
覆盖 45 项 gateway process 合同，`relaykit` 在 `GOWORK=off` 下独立构建通过。EvalScope
36 项离线测试、`newapi-auto` smoke 规划和 45-run verifier preparation 均通过；preparation
按设计以退出码 3 保持 BLOCKED，`generation_invoked=false`，未消耗供应商额度。

TEI 已接入完整 fixture 数据面并完成同集对照：2 KiB 冷路由五次中位数 1277 ms，
比本地 Candle 单次基线 1784 ms 低约 28.4%；30 条冻结 holdout 两边均 30/30
接受，TEI route p50/p95/p99 为 198/232/245 ms，Candle 为 214/245/249 ms。
但逐请求选择只一致 26/30，四条分歧的打印 margin 均不超过 0.0003。当前 TEI
实测使用 4096-token auto-truncate 绕过 ARM64 内存边界，只是短请求诊断，不满足
32K semantic unit 或 256K 虚拟模型契约；完整结论见
`docs/reports/routerdc-tei-dataplane-comparison-2026-08-15.md`。

### B2. 会话、缓存和多实例

- [x] VSR Response Store 已切换为 Redis；Auto 使用 `user + virtual model` 的 HMAC scope 保存响应链，续接、读取和删除均校验所有权，缺失或跨租户状态不静默新建会话。
- [x] 隔离栈已实测 Responses 状态链：同一 `conversation_id` 跨 VSR/Envoy 重建后可继续，Redis 中间状态保留，错误 scope 返回 HTTP 400；RouterDC 在完整上下文中完成 `deepseekv4-flash → opus48 → deepseekv4-flash` 逐轮切模。
- [x] RouterDC exact embedding 已实现进程内 L1 + Redis L2；按 embedding revision、dimension 和 `user + virtual model` HMAC scope 隔离，不缓存 winner。冷 context ladder 路由 p50/p95 为 8549/126431ms；保留 Redis 重建 VSR 后为 6/11ms。Redis 实际停机时 turn ladder 仍 12/12 成功，路由 p50/p95 为 670/2125ms。
- [x] 三个客户端运行真实长会话并核对 cache_control 和账单。
  Gate C：Codex 10/50 轮真实 DeepSeek 闭环 PASS（分别 1 miss + 9 hits、1 miss + 49 hits）；OpenCode 10/50 轮 PASS，Chat 不请求缓存且审计明确为 zero/skipped；Claude Code 10 轮 PASS，10 个主请求为 1 miss + 9 hits，1 个额外辅助请求完整对齐 evaluation/ledger/supplier/consume。Codex 100 轮在第 67 轮因测试 token/供应商额度终止，不能视为通过。
  最新公开别名 `newapi-auto` 复测同样为三客户端各 10/10；Codex/Claude 冷热缓存与 OpenCode
  未请求缓存的合同均通过 session audit。该批仍是单一 DeepSeek 候选，不能量化切模影响。
- [ ] 量化模型切换对 cache hit、成本和 TTFT 的影响。
- [ ] 定义 managed-session 亲和、失效和 fallback。
- [x] 本地真实 Redis 的多 OS process、进程重启和 tenant isolation 已通过，Redis 不可用、AOF stop/start、client 重建也保持 fail closed/可恢复。
- [ ] 目标生产 Redis Sentinel/Cluster 的节点切换、故障转移和多实例不串租户仍待验证；本地证据不能替代 production topology 验收。
- [x] 无等价缓存/typed 语义时明确 ineligible，禁止静默删内容或误计费。
- [x] `previous_response_id` 跨协议通过 durable canonical history 重投影，provider 私有 handle 仅回放到 exact physical branch；三协议 continuation fixture 已覆盖。

### B3. 新评测数据与反事实执行

- [ ] 创建独立 calibration v2；冻结配置后创建 untouched holdout v2。
- [ ] 保存配置/数据 SHA、来源 revision 和唯一首跑结果。
- [ ] 检查 seed/calibration/holdout 重复、近重复和来源泄漏。
- [ ] Harness 增加交叉桶、coverage、confusion、ECE、Brier 和误路由成本。
- [ ] 同任务运行多个合格候选，记录真实成功、成本、延迟、工具和 schema。
- [ ] 用 EvalScope 执行 TEI/Candle 的四条分歧任务及完整冻结集候选，不以路由一致率或手工标签替代真实 outcome。
- [ ] acceptable set 基于执行证据和人工复核。
- [ ] 每个 intended bucket 至少 200 个隐私审核样本。
- [ ] tool loop、long context、cache sensitive、protocol conversion、failure 各至少 200。
- [ ] 候选比较样本量依据预先声明的 power calculation。
- [ ] 当前 14 条本地 Shadow 请求不作为代表性质量证据。

本轮门禁边界：EvalScope validate/plan 的 36 项测试通过，但 `newapi-auto` 评测仍为
`BLOCKED`，并明确记录 `generation_invoked=false`；没有把本地 deterministic、fake-upstream
或离线 verifier 结果写成真实 provider generation 或质量收益。客户端
offline runners、Compose 解析和 build check 已通过；frontend lint/format 的既有全库失败
不归因于本轮改动。

`newapi-auto-verifier-v1` 的零网络 preparation 已重新生成 45 个 planned runs，并继续以
五项证据 fail closed：独立数据 revision/sample IDs、fresh EvalScope reviews、匹配 routes、
四个固定候选的 fresh eligible profile，以及覆盖公开 contract 的 claimed-window capacity。
旧 HumanEval/MBPP baseline 可用于 calibration/regression，但 holdout policy 禁止把旧 reviews、
routes 或 scores 重命名为新的 verifier 证据。

同一旧 baseline 的零生成复算保持 HumanEval、MBPP 各 20/20 acceptable-set hit、regret 0；
当前 fixture-only RouterDC replay 也分别 20/20 匹配冻结选择，HumanEval 选择 DeepSeek 8 /
Opus 4.6 12，MBPP 选择 Opus 4.6 20，routing p95 为 2ms / 5ms。该结果只证明当前路由策略
未偏离 calibration baseline，不是独立 holdout，也不产生新的模型答案质量结论。

EvalScope HumanEval 五臂单样本 live wiring 已通过，且发现并修复了“答案可执行但 Claude
Chat 流终止/usage/结算失败”的假成功。修复后四个固定臂与 Auto 均 `acc=1`、usage
非零，Auto 本次实际选 Opus 4.6；单样本不作为质量结论。EvalScope 1.8.0 sandbox
退出泄漏也按官方主分支生命周期修复，复测无遗留容器。详见
`docs/reports/evalscope-live-smoke-and-claude-stream-fix-2026-08-15.md`。

2026-08-17 继续沿同一虚拟 contract 完成三协议四固定臂 12/12、五臂 HumanEval /
MBPP / LiveCodeBench 单题 wiring，以及 BFCL 单轮七 subset。BFCL 单轮 DeepSeek、
Sonnet 5、Opus 4.8、Opus 4.6、Semantic Auto 分别为 7/7、7/7、6/7、5/7、5/7；
Auto 实际选择 DeepSeek 4 次、Opus 4.8 3 次，证明会跨模型调度，但未证明质量收益。
Sonnet 5 multi-turn 全程 HTTP 200 而因工具策略不匹配得 0；DeepSeek multi-turn 因
4112-token 认证窗口小于 4123-4247-token 请求而正确 BLOCKED。详见
`docs/reports/evalscope-virtual-model-wiring-2026-08-17.md`。

## Gate 3：Semantic Router 发布验收

- [ ] curated、holdout v2、生产 Shadow 同时满足门槛。
- [ ] placeholder、unknown、invalid、unavailable 为 0。
- [ ] 排除明确取消后，接受率至少 99%；acceptable-set match 至少 80%。
- [ ] classifier p95 不超过 400 ms；每个目标桶有效样本至少 200。
- [ ] malformed 为 0、truncated=false、版本字段完整、硬违规为 0。
- [ ] 预先定义相对确定性基线的 non-inferiority margin，建议成功率下界不低于 -3pp。
- [ ] 预先定义成本、TTFT、p95/p99 和错误率目标。
- [ ] Holdout v1 的 93.3% 保持 FAIL，不得在其上降低 0.45 阈值。

任一证据缺失或样本不足即为 INCONCLUSIVE，不得算通过。

## Gate 4：Semantic 5% Canary

- [ ] Router 只能重排硬过滤后的候选；异常立即回退确定性顺序。
- [ ] 客户端收到任何输出后禁止换模型。
- [ ] 固定 5% token/group，保留确定性 control。
- [ ] 监控成功、工具/schema、重试、5xx、TTFT、延迟、成本和 cache hit。
- [ ] 配置并演练一键关闭和回滚。
- [ ] 未证明质量、成本或延迟收益时不得扩流。
- [ ] 后续 5% → 25% → 50% → 100%，每阶段重新过停止线。

## 依赖图

    Gate 0：安全 + 契约 + Harness
                    ↓
    Gate 1：可重复 HTTP 协议基线
                    ↓
    ┌───────────────┬───────────────┬───────────────┐
    │ A1 真实客户端 │ A2 效果与档案 │ A3 故障账务DB │
    └───────────────┴───────────────┴───────────────┘
                    ↓
    Gate 2：受限确定性 Auto（Router 仍为 Shadow）
                    ↓
    ┌───────────────┬───────────────┬───────────────┐
    │ B1 性能韧性   │ B2 会话缓存   │ B3 新评测数据 │
    └───────────────┴───────────────┴───────────────┘
                    ↓
    Gate 3：Semantic 发布验收
                    ↓
    Gate 4：5% Canary → 分阶段扩流

## 每批交付要求

- [ ] 代码与回归测试。
- [ ] 脱敏机器可读结果。
- [ ] 更新本 Checklist 和测试报告。
- [ ] 明确遗留 FAIL、BLOCKED、INCONCLUSIVE。
- [ ] 记录命令、版本、配置 hash 和数据 hash。
- [ ] 不提交凭据、真实 Prompt 或敏感工具输出。
