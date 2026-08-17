# RouterDC 跨实例 embedding 缓存实测

这次补的是 RouterDC 的计算缓存，不是答案缓存，也不是物理模型的 KV cache。每次请求仍然保留完整语义视图、重新计算候选分数并选模型；缓存只复用相同语义块已经生成的 embedding，最终 winner 从不写入缓存。

实现采用两层结构：进程内有界 L1 负责本实例热路径，Redis/Valkey L2 负责重启和多实例复用。L2 key 绑定独立 namespace、encoder revision、768 维表示、`user + virtual model` 的 HMAC scope 和内容摘要；value 使用定长 float32 二进制表示，TTL 为 30 天。不同租户不会复用由客户文本产生的 L1/L2 条目，切换 encoder revision 或维度也不会误读旧向量。可重建 embedding 使用独立的有界 `allkeys-lfu` Redis，VSR Responses 状态使用开启 AOF、`noeviction` 的 Redis，容量压力不会在两个数据等级之间传播。

Redis 是可重建缓存，不是 RouterDC 的正确性依赖。读失败时请求继续调用 embedding provider；写入在 embedding 结果已经交付给请求后进行，写失败只记录指标和告警。Redis 客户端使用 100ms 级连接、读写超时，避免缓存故障把请求挂住。

## 隔离栈结果

测试入口为 fixture-only `127.0.0.1:18999`，数据为 `agent-context-ladder.jsonl` 的 2/8/24/32/96KiB 完整上下文。所有请求都要求 fixture 标记、一个 completion token 和完整 VSR 决策头。

| 场景 | 接受率 | 路由 p50 | 路由 p95 | 端到端 p50 | 端到端 p95 |
| --- | ---: | ---: | ---: | ---: | ---: |
| L1/L2 全冷 | 5/5 | 8549ms | 126431ms | 8553ms | 126457ms |
| 写入 L2 后重建 VSR，L1 为空 | 5/5 | 6ms | 11ms | 14ms | 54ms |

冷阶段共产生 10 个 exact semantic-chunk 条目。重建 Semantic Router、fixture、Envoy 和 ingress 时 Redis 未重建；第二轮仍 5/5 选择 `opus48`，证明结果来自跨进程 L2，而不是旧进程 L1。

真实停止 Redis 后运行 12 条 agent turn ladder，结果为 12/12 接受，路由 p50/p95 为 670/2125ms，候选分布为 `opus48` 11 次、`opus46` 1 次。它证明缓存故障不会把 Auto 虚拟模型变成不可用；延迟恢复到现场 embedding 路径，符合 fail-open 设计。

这组数据验证了缓存的正确边界和跨重启收益，但不等于路由质量结论。`opus48` 在 context ladder 全选中只描述当前 RouterDC 行为；模型选择优劣仍需要 EvalScope 让候选真实执行，并以测试、工具调用和 Agent 任务结果评分。

下一步仍需测生产容量下的 L2 命中率；更大的性能瓶颈是全冷 96KiB embedding 推理，应该继续用 TEI/等价成熟推理后端做向量和路由质量等价评测，而不是在缓存层保存 winner。

## 双副本 cold burst

随后增加了共享 Redis、独立 VSR/fixture/Envoy 的双副本隔离栈。修复前把同一个全冷 2KiB 请求同时发送到两个副本，两个副本分别执行约 1719ms 和 1734ms 的 embedding，确认 L2 只能服务后续请求，首次并发仍存在 cache stampede。

当前实现使用 Redis `SET NX` 有租约锁按确定性的 embedding batch digest 协调跨实例 cold miss。锁使用随机 owner token，释放时通过 compare-and-delete Lua 保证不会删除其他实例的新租约；等待采用 20ms 到 250ms 的有界退避，最多 5 秒。等待超时、Redis 错误或锁异常均回到本实例计算，租约本身 5 分钟自动失效，因此协调层不能把虚拟模型变成硬依赖。

同样的双副本冷请求复测结果为 2/2 接受：owner 路由耗时 1840ms，记录两次实际 chunk embedding；follower 路由耗时 2067ms，实际 embedding count 为 0，并记录两次 `l2_shared`。也就是说第二份 CPU embedding 被消除，代价是 follower 多约 227ms 的 Redis 轮询尾延迟。

真实停止 Redis 后发送新的冷请求仍 1/1 接受，路由耗时 566ms。把一个 768 维缓存 value 改成非法三字节数据、重建 VSR 后，请求仍 1/1 接受；RouterDC 忽略损坏 value、只重算缺失的短 chunk，并把该条目恢复为 3072 字节。

选择包的完整单元测试和 `go test -race ./pkg/selection` 均通过。

最后现场杀死了正在计算 2KiB cold miss 的 owner。owner 请求在 893ms 失败；follower 没有等待 5 分钟租约自然过期，而是在 5 秒协调等待上限后自行计算，6803ms 完成并 1/1 接受。此时 Redis 中仍保留原 owner 的租约，TTL 实测剩余 276 秒；follower 已发布可重建向量，因此紧接着的同请求绕过陈旧租约，路由耗时 4ms、端到端 46ms。这个结果验证了 owner crash 不会长期阻断虚拟模型，同时也明确了取舍：当一次冷 embedding 超过 5 秒时，健康但较慢的 owner 与 follower 可能重复计算，以有限浪费换取有界可用性。

容量隔离也完成了现场验证：先产生两个真实 embedding 条目，再把专用 embedding Redis 临时压到 2MiB 并写入 5000 个 4KiB 条目，共触发 4857 次 LFU eviction，两个真实条目均被淘汰。此时独立 Responses Redis 中的哨兵值仍完整，策略仍为 `noeviction`。重建 VSR 清空 L1 后，同一请求在 1731ms 内重新计算并 1/1 接受，两个 embedding 条目重新出现；说明容量淘汰只损失命中率，不损失会话状态或虚拟模型可用性。
