# E30 资源能力核对与盲评演练

## 实测边界

2026-12-29 Windows 隔离环境直接读取 [资源目录](../../internal/swarm/catalog.go)、[语言快照](../../internal/swarm/resources.go) 和 [采购步骤](../../internal/job/purchase.go)。90 个资源组、1,045 个条目、6,270 份本地语言快照通过核验。基线摘要为 `bf7d8636fb2f09ba7ba1e6c4c73cac92d077a8727c5534cd4d7d0ce018c72d41`。校验 ID、路径唯一性、组大小、源 JSON 及六种语言渲染结果。每条保存内容摘要和分级，失败条目保留并降级。

- 5 项采购资源声明依赖已绑定的业务场景。其中 1 项带回执步骤。目录标注不证明场景已经启用或真实回执已签发。
- `GET`、`HEAD` 和 9 个 E26 操作纳入冻结清单。调用实际 E25 日历和 E26 投影，采购、制品各核验一致读取、拒绝、来源缺失、修订冲突、撤回和晚到补齐，合成检查共 12 项通过。没有启动监听器或执行网络请求。
- 所有客户端和版本标记为未验证。实际支持清单须另用 [客户端验收](../../eval/clientcheck/README.zh-CN.md) 核对固定版本和必需操作，保留原日志与失败项。没有参考系统实测、真人评审、现场授权或等效结论。

## 导出并锁定操作清单

在仓库根目录用 PowerShell 运行。`catalog` 输出完整矩阵和 12 个案例。已冻结的摘要可独立传入，再次运行时会检测清单变化。摘要包含资源内容、分级、方法和跨入口步骤，案例运行结果单列。

```powershell
$pin = 'bf7d8636fb2f09ba7ba1e6c4c73cac92d077a8727c5534cd4d7d0ce018c72d41'
$matrix = @{source='synthetic';mode='catalog';catalog_sha256=$pin} | ConvertTo-Json -Compress | go run ./eval/enterprise capability
if ($LASTEXITCODE -ne 0) { throw '先核对原始输出及清单差异' }
$catalog = $matrix | ConvertFrom-Json
$catalog.cases | Format-Table
```

## 组织与计分

工具仅处理本地合成演练。组织者在私有工作目录生成两条业务线的独立分配表并保管原件，另行锁定 `frame_sha256`。每条业务线 2–200 个槽位，建议至少 30。每个槽位只用一次，不记录姓名。独立评审、任务授权和真实参考系统可用性须另行验证。

```powershell
$plan = @{source='synthetic';mode='prepare';catalog_sha256=$pin;per_line=30} | ConvertTo-Json -Compress | go run ./eval/enterprise capability | ConvertFrom-Json
$inputBatch = @{source='synthetic';mode='sheet';catalog_sha256=$pin;frame=$plan.frame;frame_sha256=$plan.frame_sha256;slot=1}
$sheet = $inputBatch | ConvertTo-Json -Compress -Depth 12 | go run ./eval/enterprise capability | ConvertFrom-Json
$sheet
```

每条业务线内平衡先后次序并随机混排。组织者按私有分配表排列两份获准的合成样本，仅将对应的中性任务单与 A、B 两份材料交给评审。A 对应第一份，B 对应第二份。不要向评审展示此手册、冻结表、答案、产品名或对照目标。使用相同的正常业务任务与一致的展示条件，分别记录可用性、跨入口一致性和判断。保留失败、退出及未交回的槽位。

下例只为槽位 1 录入一张合成的无法判断票。评分输入中的 `ticket` 和 `slot` 必须成对匹配。`choice` 接受 `first`、`second`、`unknown` 或 `abandoned`。`completion` 接受 `first`、`second`、`both` 或 `neither`。重复票、跨槽位票、私有表变更或目录变化均拒绝。

```powershell
$inputBatch.Remove('slot')
$inputBatch.mode = 'score'
$inputBatch.votes = @(@{slot=$sheet.slot;ticket=$sheet.ticket;choice='unknown';completion='both'})
$inputBatch | ConvertTo-Json -Compress -Depth 12 | go run ./eval/enterprise capability
```

`accuracy_decided` 使用明确判断作分母。`both_completed` 使用全部分配槽位作分母。未知、放弃和未返回分别列数，未知率及放弃率采用已返回票数作分母。方向差为对照在先与在后两组判别正确率之差。零分母显示 `null`。复用现有 `evalscore.Wilson95` 给出二项比例区间，只有独立样本假设成立时才具备相应解释。样本小、顺序不均衡或缺少真实参考样本时不可推断等效。模拟票数不计入已验证独立评审数。

退出码 0 表示工具复算完成，1 表示目录或冻结摘要、核心案例有差异，2 表示输入、格式或输出失败。失败时保留原清单与原票，停用候选批次，重新加载上次冻结且复核过的目录和任务。该工具没有发布、调度或数据库写入行为。

## 回归与性能

```powershell
& ./scripts/test-windows.ps1 -Packages @('-v','-count=1','-run','^TestCapability','-bench','^BenchmarkCapability','-benchmem','-benchtime=3x','./internal/enterprise','./eval/enterprise')
```

4 项主测试通过。三次本地完整目录核对平均 42.469 毫秒，60 张合成票评分平均 45.8 微秒，不含人工、网络或现场系统。
