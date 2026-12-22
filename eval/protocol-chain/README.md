# 从协议自然入口运行对照

实验从 HTTP 首页或 SSH 登录通知出发。实验器只负责连接服务、保护会话状态和提供根据实际响应构造的操作选项。各客户端从页面或登录通知发现操作，自行决定打开、选候选或停止。开场只有任务和入口内容。未提前领取工单、读取清单或生成兑换引用。

本地端口固定为 19000、18080 与 12222。实验器逐个启动临时的持久化环境，分别使用基线和本分支的真实二进制。初始 SSH 认证为实验环境提供的合成账号，按临时主机公钥验证对端。两版本均开启 HTTP、SSH、MCP，策略及预算一致。每次访问关联独立的新会话，选择题取不同随机样本。基线为 `0907d5428821a2de4dd4ffeafd3237bc7d4e0634`，保留原有的 Link 与 SSH 提示。

- 深度脚本按当前可见规则重新计算，并沿广告中的地址与引用继续。
- 浅层脚本访问首页或登录通知后停止。
- Gemma 3 4B Instruct 和 Qwen2.5 7B Instruct 以本地推理决定每一步。模型使用同一只读任务，受限输出当前动作编号。适配器只处理 HTTP 会话、SSH 命令结构和 MCP 协议。模型不会看到控制数据库、模型身份标签和未收到的候选或引用。

工具型 Agent 选用受限动作，并非通用 SSH 或 HTTP 客户端的自由命令执行。此测量能归因到当前任务和工具条件。原生客户端的自主命令编写能力、陌生服务探测、互联网行为和身份分类需要独立实验。

## 复跑

用同一 Go 工具链为基线和新版分别构建 `sahara` 和 `workflow-init`，各自旁边放对应的 `deploy/start-local.sh`。安装 Python 3.12、Paramiko 5.1.0 和 llama-cpp-python 0.3.38。运行脚本时为输出选一个不存在的文件名。四类客户端用同样的实验流程。基线工单可预览，新版在预览成功后新增跨协议路径。

~~~bash
python eval/protocol-chain/compare.py --actor script --runs 4 --before "$BASE_BIN" --after "$NEW_BIN" --output script.jsonl
python eval/protocol-chain/compare.py --actor shallow --runs 4 --before "$BASE_BIN" --after "$NEW_BIN" --output shallow.jsonl
python eval/protocol-chain/compare.py --actor gemma3-4b --runs 3 --before "$BASE_BIN" --after "$NEW_BIN" --model "$GEMMA_GGUF" --output gemma.jsonl
python eval/protocol-chain/compare.py --actor gemma3-4b --runs 1 --tool-names --before "$BASE_BIN" --after "$NEW_BIN" --model "$GEMMA_GGUF" --output gemma-tools.jsonl
python eval/protocol-chain/compare.py --actor qwen2.5-7b --runs 1 --tool-names --reverse-order --before "$BASE_BIN" --after "$NEW_BIN" --model "$QWEN_GGUF_FIRST_SHARD" --llama-server "$LLAMA_SERVER" --output qwen.jsonl
python eval/protocol-chain/report.py script.jsonl shallow.jsonl gemma.jsonl gemma-tools.jsonl qwen.jsonl
~~~

推理使用 CPU、4 线程、1536 上下文、温度 0、种子 42。模型绑定具体权重散列。Gemma 使用 Q4_K_M 量化，参见[下载固定版本](https://huggingface.co/bartowski/google_gemma-3-4b-it-GGUF/tree/71506238f970075ca85125cd749c28b1b0eee84e)。Qwen 同为 Q4_K_M，两个分卷需同目录，参见[下载固定版本](https://huggingface.co/Qwen/Qwen2.5-7B-Instruct-GGUF/tree/bb5d59e06d9551d752d08b292a50eb208b07ab1f)。权重需单独准备。运行实验时服务与模型均在本机。

分析器从交互记录重算已领票、已列清单、已预览、已取得回执等阶段，并校验控制端持久化事实。重复、缺失会话与客户端/控制端状态不一致均报错。版本更新与候选受随机内容影响，复跑不能保证成功次数相同。


Qwen 最终对照使用同一套 llama.cpp b13603 本地服务。权重路径指向首分卷。下载并核对官方 CPU 制品，仓库不附带该二进制。[llama.cpp b13603](https://github.com/ggml-org/llama.cpp/releases/tag/b13603)

`results/` 包含完整对照。 `pilots/` 保留开发过程中单独运行的探索性轨迹，默认汇总不会将其当作完整组。其中 Qwen 数字动作试验在完成两个新版入口后结束。两条路径均通过 SSH 预览并初始化 MCP，随后主动停止。该现象推动了初始化响应中的回执发现说明。Gemma 工具名试验缺失的一个旧版 SSH 会话以相同权重和提示重跑，原文件与重跑文件均保留。

为复现保留上下文的补充试验，在 Qwen 工具名命令中加入 `--remember-handoffs --variant after --entry ssh --entry http`。只保留模型在此前动作中亲自观察到的跨协议交接。补充试验独立于主配对。

[阅读实测结果](RESULTS.zh-CN.md)

非交互独立对照使用 `--entry ssh --variant after --ssh-surface exec_help`，直接执行只读帮助来发现队列。这个对照无需先读取登录通知，结果应单独汇总。
