# RouterDC：mmBERT 32K 官方 ONNX 选项核查

> 核查日期：2026-08-15  
> 模型资产固定到 Hugging Face 提交 [`c544097d7603b10c546560e8be5d7fe0965a7909`](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka/commit/c544097d7603b10c546560e8be5d7fe0965a7909)；TEI 行为固定到 [`v1.9.3`](https://github.com/huggingface/text-embeddings-inference/releases/tag/v1.9.3)。本文只依据模型官方仓库、TEI 官方源码/文档和 ONNX Runtime 官方文档。

## 结论

官方仓库确实提供 layer-6、11、16、22 四个独立 ONNX 图，但 **TEI 1.9.3 不能用远程 `--model-id` 直接选择这些子目录**。TEI 的 Hub 下载器只识别仓库根目录的 `model.onnx*` 或 `onnx/model.onnx*`，而这些文件位于 `onnx/layer-N/`；ORT 后端加载时也只检查本地模型目录的 `model.onnx`，然后检查 `onnx/model.onnx`。[TEI 下载逻辑](https://github.com/huggingface/text-embeddings-inference/blob/v1.9.3/backends/src/lib.rs#L644-L737)；[ORT 路径选择](https://github.com/huggingface/text-embeddings-inference/blob/v1.9.3/backends/ort/src/lib.rs#L75-L135)

因此当前最小、可控的测试方式是：为每个层级准备一个本地模型目录，保留仓库根部的完整 tokenizer、Sentence Transformers pooling 配置和原始 `config.json`，再把所选层级的标准 `model.onnx` 与 `model.onnx.data` 成对放到该目录根部。启动参数的 `--model-id` 指向这个本地目录。不要直接把 `--model-id` 指向 `onnx/layer-N`，因为其中的 60/61 字节 `config.json` 只是层级说明，不是 TEI 所需的完整 Transformers 配置，而且没有 tokenizer。TEI 明确把 `--model-id` 定义为 Hub 模型 ID或包含完整 `save_pretrained(...)` 资产的本地目录，并从模型根目录读取 `config.json` 与 `tokenizer.json`。[TEI CLI](https://github.com/huggingface/text-embeddings-inference/blob/v1.9.3/router/src/main.rs#L15-L40)；[TEI 本地目录加载](https://github.com/huggingface/text-embeddings-inference/blob/v1.9.3/router/src/lib.rs#L71-L147)

TEI 1.9.3 ORT 后端只接受服务器 dtype `float32`，并按 `float32` 提取普通 embedding 输出；它没有选择 FP16/INT8 图或量化模式的参数。[TEI ORT dtype 与 session 创建](https://github.com/huggingface/text-embeddings-inference/blob/v1.9.3/backends/ort/src/lib.rs#L75-L135)；[TEI ORT 输出读取](https://github.com/huggingface/text-embeddings-inference/blob/v1.9.3/backends/ort/src/lib.rs#L421-L470)

实际门禁补充：固定提交的标准 layer-6 图将 `last_hidden_state` 声明为 FP16，TEI 的 ORT session 可以执行该图，但健康探针在 `try_extract_array::<f32>()` 处失败并报告 `Cannot extract Tensor<f32> from Tensor<f16>`。旧的 `model_fa_fp16.onnx` 带有 `com.ck:CKFlashAttention` 自定义算子，在 ARM CPU ORT 上则因算子未注册而拒绝加载。因此两类官方图都不能原样作为 TEI 1.9.3 ARM CPU 基线。当前验证通过的最小适配是在标准图输出端追加 ONNX 标准 `Cast(FLOAT)`，不改变权重和主体计算图；fixture 的 `patch_onnx_output_dtype.py` 会校验输入输出类型、唯一 producer 和最终 ONNX 图。

## 官方资产清单

精确字节数来自 Hugging Face 官方 Tree API 的[固定提交递归清单](https://huggingface.co/api/models/llm-semantic-router/mmbert-embed-32k-2d-matryoshka/tree/c544097d7603b10c546560e8be5d7fe0965a7909/onnx?recursive=true&expand=true)。表中的“标准组合大小”是 `model.onnx` 与 `model.onnx.data` 的精确字节和，不包含几十字节的层级说明文件。

| 层级 | 标准 ONNX 图 | 外部数据 | 标准组合大小 | 自包含 FA FP16 图 | 模型卡质量/用途 |
|---|---:|---:|---:|---:|---|
| 6 | [`model.onnx`](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka/blob/c544097d7603b10c546560e8be5d7fe0965a7909/onnx/layer-6/model.onnx) 601,903 B | [`model.onnx.data`](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka/blob/c544097d7603b10c546560e8be5d7fe0965a7909/onnx/layer-6/model.onnx.data) 453,443,584 B | 454,045,487 B / 454.045 MB / 433.012 MiB | [`model_fa_fp16.onnx`](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka/blob/c544097d7603b10c546560e8be5d7fe0965a7909/onnx/layer-6/model_fa_fp16.onnx) 453,826,351 B | 约 56%；低延迟路由/分类 |
| 11 | [`model.onnx`](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka/blob/c544097d7603b10c546560e8be5d7fe0965a7909/onnx/layer-11/model.onnx) 1,063,137 B | [`model.onnx.data`](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka/blob/c544097d7603b10c546560e8be5d7fe0965a7909/onnx/layer-11/model.onnx.data) 503,578,624 B | 504,641,761 B / 504.642 MB / 481.264 MiB | [`model_fa_fp16.onnx`](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka/blob/c544097d7603b10c546560e8be5d7fe0965a7909/onnx/layer-11/model_fa_fp16.onnx) 504,304,576 B | 约 75%；速度/质量折中 |
| 16 | [`model.onnx`](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka/blob/c544097d7603b10c546560e8be5d7fe0965a7909/onnx/layer-16/model.onnx) 1,525,769 B | [`model.onnx.data`](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka/blob/c544097d7603b10c546560e8be5d7fe0965a7909/onnx/layer-16/model.onnx.data) 553,713,664 B | 555,239,433 B / 555.239 MB / 529.518 MiB | [`model_fa_fp16.onnx`](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka/blob/c544097d7603b10c546560e8be5d7fe0965a7909/onnx/layer-16/model_fa_fp16.onnx) 554,783,765 B | 约 90%；接近完整质量 |
| 22 | [`model.onnx`](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka/blob/c544097d7603b10c546560e8be5d7fe0965a7909/onnx/layer-22/model.onnx) 2,081,135 B | [`model.onnx.data`](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka/blob/c544097d7603b10c546560e8be5d7fe0965a7909/onnx/layer-22/model.onnx.data) 613,941,248 B | 616,022,383 B / 616.022 MB / 587.485 MiB | [`model_fa_fp16.onnx`](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka/blob/c544097d7603b10c546560e8be5d7fe0965a7909/onnx/layer-22/model_fa_fp16.onnx) 615,358,965 B | 100%；完整质量 |

每个目录还有一个 [`config.json`](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka/blob/c544097d7603b10c546560e8be5d7fe0965a7909/onnx/layer-22/config.json)，内容仅为 `layer`、`hidden_size`、`total_layers`。标准图明确依赖同目录、同文件名的 `model.onnx.data`；模型卡的下载示例也要求两者一起下载。[模型卡 ONNX 下载与用法](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka/blob/c544097d7603b10c546560e8be5d7fe0965a7909/README.md#onnx-models-for-production-deployment)

`model_fa_fp16.onnx` 是单文件资产，官方目录没有与它对应的外部 `.data` 文件。但“单文件”不等于“TEI 1.9.3 ORT 可用”：它包含面向 AMD GPU 的 CK Flash Attention 自定义算子，本机 ARM CPU ORT 实测报 `com.ck:CKFlashAttention(-1) is not a registered function/op`。它只能进入具有相应执行提供器和自定义算子的 GPU 实验，不能混进 CPU 基线。

模型卡公布的 2.56/4.87/7.64/11.37 ms 延迟来自 AMD MI300X、ROCm、FP16、batch=1、动态序列长度，不是 ARM64 CPU 结果，不能用于估计本机延迟。[模型卡 benchmark 条件](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka/blob/c544097d7603b10c546560e8be5d7fe0965a7909/README.md#available-models)

## TEI 1.9.3 如何选择层级

TEI 1.9.3 没有 `--subfolder`、`--onnx-path` 或显式 `--backend` 参数。`--revision` 表示 Hub 的提交、分支或 PR 引用，不表示模型子目录。[TEI CLI 参数](https://github.com/huggingface/text-embeddings-inference/blob/v1.9.3/router/src/main.rs#L15-L54)

远程模型 ID的行为：

1. 下载完整根配置和 tokenizer。
2. ORT 下载器只收集以 `model.onnx` 或 `onnx/model.onnx` 开头的文件。
3. 本模型的文件以 `onnx/layer-N/model.onnx` 开头，不匹配。
4. ORT 加载失败后，同一二进制如果编译了 Candle，会继续尝试 Candle；官方 CPU Dockerfile同时编译了 `ort,candle,mkl`，而后端初始化顺序是 ORT 在前、Candle 在后。这会造成“以为在测 ORT，实际回落到 Candle”的风险。[后端顺序](https://github.com/huggingface/text-embeddings-inference/blob/v1.9.3/backends/src/lib.rs#L365-L495)；[v1.9.3 CPU Dockerfile features](https://github.com/huggingface/text-embeddings-inference/blob/v1.9.3/Dockerfile#L42-L58)

建议的本地目录结构如下；四个层级一次只装载一个：

```text
mmbert-layer-11-tei/
├── config.json                  # 仓库根部的完整 Transformers 配置
├── tokenizer.json              # 仓库根部
├── tokenizer_config.json       # 仓库根部
├── special_tokens_map.json     # 仓库根部
├── modules.json                # 仓库根部
├── 1_Pooling/config.json       # 仓库根部；或启动时明确 --pooling mean
├── model.onnx                  # 来自 onnx/layer-11/model.onnx
└── model.onnx.data             # 来自 onnx/layer-11/model.onnx.data
```

这里应使用仓库根部的完整 [`config.json`](https://huggingface.co/llm-semantic-router/mmbert-embed-32k-2d-matryoshka/blob/c544097d7603b10c546560e8be5d7fe0965a7909/config.json)，而不是层级目录里的小配置。外部数据文件必须与图相邻并保持 `model.onnx.data` 原名。测试目录里不放 `model.safetensors`，这样 ORT 启动失败时会直接暴露，避免测试静默变成 Candle。

如果未来希望继续用远程 `--model-id`，需要发布一个结构完整的派生模型仓库，把选中的标准图放在根部 `model.onnx*` 或 `onnx/model.onnx*`。单纯写成 `llm-semantic-router/mmbert-embed-32k-2d-matryoshka/onnx/layer-11` 不是 Hugging Face 模型 ID，也不是 TEI 支持的子目录语法。

## CPU ARM64 支持边界

ONNX Runtime 本身支持 Linux ARM64；其官方构建兼容性表明确列出 Linux/ARM64 为支持组合。CPU 量化在具有 dot-product 指令的 Arm 处理器上通常可以获得收益。[ORT 支持架构](https://onnxruntime.ai/docs/build/inferencing.html#supported-architectures-and-build-environments)；[ORT 量化 FAQ](https://onnxruntime.ai/docs/performance/model-optimizations/quantization.html#why-am-i-not-seeing-performance-improvements)

但这不等于 TEI 1.9.3 的官方 ARM64 容器已经可靠提供 ORT：

- v1.9.3 文档只把 `cargo install ... -F ort` 标成“On x86 with ONNX backend”，Apple Silicon 对应的是 `-F metal`。[v1.9.3 本地安装](https://github.com/huggingface/text-embeddings-inference/blob/v1.9.3/README.md#cpu)
- v1.9.3 的镜像表只列出通用 `cpu-1.9`，没有独立 `cpu-arm64-1.9`；发布矩阵也只有一个 CPU 构建项。[v1.9.3 镜像表](https://github.com/huggingface/text-embeddings-inference/blob/v1.9.3/README.md#docker-images)；[v1.9.3 构建矩阵](https://github.com/huggingface/text-embeddings-inference/blob/v1.9.3/.github/workflows/matrix.json#L74-L81)
- 同一版 README 又给出 `docker build ... --platform=linux/arm64`，但其 Dockerfile 固定下载 `x86_64` sccache、安装 Intel oneAPI MKL。因此这条说明与固定版本源码存在冲突，不能当作 ARM64 ORT 可运行的充分证据。[ARM64 说明](https://github.com/huggingface/text-embeddings-inference/blob/v1.9.3/README.md#apple-m1m2-arm64-architectures)；[v1.9.3 CPU Dockerfile](https://github.com/huggingface/text-embeddings-inference/blob/v1.9.3/Dockerfile#L1-L46)

项目当前固定的是 `cpu-arm64-latest` 镜像摘要，而不是 `v1.9.3` tag。开始大文件准备前，应先用一个极小、自包含的 ONNX embedding 模型确认该摘要的启动日志出现 `ORT backend`，并验证进程实际架构为 `linux/arm64`；不能只看 TEI 版本号或镜像名推断。若该镜像没有 ORT，官方边界下可选方案是本机编译带 `ort` feature 的 ARM64 TEI，或绕过 TEI、直接以 ONNX Runtime 服务标准图。

## 量化选项

模型官方仓库没有 INT8/UINT8 资产。`model_fa_fp16.onnx` 是 FP16 图，不是量化图。TEI 1.9.3 也没有运行时量化开关；量化必须在部署前生成新的 ONNX 文件。

ONNX Runtime 官方给出的可用路径是：

- Transformer 一般优先动态量化 `quantize_dynamic()`；静态量化需要校准集，官方一般将其推荐给 CNN。
- 量化前执行 symbolic shape inference、图优化和 ONNX shape inference；其中 symbolic shape inference 最适合 Transformer。
- CPU 支持 U8U8、U8S8、S8S8；默认首选 S8S8/QDQ。Arm 不存在旧 x86 AVX2/AVX512 的 U8S8 饱和问题。
- 具有 dot-product 指令的 Arm CPU 更有机会从 INT8 获益，但量化开销可能让旧硬件反而变慢，必须实测。

以上均来自 [ONNX Runtime 官方量化文档](https://onnxruntime.ai/docs/performance/model-optimizations/quantization.html)。

不过对 RouterDC，不应把量化作为当前 ONNX 基线的一部分。量化会同时改变延迟、内存和向量几何；路由质量依赖余弦距离与边界样本，必须重新跑 EvalScope/固定 holdout，而不能只检查接口能返回 768 维向量。合理顺序是：

1. 用增加标准 FP32 输出 Cast 的标准图依次测 layer-6/11/16/22，固定输入长度阶梯，记录启动是否为 ORT、峰值 RSS、P50/P95 和 OOM 边界。
2. 用同一批真实路由样本比较各层的模型选择准确度与置信度校准，先确定最低可接受层数。
3. 只对胜出的一个或两个层级做 ORT 官方动态 INT8 量化，再重复完全相同的性能与质量测评。
4. `model_fa_fp16.onnx` 单独进入 GPU/原生 ORT 实验，不与 ARM64 CPU float32 基线混报。

## 对本轮实现的直接建议

- 首先验证当前 `cpu-arm64-latest` 摘要是否真的带 ORT；这是进入大文件下载前的门禁。
- 若带 ORT，先准备 layer-6 和 layer-11 的本地完整模型目录。两者是路由场景最有信息量的速度/质量端点；layer-16/22 在前两档管线确认后复用同一流程。
- 启动日志必须断言 ORT 成功，ORT 失败视为测试失败，不允许接受 Candle fallback。
- 第一轮只使用标准图加 fixture 的 FP32 输出 Cast，保持 `--dtype float32`、`--pooling mean`；未经适配的标准图已证实与 TEI 1.9.3 输出类型不兼容。
- 不下载或复制根部 `model.safetensors` 到 ORT 测试目录；既节省空间，也让后端选择失败可见。
- 所有结果标注层级、图文件 SHA256、TEI 镜像摘要、实际后端和 CPU 架构；模型卡 MI300X 数字仅作为官方资产说明，不作为本机验收线。
