# EvalScope 1.8.0 CLI 兼容性验证

日期：2026-08-15

## 范围与结果

本次只验证依赖解析、官方 CLI、benchmark registry、参数解析和配置对象构造。没有提供 API key，没有下载 benchmark 数据、构建 Docker 镜像、发送模型请求或运行评分。

修正后三类入口均通过：45 条 smoke 命令通过官方 argparse；其中 30 条 `eval` 命令通过 `TaskConfig.from_args`，25 条 formal `perf` 命令通过 `Arguments.from_args`。EvalScope 固定为 1.8.0，运行 Python 固定为 3.12。

## 原始命令与结果摘要

```bash
uv run --with evalscope==1.8.0 evalscope --help
uv run --with evalscope==1.8.0 evalscope eval --help
uv run --with evalscope==1.8.0 evalscope perf --help
uv run --with evalscope==1.8.0 evalscope benchmark-info --list --format json
```

结果：全部退出码为 0；CLI 报告版本 `evalscope 1.8.0`。`eval` 原生接受 `--dataset-args`、`--generation-config`、`--collect-perf`、`--sandbox`、`--seed` 和 OpenAI-compatible URL；`perf` 原生接受本套件使用的 random/random_multi_turn、prompt/prefix 长度、dataset offset、并发、请求数、stream 和 tokenizer 参数。

```bash
uv run --python 3.12 --with 'evalscope[sandbox]==1.8.0' python -c '<parse generated HumanEval/MBPP/LiveCodeBench TaskConfig>'
uv run --python 3.12 --with evalscope==1.8.0 --with bfcl-eval==2025.10.27.1 python -c '<parse generated BFCL v4 TaskConfig>'
uv run --python 3.12 --with 'evalscope[swe_bench]==1.8.0' python -c '<parse generated SWE Agentic TaskConfig>'
uv run --python 3.12 --with 'evalscope[terminal_bench]==1.8.0' python -c '<parse generated TerminalBench TaskConfig>'
uv run --python 3.12 --with evalscope==1.8.0 python -c '<parse generated formal Perf Arguments>'
```

结果依次为 15、5、5、5 个 `TaskConfig` 和 25 个 `Arguments` 构造成功。各依赖组单独解析成功。BFCL 与 TerminalBench 的依赖彼此冲突，但 runner 为每个 benchmark 建立独立 `uv run --with ...` 环境，因此不会组合这两个 extra。

```bash
AUTO_EVAL_API_KEY=dummy uv run --python 3.12 --with 'evalscope[sandbox]==1.8.0' python eval/evalscope/secure_cli.py eval --help
AUTO_EVAL_API_KEY=dummy uv run --python 3.12 --with evalscope==1.8.0 python eval/evalscope/secure_cli.py perf --help
```

结果：两个安全包装路径均退出码为 0，说明环境变量密钥注入不会破坏官方 CLI；这里只使用字面量 `dummy`，未使用真实凭据。

Registry 中确认存在：`humaneval`、`mbpp`、`live_code_bench`、`bfcl_v4`、`swe_bench_verified_mini_agentic`、`terminal_bench_v2_1`。官方 metadata 给出的这些 benchmark 指标均为 `acc`，suite 已与其统一。

## 验证中发现并修正的问题

1. 初始 runner 跟随本机 Python 3.14。`bfcl-eval==2025.10.27.1` 固定的 `faiss-cpu==1.11.0` 没有 CPython 3.14 wheel，依赖无解；TerminalBench 又要求 Python 3.12 及以上。现在 suite 和命令统一固定 Python 3.12。
2. 仅安装基础 `evalscope` 时，含 `--sandbox` 的 TaskConfig 会因缺少 `ms_enclave` 直接失败。HumanEval、MBPP、LiveCodeBench 现在显式安装 `evalscope[sandbox]==1.8.0`。
3. 原 TerminalBench 配置中的 `terminus2_kwargs.proactive_summarization_threshold` 依赖本地隐藏补丁，不属于 1.8.0 官方 registry 参数。已删除，保留官方支持的 `environment_type=docker`、`agent_name=terminus-2` 和 `max_turns=200`。
4. SWE Agentic 已从文本 `backticks` 动作协议改为官方 `toolcall`，让测试真正覆盖虚拟模型的工具调用与协议转换。
5. HumanEval、MBPP、LiveCodeBench 和 SWE Agentic 的声明指标已从非官方别名改为 registry 中的 `acc`。
6. BFCL 的 `is_fc_model` 属于 benchmark `extra_params`，不是 `dataset_args` 顶层字段；已按官方 metadata 修正嵌套位置。

## 尚未验证的内容

数据集下载权限、Docker/Harbor 镜像、真实网关鉴权、模型输出、执行评分和缓存命中只能在 live smoke 中验证。本报告不能替代 live 结果；它只证明当前 runner 命令能被指定版本的官方依赖解析和接受。
