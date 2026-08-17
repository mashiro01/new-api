# EvalScope 公开基准评测入口调研

日期：2026-08-15

## 结论

虚拟模型的对比测试应直接采用 EvalScope 的公开数据集、官方适配器和性能采集能力，不再用团队自拟样本作为质量结论。自有样本仍适合保护网关契约回归，但不能替代公开基准。

当前入口固定 EvalScope 1.8.0 和 Python 3.12，让四个固定候选与 `coding-auto-eval` 运行完全相同的配置。质量、工具协议、Agent 成功率、延迟、吞吐、缓存 token 和成本采用同一结果结构保存；原始报告同时保留，避免归一化过程丢失证据。Python 3.12 同时满足 TerminalBench 的下限，并避免 BFCL 固定依赖在 Python 3.14 上无 wheel 的问题。

## 为什么选择这些能力

EvalScope 官方项目已经把模型评测、性能压测和 Agent 评测放在一个工具链内。1.8.0 文档与项目说明包含 OpenAI-compatible API、AgentLoop/外部 Agent、执行沙箱、TTFT、TPOT 和请求吞吐采集，适合从客户实际调用的网关外层做端到端验证，而不是只测 RouterDC 分类器。[EvalScope 官方仓库](https://github.com/modelscope/evalscope)

编码正确性先采用 HumanEval、MBPP 和 LiveCodeBench。它们提供公开题目与可执行判定，能减少主观标签。工具调用采用 BFCL v4；官方适配要求 `bfcl_v4` 数据集、固定的 BFCL evaluator 版本以及 `is_fc_model: true`，并覆盖单函数、多函数、并行调用、无关工具和多轮缺失函数/参数等情况。[EvalScope BFCL v4 官方文档](https://evalscope.readthedocs.io/en/v1.8.0/third_party/bfcl_v4.html)

BFCL 的 web-search 和 memory 子集依赖额外在线服务或运行条件，因此不放进基础矩阵；基础矩阵只使用可重复的原生函数调用与多轮子集。历史 BFCL v3 文档也明确采用可执行函数调用判定，说明 `acc` 不是文本相似度代理指标。[EvalScope BFCL v3 官方文档](https://evalscope.readthedocs.io/en/v1.6.0/benchmarks/bfcl_v3.html)

完整 Agent 层采用 SWE-bench Verified Mini Agentic 和 TerminalBench 2.1。它们需要 Docker，成本和运行时间显著高于代码题，因此保留 smoke/formal 两种采样规模，但仍属于同一持续迭代版本，不建立 v1/v2 并行产品线。

性能层使用 EvalScope Perf。官方参数实现支持随机与多轮数据集、不同并发、tokenizer 路径、固定 seed 与 `dataset_offset`；EvalScope 本身还通过移动 offset 避免非预期 KV 命中。因此缓存实验必须显式锁定相同 seed 和 offset，让 warm 阶段逐字重放 cold 阶段，而不是把“共享前缀”和“无共享前缀”误称为冷/热缓存。[EvalScope Perf 参数源码](https://github.com/modelscope/evalscope/blob/main/evalscope/perf/arguments.py)

## 评测边界

- EvalScope 报告端到端答案质量、Agent 工具行为和性能，不代替 RouterDC 的路由标签一致性评测。
- 冷阶段表示一组请求的第一次发送，热阶段表示紧随其后的精确重放；未宣称能清空商业上游的物理缓存。
- tokenizer 生成的随机长度是压测输入，不是虚拟模型 256k 契约的权威 token 计数。
- 成本必须同时保留 token 用量和当次价格快照。上游没有返回的 cache/reasoning 字段保持 `null`，不自行估算成零。
- 所有模型只使用公开别名，API key 仅从环境变量注入，命令、manifest 与日志配置不得保存真实 key。

## 落地文件

- `eval/evalscope/suite.json`：唯一的候选、公开数据集、smoke/formal 规模和冷/热定义。
- `eval/evalscope/runner.py`：验证、生成完全一致的对比矩阵、执行并维护私有 manifest。
- `eval/evalscope/result.schema.json`：正确性、工具协议、Agent、性能、缓存与成本的统一结果契约。
- `eval/evalscope/test_runner.py`：无网络、无密钥的配置与 dry-run 回归测试。
