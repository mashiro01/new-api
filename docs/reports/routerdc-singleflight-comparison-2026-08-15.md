# RouterDC singleflight 现场对比 — 2026-08-15

## 结论

当前单线 RouterDC 加入 chunk embedding singleflight 后，在完全隔离的
routing-only 栈中通过了真实数据面复测：

- 两个相同 cold key 同时到达时，RouterDC header 为 **178ms / 177ms**，
  端到端为 **184.960ms / 185.157ms**；冻结基线分别为 313ms / 316ms
  和 323.1ms / 329.4ms；
- 8 个相同 cold key 并发只增加约 **0.58 CPU 秒**，8 个不同 cold key
  并发增加约 **3.33 CPU 秒**。在这次同进程相邻对照中，相同 key 的
  CPU 增量少约 **82.6%**；
- exact warm 连续三次 RouterDC header 均为 **1ms**，端到端为
  10.650–12.020ms；
- 20 个固定 seed 全部 accepted，RouterDC p50/p95 为 **183ms / 288ms**，
  选择分布仍为 `opus48` 13、`deepseekv4-flash` 6、`opus46` 1、
  `sonnet5` 0，与冻结基线完全一致；
- 四个候选身份都通过单独语义探针实际被 RouterDC 选中，fixture 收到的
  provider model ID 分别为 `claude-opus-4-8`、`claude-sonnet-5`、
  `claude-opus-4-6`、`deepseek-v4-flash`。

这说明 singleflight 已经消除了同一进程内并发相同 chunk 的重复 embedding
计算，同时没有改变固定 seed 的选择结果。它没有解决不断追加且尚未形成稳定
chunk 的长 Agent 上下文增长问题，下一层仍需单独优化和测量。

## 隔离边界

本次没有连接 live new-api、数据库或真实模型供应商，也没有读取或传递真实
密钥。使用的是独立的
`deploy/semantic-router/fixture-only/docker-compose.yml`：

- 四个候选 backend 全部固定为 `http://127.0.0.1:18056/v1`；
- Envoy inference upstream 也只指向 `127.0.0.1:18056`；
- VSR、Envoy 和 fixture 共用 network namespace，fixture 只监听 loopback；
- VSR 所在 `fixture-runtime` 网络的 Docker `internal` 标志现场确认为
  `true`，没有网关；
- 宿主 `127.0.0.1:18999` 通过一个没有 provider 配置和密钥的固定 TCP
  ingress 接入。该入口不进入 VSR 的 network namespace，并以只读文件系统、
  `cap_drop: ALL` 和 `no-new-privileges` 运行；
- 每个成功 fixture 响应都带 `X-Fixture-Only: true`。

最初尝试直接从 internal 网络发布宿主端口时，容器虽然健康，但 Docker 没有
提供宿主可达的端口，`curl` 返回 `connection refused`。因此加入了上述固定
TCP ingress；VSR、Envoy 和 fixture 的无外连边界没有改变。

公开 mmBERT 模型从已经运行的 `new-api_semantic_router_models` volume 只读
复制到专用 `new-api-routerdc-fixture-only_fixture_only_models` volume，共约
689MiB。没有重复下载模型，测试完成后保留该独立 volume。

## 被测产物

| 项目 | 值 |
|---|---|
| 仓库 HEAD | `e56e502a568e0ea2b8a3e96d4a0f30efb3bbf816`，工作树包含本轮未提交改动 |
| VSR 上游 commit | `dcfe31d59a3211c3eae09737c779de09d7af921d` |
| router binary SHA-256 | `e5e75452ca6bbb5fb0b3d800bb68c17d8e834ad3021f6a4c76491b0085d9132a` |
| fixture config SHA-256 | `a028c0cd78c2eea3494737a4e47d07b49cc1397decebaf1ac09f5ad6c6653bbf` |
| fixture Envoy SHA-256 | `3f1eaf652ea3d868b2879abaff2d51276651dc6ceaa29a8f9103be51200274b2` |
| singleflight patch SHA-256 | `0ab163ef811a2d3984406d3cb8f8b6191848f9a9bff01cc845b5eabd77b5fcff` |
| Dockerfile SHA-256 | `665014a54a75780da71dec49747ea5546ee3e4e858126f4e1dcb1765a9d86c9a` |
| fixture compose SHA-256 | `37a1d40a7a2b6dca38a12d6da3695aba29da70aed875bd3c936389aabc83b809` |
| seed SHA-256 | `2c4773f304f752689c55e1cf8864e53f11a786d4b687c09a8a70af58ba26daf1` |
| VSR image ID | `sha256:0842794a9b5d95376da8067c4f0fd4fc470c886694217714332512f702864a78` |

镜像构建执行了 Dockerfile 中包括 `0007-router-dc-singleflight.patch` 在内的
全部补丁，并通过镜像内 `pkg/selection`、`pkg/extproc`、`pkg/responseapi`
测试后生成 router 二进制。

