# RouterDC fixture-only 1 秒尾延迟定位 — 2026-08-15

## 结论

16/32 路相同 cold key 中约 1 秒的端到端尾延迟来自 fixture-only 栈最外层
`socat TCP-LISTEN` 的默认 listen backlog，不来自 RouterDC、singleflight、
evaluator HTTP 连接池、Envoy、fixture handler 或 provider 转发。

把入口从：

```text
TCP-LISTEN:18999,fork,reuseaddr
```

改为：

```text
TCP-LISTEN:18999,fork,reuseaddr,backlog=256
```

后，宿主侧 32 路相同 cold key 的 E2E p95 从 **1265ms** 降至 **207ms**，
32/32 请求仍全部成功；RouterDC p95 为 **196ms**。该修改只扩大隔离测试入口
的 TCP accept queue，不改变 RouterDC 输入、选择算法、候选、Envoy ext_proc
或 fixture 响应语义。

## 触发症状

修复前的机器结果不是连续变慢，而是明显分成两组：

- 正常请求约 198–209ms，RouterDC header 约 184–190ms；
- 异常请求约 1019–1020ms，但 RouterDC header 和
  `x-vsr-upstream-response-headers-ms` 只有 0–2ms。

也就是说，异常请求在 VSR 真正看到它以后几乎立刻命中 memo 并返回；约 1 秒
发生在服务端计时开始以前。这个离散的 1 秒阶跃与并发 TCP SYN 没进入较小
listen queue、等待首次重传的形态一致。

## 排查边界

所有复现均使用 fixture-only 栈和 `-require-fixture-only`：

- 没有连接 new-api 或数据库；
- 没有读取、传递或打印真实密钥；
- 没有访问真实 provider；
- 每个成功响应都包含 `X-Fixture-Only: true`；
- 每组 32 并发使用新的 cold marker，组内请求内容完全相同。

测试完成后执行了 compose down，独立 mmBERT 模型 volume 保留。

## 分层 A/B

### 1. 原始宿主入口

宿主 evaluator → Docker published port → socat → Envoy → VSR → fixture：

| 指标 | 结果 |
|---|---:|
| accepted | 32/32 |
| RouterDC p50/p95/p99 | 178/181/183ms |
| E2E p50/p95/p99 | 196/1265/1265ms |

约 1 秒尾延迟稳定复现。

### 2. 同一个 evaluator 直接进入 network namespace

将同一 Linux evaluator 放入 semantic-router container network namespace，
直接请求 `127.0.0.1:8899`。这条路径绕过 Docker published port 和 socat，
但完整保留 Envoy、ext_proc、VSR、singleflight 和 Go fixture：

| 指标 | 结果 |
|---|---:|
| accepted | 32/32 |
| RouterDC p50/p95/p99 | 176/178/179ms |
| E2E p50/p95/p99 | 183/184/186ms |

1 秒阶跃消失。因此可以排除：

- evaluator worker 调度和 `http.Client` 本身；
- Envoy HTTP/1 request queue；
- ext_proc gRPC 和 RouterDC singleflight；
- fixture 的 Go `net/http` 并发处理；
- Envoy 到 fixture 的 upstream queue。

Go 默认 transport 的每 host idle connection 上限不是 active connection 上限；
更重要的是，同一个 evaluator 二进制和并发参数在直连路径下没有出现尾延迟，
所以没有必要通过修改 evaluator 连接池来掩盖问题。

### 3. socat 使用数字后端地址

保留 Docker published port 和 socat，只把后端从 Docker DNS 名
`semantic-router` 换成现场数字 IP：

| 指标 | 结果 |
|---|---:|
| accepted | 32/32 |
| RouterDC p50/p95/p99 | 169/172/173ms |
| E2E p50/p95/p99 | 176/1043/1043ms |

1 秒阶跃仍然存在，排除了 socat fork 后并发解析 Docker DNS 是主要原因。

### 4. 扩大 socat listen backlog

恢复可复现的 service name 后端，仅增加 `backlog=256`：

| 指标 | 结果 |
|---|---:|
| accepted | 32/32 |
| RouterDC p50/p95/p99 | 193/196/197ms |
| E2E p50/p95/p99 | 206/207/207ms |

同一配置的独立 16 路 cold marker 也为 16/16 accepted，RouterDC p95 192ms、
E2E p95 263ms，没有约 1 秒阶跃。

1 秒阶跃完全消失。修复后 E2E 与 RouterDC header 之间的 p95 差约 11ms，
属于这套隔离入口、Envoy 和固定 fixture 的正常开销数量级。

## 为什么是 backlog

`fork` 让 socat 能并发处理已经 accept 的连接，但不会自动把监听 socket 的
pending connection queue 调到足够大。32 个 evaluator worker 几乎同时创建
TCP 连接时，默认 backlog 不足，部分连接无法在第一轮握手进入队列；客户端
随后约 1 秒重传 SYN。等这些连接真正到达 Envoy/VSR 时，leader 已完成
embedding，因而它们记录的 RouterDC header 反而只有 0–2ms。

这同时解释了全部现场证据：

- 只有 16/32 档出现，1/4/8 基本不出现；
- 异常值集中在约 1 秒，不是平滑的 CPU 排队曲线；
- 异常请求内部 route/upstream header 极小；
- 绕过 socat 后消失；
- 数字后端地址不能修复；
- 只扩大 listener backlog 即可消除。

## 修改与风险

修改位于
`deploy/semantic-router/fixture-only/docker-compose.yml`，只影响 routing-only
测试入口。入口仍然：

- 不持有密钥或 provider 配置；
- 只读文件系统；
- `cap_drop: ALL`；
- `no-new-privileges`；
- 仅把宿主 loopback 18999 转发到 internal runtime network。

该修复不应直接复制成商业 API 的生产入口设计。生产数据面应使用正式 ingress
和明确的 accept queue、connection limit、keepalive、overload 与指标配置；
本轮只确保 fixture 测量不会被测试桥接器自身污染。

## 机器结果

逐请求结果保存在：

- `tail-socat-default-backlog.jsonl`：原始 service-name socat；
- `tail-socat-numeric-backend.jsonl`：数字后端地址对照；
- `tail-direct-envoy.jsonl`：namespace 内直连 Envoy；
- `tail-socat-backlog-256.jsonl`：修复后宿主入口。
- `tail-socat-backlog-256-concurrency-16.jsonl`：修复后 16 路复核。

它们位于
`docs/reports/data/routerdc-singleflight-2026-08-15/`，不包含 prompt 或密钥。

## 后续

修复后的 32 路 E2E p95 已不再有约 1 秒入口假象，因此下一轮可把注意力重新
放回真正的 RouterDC 问题：turn ladder p95 约 2 秒、8KiB 约 8 秒、24KiB
约 43 秒的上下文增长。后续并发门禁也必须保留入口 backlog 配置 hash，避免
测试拓扑变化再次污染算法结论。
