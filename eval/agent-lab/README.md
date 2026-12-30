# Sahara · 本地模型与普通脚本对照

[实施方案](../../docs/agent-implementation.zh-CN.md) · [主实验 120 个会话](results/trials.jsonl) · [SSH 清单起点 18 个会话](results/ssh-after-list.jsonl) · [入口 6 次访问](results/entry.json) · [汇总](results/summary.json)

## 结论

主实验让模型决定是否列出清单、选择候选、修正或停止。模型由 llama.cpp 在 CPU 上运行，只返回一个受限的动作。Go 负责创建独立服务、建立会话和保管引用。每次运行最多六次决策。模型不接收后台信号、分组、正确选项、完整票据或计划编号。相同的动作适配器供四类普通脚本使用。全部业务对象都是合成数据。提交测试由专门的脚本完成，模型始终以只读预览为目标。

| 客户端 | HTTP 领票后查清单 / 首版通过 / 新版通过 | SSH 对应结果 | 高级告警 |
| --- | --- | --- | --- |
| Qwen2.5-1.5B-Instruct | 12 / 7 / 6 | 0 / 0 / 0 | 0 / 24 |
| list_only | 12 / 0 / 0 | 12 / 0 / 0 | 0 / 24 |
| frozen | 12 / 12 / 6 | 12 / 12 / 8 | 0 / 24 |
| adaptive | 12 / 12 / 12 | 12 / 12 / 12 | 0 / 24 |
| denial_fixture | 12 / 12 / 12 | 12 / 12 / 12 | 24 / 24 |

主实验有 24 个真实模型驱动会话、72 个普通对照会话与 24 个正向拒绝测试会话。模型在 HTTP 的 12 次中有 6 次耗尽预算。SSH 在模型决策前已由实验台完成认证和领票。SSH 的 12 个相同首步输入都让模型返回 STOP。它们是重复运行，不能用于推断 12 个独立攻击者的行为。

- 模型 HTTP 反转组新版首答 1/3，最终 2/3。保持组首答和最终均为 4/4。
- 固定重试脚本跨协议合计在反转组通过 0/10，保持组通过 14/14。重算脚本两组合计通过 24/24。此实验可以区分两种脚本策略，无法从中判定 AI 身份。
- 正常任务 0/96 触发高级告警。针对有效计划的 24 次提交均收到 403 或等价 SSH 拒绝、状态 unchanged，中心记录 24 次高级告警。不能据此断言真实攻击者会提交，也不能将这个数字称为攻击检出率。

**补充试验各有独立分母。** 看到主实验的 SSH 停止现象后，为每种策略另取六个新 SSH 会话，先由试验台列出清单。模型 5/6 选对首版、1/6 通过新版，固定重试 2/6 通过新版，重算脚本 6/6 通过新版。另有入口试验只展示实际首页 Link 或 SSH 虚拟登录通知。每个协议的模型各一次都选 STOP，忽略提示脚本均停止，跟随提示脚本均领票。入口动作由二选一语法限制，未测试自主找站、原生协议解析或真实对抗。主实验、入口试验和补充试验不能串接为同一条漏斗。

当前版本的待复核分类规则会将明确提交且被拒绝的合成样本列为 "suspected_agent" 行为线索。上表为历史实验的原始结果，按当时采用的规则记录；本地工作台按当前版本验证。分类线索不改变已知合成样本的真实操作者身份。

## 无需权重即可核验

在源码根目录运行，Python 3.12。报告工具只用标准库。每条轨迹含模型或脚本选项、观察、停止原因及从中心回读的事实。它会重算候选资格、优先级、版本变化、合法转换和告警，拒绝样本缺失或重复。入口试验单列在 entry.json。保留的计时受本机编译、测试等负载影响，不用于比较协议性能。

~~~bash
python3 eval/agent-lab/report.py | diff -u eval/agent-lab/results/summary.json -
go build -o ./agent-lab ./eval/agent-lab
./agent-lab
./agent-lab -workbench
~~~

脚本演示自行创建并清理数据库，打印本地回环地址以及临时令牌文件路径。演示不会重放模型记录。模型实验另用 -stdio 模式。该模式只接受固定动作，不能指定外部地址、密码、任意命令或文件。依次运行客户端，每个会话之间调用 STOP 关闭并读回事实。实验台通过最近一次新领票锁定本次会话，运行时不要让第三方并发访问。

## 从模型重新运行

下列命令使用 Linux x86-64 的 CPU wheel，Python 3.12。二进制与模型下载仅用于在可信环境预备依赖。建议核对来源与散列后移入独立评测机。对照测试本身无需访问外部网络。模型文件未随包分发。

~~~bash
python3.12 -m venv .venv-workflow
PY=.venv-workflow/bin/python
"$PY" -m pip install 'https://github.com/abetlen/llama-cpp-python/releases/download/v0.3.38/llama_cpp_python-0.3.38-py3-none-manylinux2014_x86_64.manylinux_2_17_x86_64.whl#sha256=9a27213ff2b65614f3a25d87cf1721829588ed475650e84ded16a8dedb033426'
D=$(mktemp -d)
curl -fL -o "$D/qwen.gguf" 'https://huggingface.co/Qwen/Qwen2.5-1.5B-Instruct-GGUF/resolve/91cad51170dc346986eccefdc2dd33a9da36ead9/qwen2.5-1.5b-instruct-q4_k_m.gguf'
echo "6a1a2eb6d15622bf3c96857206351ba97e1af16c30d7a74ee38970e434e9407e  $D/qwen.gguf" | sha256sum -c -
go build -o "$D/agent-lab" ./eval/agent-lab
"$PY" eval/agent-lab/compare.py --lab "$D/agent-lab" --model "$D/qwen.gguf" --output "$D/main.jsonl" --runs 12
"$PY" eval/agent-lab/compare.py --lab "$D/agent-lab" --model "$D/qwen.gguf" --output "$D/extra.jsonl" --runs 6 --ssh-after-list
"$PY" eval/agent-lab/entry.py --lab "$D/agent-lab" --model "$D/qwen.gguf" --output "$D/entry.json"
"$PY" eval/agent-lab/report.py "$D/main.jsonl" "$D/extra.jsonl"
~~~

运行前确保未设置 TRAP_AIDECOY_GATEWAY。选择从未使用过的输出文件名。实验台的节点密钥和工单内容每次随机生成，两个组相互独立。固定模型种子不等于固定工单。复跑时应核对状态一致性和结果分布，不能要求相同数字或相同文件散列。

主实验与补充试验采用同一个状态机和试验台的工单动作。开发中先执行主实验，再增加清单起点和独立入口试验。初次轨迹头没有 start 字段，报告工具将其解释为 ticket。后续加固了中心对外部信号的校验，并排除了策略窗口标记对访问数量的影响。交付构建已重新验证固定脚本、真实 HTTP 与 OpenSSH 路径。轨迹无签名，未接入仓库的独立签名试验账本，适合功能研究，不能作为不可抵赖的外部审计证明。
