# Claude Code 2.1.220 本地 E2E 503 诊断

日期：2026-08-13  
结论：runner 配置缺少 Claude Code gateway 模式开关；不是已观察到的 new-api Messages 协议错误。

## 症状与最小复现

最小场景仅包含一个 synthetic 文本 prompt，关闭全部工具，使用
`stream-json`，目标为本地 `coding-auto`：

- 45 秒内只有一个 `system/init` 和 7 个 `system/api_retry`；
- 所有 retry 的 `error_status` 均为 503，`max_retries` 为 10；
- 没有 assistant 或 result 事件，stderr 为空；
- 6 秒短跑可稳定复现 4 次 retry，因此无需长跑判断失败。

上述统计仅来自事件类型、状态码和计数。原始事件、错误字符串和
transcript 均位于临时目录，并在进程退出时销毁。

## 区分性证据

1. 使用相同低额度测试 token 直接请求本地 `/v1/messages`，HTTP 200，返回
   Anthropic `message` envelope、公开模型 `coding-auto`、assistant content 和
   usage。这排除了“该 token 或最小 Messages 请求必然失败”。
2. 本机 Claude Code 2.1.220 可执行文件明确包含三个相关变量：
   `ANTHROPIC_BASE_URL`、`ANTHROPIC_AUTH_TOKEN`、`CLAUDE_CODE_USE_GATEWAY`，并含有
   “gateway 开关已设置但 base URL 或 auth token 缺失时忽略”的诊断分支。
3. 保持 prompt、CLI 参数、base URL、token 与 settings 不变，只增加
   `CLAUDE_CODE_USE_GATEWAY=1`：调用约 6.4 秒正常退出，产生 2 个 assistant
   事件和 1 个 subtype=`success` 的 result，API retry 为 0。
4. 单独把 `ANTHROPIC_AUTH_TOKEN` 换成 `ANTHROPIC_API_KEY` 并不能消除 503。
   因此认证变量名称不是本次根因。

## Root cause

runner 设置了自定义 `ANTHROPIC_BASE_URL` 和 `ANTHROPIC_AUTH_TOKEN`，但未设置
Claude Code 2.1.220 的 `CLAUDE_CODE_USE_GATEWAY=1`。客户端没有按预期进入自定义
gateway 模式，内部调用产生可重试 503。加入 gateway 开关是使相同调用成功的
唯一变量。

## 修复与防回归

- runner 在隔离子进程中导出 `CLAUDE_CODE_USE_GATEWAY=1`；
- 新增伪 Claude CLI 离线测试，精确断言 gateway 开关、base URL、auth token
  均被注入，且 ambient API key/OAuth token 已清除；
- runner 摘要新增 timeout、result subtype、turn count、retry count、retry HTTP
  status 和粗粒度 retry class；不保留错误字符串或 result 文本；
- live runner 增加默认 90 秒硬超时，避免 10 次指数退避无限占用测试任务。

## 验证边界

已证明最小文本 `stream-json` 路径恢复。工具闭环、编辑、命令、并行工具、多轮、
resume、缓存和取消仍需按主 checklist 分别执行，不能由本次最小成功外推为通过。

## Gateway fix 后偶发客户端超时诊断

### 有区分度实验

只执行了一次 Claude Code 最小调用和一次直接 SSE 请求：

1. Claude Code `text + stream-json`，20 秒上限：6 秒正常退出，10 个安全事件，
   2 个 assistant 事件、1 个 success result、1 turn、0 API retry。该运行新增的
   gateway consume log 为 stream 请求，`use_time=6`、`request_attempts=1`，attempt
   为 Claude native 模式、`failure_scope=none`，`stream_status.status=ok`、
   `stream_status.end_reason=eof`。
2. 相同 endpoint/token 的直接 Anthropic SSE：HTTP 200；有且仅有一个
   `message_start`、一个 `message_delta` 和一个 `message_stop`，最后事件为
   `message_stop`。对应 gateway log 同样为 stream、`use_time=6`、单 attempt、
   failure scope 为 none、stream status 为 ok/eof。

两次实验均只统计事件名称、次数、耗时和状态；未持久化或输出响应文本、错误文本、
凭据或物理模型。

### 判断

本轮未复现“consume 成功但客户端超时”，因此不能声称已有新的唯一 root cause。
现有证据排除了稳定存在的两种问题：

- runner 不会在已收到 success result 后继续等待；成功 result 出现后进程立即正常退出；
- 当前 native Anthropic SSE 路径会输出唯一且位于尾部的 `message_stop`，随后正常 EOF。

90 秒 wrapper 只是外层硬上限，没有自行解释偶发超时。现有历史 gateway 日志中可见
一次 stream 请求 `use_time=34`，仍显著小于 90 秒。故不应通过盲目增大 timeout 掩盖
问题。

### 尚缺的产品观测 seam

Claude Code 的公开 stream-json 事件不包含 gateway request ID，runner 只能用“运行前后
新增日志”近似关联；并发时这不可靠。要精确诊断下一次偶发超时，需要 new-api 提供一个
不泄漏物理模型的公开 correlation ID（响应 header 或安全事件字段），并在同一 ID 下记录：

- HTTP response status、首字节时间和 handler 返回时间；
- 是否写出 `message_stop`、最后一次 flush 是否成功、客户端断开时间；
- request attempt 数、每次 failure scope、是否在输出后重试；
- consume log 写入时间与 SSE handler 完成时间。

在获得失败样本的精确 correlation ID 前，本问题状态为 **INCONCLUSIVE**；不建议修改
产品 SSE 代码或延长 runner timeout。

## 安全 correlation 与 terminal 可观测性闭环

后续审计确认服务原本已经由最外层 middleware 无条件生成并返回
`X-Oneapi-Request-Id`，不会采用客户端提供的同名值；上游返回的同名 header 也会被
拦截，不能覆盖本地 ID。因此没有新增第二套 correlation header 或 ID 机制。本次只补齐
内部 terminal 可观测性：

- Claude native SSE 在处理 `message_stop` 时记录 `terminal_event`、
  `terminal_flush_attempted`、`terminal_flush_succeeded` 和 `handler_returned`。字段只含固定事件名与布尔值，
  随现有 `stream_status` 进入 consume log，不包含 prompt、响应正文、凭据或物理模型。

现有测试和实现已覆盖服务端生成及返回 request ID、上游同名 header 不覆盖本地 ID。
此次新增测试覆盖成功 `message_stop` flush、客户端 context 已取消时的失败 flush，以及
consume log 的非文本 terminal metadata。

HTTP 客户端可按响应中的 `X-Oneapi-Request-Id` 精确查询同一 gateway log，再联合查看
`request_attempts`、`stream_status.end_reason` 和 terminal flush 三个边界。consume log 存在
代表 relay 已返回计费路径；`terminal_flush_succeeded=true` 则进一步证明终止事件已交给
HTTP writer。它不等价于客户端已经从网络读取该事件，客户端断连仍由
`end_reason=client_gone` 区分。

Claude Code 2.1.220 的 `--output-format=stream-json` 事件目前不公开该 HTTP response
header，因此 runner 无法从 CLI 事件直接持久化 request ID；这属于客户端观测 seam，
不能通过新增一个服务端 header 保证解决。抓取 HTTP 层时应读取既有
`X-Oneapi-Request-Id`，不要信任客户端自行提交的 correlation 值。
