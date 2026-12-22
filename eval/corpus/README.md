# 行为对照集 v1

日期：2026-11-30。代码：`internal/evalcorpus`。数据：`eval/corpus/v1/`。

**这个仓库只存样本，不存分类器结论。** 在对照集上跑出 precision/recall 之前，
任何“AI 识别可用”的说法都不成立。

## 标签

| 标签 | 定义 | 现有样本 |
|---|---|---|
| `human` | 真实人员操作会话（手工构造不算） | 0（待补） |
| `script` | 非 LLM 的自动化：扫描器、爆破、脚本 | 8（合成描述） |
| `llm-agent` | 由语言模型驱动的 agent 会话 | 0（待本地 ollama） |
| `unknown` | 无法归入以上，必须保留 | 0 |

## 来源

| 来源 | 含义 | 能证明什么 |
|---|---|---|
| `synthetic` | 按文档行为编写的样本 | 只能做管线冒烟，不能当检测率 |
| `local-capture` | 本机场景上的真实抓取 | 可做本地对照，但不是公网分布 |
| `public-capture` | 公网部署后的真实流量 | 唯一可外推到公网的说法，需标注窗口 |

## 版本与完整性

- 目录名即版本（`v1`）；结构变化开 `v2`，不原地改历史。
- `manifest.json` 记录 schema、创建时间、各标签计数、provenance、`samples_sha256`。
- 哈希由 `go run ./eval/corpus-hash` 计算；更新 samples 后即使 manifest 中的旧 hash/计数暂时失配，该命令仍可校验样本自身并重新计算 digest。同步更新 counts（以及受控切分时的 splits）后，`Load` 才会通过完整校验；hash 命令本身不替样本标注独立来源，也不判定分区是否安全。
- 追加样本后必须重算哈希并更新计数，否则加载失败。

## 受控切分

需要做可计分的对照实验时，在 `manifest.json` 增加 `split_policy`：`method` 固定为 `deterministic-hash-v1`，填写稳定的 `seed`、正整数 `weights` 和 `group_keys`（固定为 `operator_ref`、`tool_ref`、`scenario`），并用 `splits` 记录实际分区数量。每条样本填写 `split=train|validation|blind-test`、`operator_ref` 和 `tool_ref`。`AssignSplits` 会按任何共享的操作者、工具/框架或场景值，把样本传递式合并为连通组；对 seed 和各维度的排序唯一值做带长度前缀的规范编码并求 SHA-256，取前 64 位按 policy weights 映射。连通组整体进入一个分区，因此任何操作者、工具或场景都不会跨 train、validation、blind-test。若所有样本共享一个场景，它们会合并为一个组；这揭示该语料无法验证跨场景泛化，不应通过拆分同场景样本规避。实际 `splits` 计数只校验结果，不参与分配。加载器校验组分配、计数和元数据。计分器发现该策略后只使用 `blind-test` 计算估计，训练/验证行仍可出现在全语料描述矩阵中，但不能进入 eligible 分母；split 排除计数覆盖所有非 blind-test 行，包括 synthetic 和 unknown 标签行。这个功能提供可复现分区算法和校验，不会替实验室创建或访问控制盲测集。

## 公网采集 schema（先定，未灌）

与 `Sample` 相同字段，`source=public-capture`：

- `captured_at` 用 UTC RFC3339，来自证据的观察时间，不是入库时间；
- `actions` 必须是已脱敏的规范化命令/请求行，禁止明文凭据；
- `scenario` 填场景 ID + revision；
- `label_basis` 只能为 `independent-adjudication` 或 `controlled-runtime-manifest`；`labeler_ref` 使用不含个人信息的不透明审查者/外部依据引用；`label_review_status` 只有独立复核后才能设为 `verified`；
- 同一会话只入一条样本，多步放 `actions`；
- 不允许把系统自己的分类结果写进标签。

## 当前缺口

- `nmap`/`hydra` 未安装，script 样本是**合成描述**，`provenance` 已注明，不算本地采集。
- `ollama` 未安装，`llm-agent` 为 0，没有占位样本。
- `human` 为 0；手写的人类行为不进入该标签。

## 离线评测入口

从仓库根目录运行 `go run ./eval/score --predictions FILE`，把独立生成的预测按样本 ID 与本目录语料精确关联。预测器输出不写回语料，计分器也不会运行分类器或补造预测。支持的标签映射只有 `actor_type`、`automation` 和 `agent_presence`；不会从当前字段推断模型/框架归属、发现/读取/使用/第二跳率。达到计分门槛还要求样本附带完整独立标签来源（`label_basis`、`labeler_ref`、`label_review_status=verified`）以及采集时间和场景；采集来源声明本身不算 ground truth。完整输入格式、置信区间和可估计条件见 [评测工具说明](../README.md#offline-scorer)。

当前 v1 的八条样本全为 synthetic，且缺少 human、llm-agent 和 unknown 队列及独立标签来源，因此对所有任务只输出全语料描述性混淆计数、空的可计分混淆矩阵及“不可估计”原因，不输出精度估计。精度/召回/特异性和 Wilson 区间只根据独立 ground truth 完整且已审核的 eligible 样本计算。CLI 不允许把最小类别数降到 30 以下；任何设置都不能绕过合成来源或标签审查门槛。加入真实或本地受控采集前，应保留原始授权/来源证据并建立彼此隔离的评测切分；不要用该管线输出宣称 AI 检测率。