## 数据面探针

首次宿主数据面探针返回 HTTP 200：

```text
x-fixture-only: true
x-vsr-selected-recipe: coding-agent-auto
x-vsr-selected-decision: coding-agent-auto
x-vsr-selected-algorithm: router_dc
x-vsr-selected-model: deepseekv4-flash
x-vsr-routing-latency-ms: 109
completion_tokens: 1
```

随后用贴近四张 model card 的独立输入逐个验证候选：

| VSR identity | fixture response model |
|---|---|
| `opus48` | `claude-opus-4-8` |
| `sonnet5` | `claude-sonnet-5` |
| `opus46` | `claude-opus-4-6` |
| `deepseekv4-flash` | `deepseek-v4-flash` |

这验证的是候选身份、RouterDC 选择和 provider ID 映射，不是四个真实模型的
协议或输出质量。

## 相同 cold key 双并发

两个请求使用完全相同、此前未出现的 marker，同时发往 18999：

| 样本 | RouterDC header | 端到端 |
|---|---:|---:|
| A | 178ms | 184.960ms |
| B | 177ms | 185.157ms |

冻结基线：

| 样本 | RouterDC header | 端到端 |
|---|---:|---:|
| A | 313ms | 323.1ms |
| B | 316ms | 329.4ms |

均值对比中 RouterDC header 下降约 **43.6%**，端到端下降约 **43.3%**。
冻结基线经过 new-api fixture channel，而本次使用更严格的直接 fixture-only
路径，所以端到端只能作为方向性对比；RouterDC header 更接近算法层对比，
但仍受到不同进程启动、CPU 调度和模型常驻状态影响。

双请求延迟相近本身只能说明 waiter 与 leader 同时完成，不能单独证明只计算
了一次。`0007` 的 32 goroutine 单元测试精确断言 embedding function 只调用
一次；下面的现场 CPU 对照补充证明运行数据面确实共享了计算。

## 8 路 CPU 对照

测试前进程指标：

```text
process_cpu_seconds_total 22.26
process_resident_memory_bytes 1,641,254,912
```

8 个相同 cold key 并发：

```text
RouterDC header: 197–201ms
端到端: 210.512–218.738ms
process_cpu_seconds_total: 22.84（增量 0.58s）
process_resident_memory_bytes: 1,652,293,632
```

紧接着 8 个不同 cold key 并发：

```text
RouterDC header: 444–475ms
端到端: 451.426–481.098ms
process_cpu_seconds_total: 26.17（增量 3.33s）
process_resident_memory_bytes: 1,686,114,304
```

相同 key 的 CPU 增量约为不同 key 的 17.4%。两组输入文本不完全相同，且没有
固定容器 CPU quota，因此不能把该比例当作稳定吞吐承诺；但差距足够大，并且
与单元测试的一次 embedding 调用断言一致，可以确认现场 singleflight 生效。

负载中的一次 Docker stats 采样为 CPU **278.05%**、内存 **1.548GiB**、
27 PIDs；空闲初始采样为 CPU 0%、1.529GiB、27 PIDs。上述并发对照结束后的空闲
采样为 CPU 0.02%、1.584GiB、35 PIDs。Docker stats 的 memory working set
与 Prometheus RSS 口径不同，不应直接相减。

## exact warm

对双并发请求的相同内容随后连续请求三次：

| 次数 | RouterDC header | 端到端 |
|---|---:|---:|
| 1 | 1ms | 10.650ms |
| 2 | 1ms | 11.219ms |
| 3 | 1ms | 12.020ms |

冻结基线 RouterDC header 为 0ms，端到端通常为 3.5–5.6ms。两者都证明 exact
memo 命中后不再运行 embedding；本次额外的 TCP ingress 和不同数据面拓扑使
端到端绝对值不可直接判定为回归。后续若要把 warm E2E 作为门禁，应固定同一
fixture-only topology 重复采样 p95/p99。

## 20-case seed

| 指标 | 冻结基线 | 本次 |
|---|---:|---:|
| accepted | 20/20 | 20/20 |
| E2E p50 | 269ms | 190ms |
| E2E p95 | 312ms | 290ms |
| RouterDC p50 | 基线 evaluator 未保存 | 183ms |
| RouterDC p95 | 基线 evaluator 未保存 | 288ms |
| `opus48` | 13 | 13 |
| `deepseekv4-flash` | 6 | 6 |
| `opus46` | 1 | 1 |
| `sonnet5` | 0 | 0 |

本次额外记录 E2E p99 347ms、RouterDC p99 345ms。E2E p50 相比冻结基线低
约 29.4%，p95 低约 7.1%，但由于 fixture 拓扑不同，只能辅助观察。真正关键
的不变式是：20/20 可用、全部 header 合法、候选分布逐项完全一致。

seed 没有 execution-eval winner 标签，因此仍然不能计算模型选择准确率，也不
能从 13/6/1/0 分布得出回答质量结论。

## turn ladder

固定的四轮 billing 轨迹与八轮 cache diagnosis 轨迹共 12 个逐步增长请求，
全部通过 `-require-fixture-only`：

| 指标 | 结果 |
|---|---:|
| accepted | 12/12 |
| RouterDC p50 | 561ms |
| RouterDC p95 | 2058ms |
| E2E p50 | 562ms |
| E2E p95 | 2060ms |
| 选择 | `opus48` 12/12 |

这组结果确认 singleflight 对同时出现的相同 cold key 有效，但不会帮助单条 Agent
轨迹每轮追加后产生的新内容。p95 已超过普通请求 1 秒和长请求 2 秒的目标边缘，
下一层必须处理追加上下文的增量计算。

## context ladder

第一次 2/8/24/32/96KiB ladder 与 turn ladder 同时运行，结果为 3/5 accepted、
24KiB 和 96KiB 在 30 秒 client gate 超时。该次运行还存在一个重要污染：超时
后的 native embedding 可能继续占用 CPU，而后续 case 又共享相同进程 cache，
所以那次 32KiB 的 24.174 秒不能当成干净曲线。

随后每档重启 VSR、重启共享 namespace 的 Envoy/fixture，并等待真实数据面探针
成功后，单独复测前三档：

| 输入体积 | accepted | RouterDC header | E2E |
|---|---:|---:|---:|
| 2KiB | 1/1 | 1708ms | 1711ms |
| 8KiB | 1/1 | 8177ms | 8180ms |
| 24KiB | 1/1 | 43154ms | 43178ms |

24KiB 已经需要 43 秒，明显不满足商业 API 路由预算。96KiB 在原 30 秒 gate 下
失败；32KiB 没有得到无污染结果。接近虚拟模型 256k context 的输入本轮没有
继续硬跑，也没有伪造外推值：当前 24KiB 字节输入就已经暴露阻断性问题，应该
先优化追加/长上下文路径，再扩展可靠测量边界。

这里的 KiB 是 JSONL fixture 中消息内容的字节量，不等于 tokenizer 的 token
数量，更不能把 96KiB 字节声称为 96k token 或 256k contract 验收。

## 相同 cold key 并发阶梯

每一档使用一个从未出现过的新 marker，档内所有请求语义内容完全相同，并通过
evaluator 的 `-concurrency` 和 `-require-fixture-only` 执行：

| 并发 | accepted | RouterDC p50 | RouterDC p95 | E2E p50 | E2E p95 |
|---:|---:|---:|---:|---:|---:|
| 1 | 1/1 | 177ms | 177ms | 245ms | 245ms |
| 4 | 4/4 | 176ms | 176ms | 180ms | 180ms |
| 8 | 8/8 | 176ms | 177ms | 180ms | 180ms |
| 16 | 16/16 | 176ms | 178ms | 184ms | 1009ms |
| 32 | 32/32 | 184ms | 189ms | 202ms | 1020ms |

RouterDC p95 到 32 并发仍只有 189ms，说明 waiter 共用 leader 结果。随后分层
排查确认 16/32 档约 1 秒的 E2E 尾延迟来自测试用 socat 的默认 listen backlog，
不是 RouterDC 或 Envoy；配置 `backlog=256` 后 32 并发 E2E p95 为 207ms。
详见 `routerdc-fixture-tail-investigation-2026-08-15.md`。上表保留原始值用于说明
为何需要冻结测试 topology，后续门禁应使用修复后的入口。

## 机器可读产物

现场身份、最终 hash、全部汇总指标、隔离声明和限制记录在
`docs/reports/data/routerdc-singleflight-2026-08-15/manifest.json`。同目录保存
seed、turn ladder、受污染 context ladder、独立 2/8/24KiB 和并发
1/4/8/16/32 的逐请求 JSONL。结果不包含 prompt、密钥或客户内容。

## 当前判断与下一步

singleflight 这一层可以保留：它直接减少相同 cold miss 的重复工作，固定 seed
选择没有变化，也没有引入 fallback 或第二条路由实现。

下一层应继续沿同一实现迭代，并在相同 fixture-only topology 上比较：

1. 增加 singleflight leader/waiter、memo hit/miss 和分段耗时指标，避免以后
   只能通过 CPU 差分推断；
2. 针对已经复现的 turn/context 增长，处理短于 24KiB 且每轮追加导致整段
   重算的问题；
3. 保留已修复的 fixture ingress backlog，并在固定 CPU quota 后重复
   cold/warm/并发 p50、p95、p99；
4. routing-only 性能门禁通过后，再用 EvalScope execution evaluation 判断
   Auto 相对固定候选的任务成功率和 routing regret。

这份报告只支持接受 singleflight 性能优化，不代表 RouterDC 已达到商业质量
和稳定性验收标准。
