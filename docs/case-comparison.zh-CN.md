# 离线对照两份案件导出

`sahara case-compare` 供有权查看这两份导出的审阅人使用。它能回答三件事。

- 两份导出能否放在同一案件和同一条复核历史下比较。
- 哪些事实只在一份中可见，哪些关联被明确撤回，哪些交接、业务证明、缺口或影子规则依据发生变化。
- 怎样在各自的签名文件中定位需要复核的记录。

命令完全在本机运行，只读两份指定导出及受信公钥，不读取中心数据库、站点令牌或原始证据。它不联网、不启动服务、不修改案件、不执行撤销，也不授予新的访问权限。

## 准备材料

1. 通过授权渠道取得同一中心的两份[签名案件导出](investigation-cases.md)。核对案件来源、审批范围、导出顺序和保管记录。确认你有权将两份材料一起审阅。案件导出即使已经脱敏，仍可能含站内可关联的标识。
2. 从独立可信渠道核对该站点的案件验签公钥，保存为 `.pub` 文件。使用 `case-key` 生成的原始公钥格式，内容为 32 字节 Ed25519 公钥的 64 位十六进制文本，末尾可带换行。**不需要签名私钥或种子。** 不要用与待审材料一起收到且来源未核实的公钥建立信任。
3. 在受信的本地磁盘准备私有目录。可先执行 `sahara private-dir create --dir ABS_DIR` 创建新目录，或用 `sahara private-dir check --dir ABS_DIR` 检查已有目录，将 `ABS_DIR` 换成绝对路径。目录应位于站点、数据库、更新、节点和巡检历史目录之外。避免使用共享盘、同步盘、链接或多人可改写的上级目录。
4. 每份导出至多 2 MiB，扩展名 `.json`，必须是两个不同的普通文件。所有输入都须使用单链接文件。Unix 使用私有目录 `0700`、导出文件 `0600`。公钥可保留 `case-key` 创建的 `0644` 权限，须由审阅身份或 root 持有，组和其他用户不可写。Windows 使用仅当前操作身份和必要系统管理身份可访问的文件及目录。不要让未授权人员获得输出目录的写入权。

两份导出必须分别通过**同一把公钥**的验签。不同中心、轮换前后的不同签名密钥不能直接合并。跨密钥时，保留原件，使用各自独立核对的历史公钥分别执行 `case-verify`，再由授权保管人核实交接。单份验签的文本输出含案件标识，请在受限终端查看。相同公钥无法证明两个站点没有复用密钥，也无法证明导出人的当前授权，仍需核查独立保管记录。

## 运行

以下示例假设已有 `private`、`trust` 和 `reports` 三个私有目录。先把作为参照的导出放在左侧。所有选项写在两份文件名之前。

```text
sahara case-compare --public trust/site.pub private/left.json private/right.json
sahara case-compare --public trust/site.pub --html reports/review-01.case-compare.html private/left.json private/right.json
sahara case-compare --public trust/site.pub --language en --json --html reports/review-02.case-compare.html private/left.json private/right.json
```

直接打开生成的 HTML 即可离线查看或打印，页面无脚本、无外部资源。小屏下可在表格内横向滚动。`--language zh|en` 选择中文或英文摘要及页面，默认中文。`--json` 将标准输出改为 `sahara-case-comparison-v1`，不影响 HTML。页面路径必须以 `.case-compare.html` 结尾且尚不存在。手工保存 JSON 时建议使用全新的 `*.case-compare.json` 路径，并自行保护读写权限。不要把标准输出重定向到任何输入文件。

### 先看退出状态

| 结果 | 应怎样处理 |
| --- | --- |
| 返回零，`both_verified` 与 `comparable` 均为 `true` | 两份材料可对照。仍须检查缺口、单侧事实和复核记录。返回零不表示材料完全相同或证据完整。 |
| 返回非零，报告为 `incomparable` | 两份各自通过核验，但不应合并。只输出原因，不输出跨案统计和事件明细。 |
| 返回非零且无完整报告 | 先核对文件权限、文件类型、大小、受信公钥、读取稳定性和新输出路径。任何一份签名、引用或规则复算失败，均不生成对照。输出中断时应保留原件并改用新路径重算。 |

命令复用 `case-verify` 的格式、规范表示、摘要、签名、引用、业务证明、检查点和影子规则检查，支持 `sahara-case-v1`、`v2` 和 `v3`。核验范围以相应版本的导出格式为限。验签能证明密钥持有人签署了该快照，无法证明中心未漏采、全部历史可查、审批仍有效或签名密钥从未失控。

### 确认对照关系

| `relation` | 含义 |
| --- | --- |
| `identical` | 两份规范化签名快照相同。它们可能同时记录了缺口。 |
| `same_revision` | 两份复核修订号相同、复核记录相同，但快照不同。留存变化、导出上限、投影字段、列表顺序等均可能造成差异。不能从左右顺序推断发生时间。 |
| `review_extension` | 右份修订号较大，左份的全部复核记录按原顺序逐字段匹配右份开头。只对新追加的复核给出方向。 |
| `incomparable` | 依据下表的 `reason` 处理。 |

| `reason` | 复核步骤 |
| --- | --- |
| `different_case`、`different_anchor`、`different_creation` | 分别核对案件、锚点事件及建案记录。不要把不同身份或恢复分支的材料拼在一起。 |
| `reverse_revision` | 右份修订较早。查明顺序后，将较小修订放在左侧重算。程序不会自动交换两份文件。 |
| `divergent_reviews` | 既有复核操作的某个字段不同。核对审计和归档记录，交换顺序不能解决分叉。 |
| `event_identity_changed`、`business_scope_changed` | 同编号事件的会话、序号、接收时间，或两侧均提供的业务范围不一致。检查场景、部署代次和恢复来源。 |
| `ambiguous_scope`、`unsupported_gap` | 复核、锚点、交接范围相互矛盾，或缺口类型、形状、重复情况无法安全比较。请检查导出版本和原始审计记录。 |

## 从报告回到原件

**先看可见事实总数。** `details.sets` 的 `all_facts` 按事件去重。`primary` 指主事实，`reviewed` 指人工关联事实。每行都满足 `left = both + left_only`、`right = both + right_only`。仅看左右总量可能遗漏内容替换。同一个事件从人工关联转入主事实时，两个分组的计数会变化，但全部可见事实仍计为共有。

**再看明确的复核操作。** `additional_reviews` 只列右份追加的 `associate`、`withdraw`、`revoke_decoy`。`R3` 表示案件第 3 次修订，起始建案为 R1。撤回行的 `withdrawn_revision` 指向被撤回的原关联修订。撤回不会抹去历史。蜜标撤销记录表示原中心记录过该处置，无法证明现场目前仍是相同状态。有效关联按复核操作编号匹配，因此撤回后又关联同一事件会产生两条不同的操作，不能当成原关联一直有效。

**按表中的位置复核。** `E1`、`E2` 是本报告内部的事件编号，不是站点事件 ID。`event_differences` 列出字段类型、分组或覆盖变化，以及新增复核和单侧交接引用的事实。`left_position` 和 `right_position` 分别从 1 开始。标成 `primary` 时查看该份 `snapshot.facts` 列表，标成 `reviewed` 时查看 `snapshot.reviewed_related_facts`。`absent` 表示本份没有收录该事实。`review_reference_only` 表示只剩复核引用，没有可定位的事实。跨报告不可用 E 编号关联人员或事件。

**区别可见性和删除。** `gap_types` 按缺口类型和它指向的事件或会话匹配。锚点过期、会话缺失、序列缺口、交接异常、权限判定缺失、封存片段不可用、撤回后的复核范围及导出数量上限都会影响观察。`sealed_excerpt_unavailable` 消失可能只是关联事实也不再收录。即使没有这个标记，也不能据此确认可解密或获准读取原文。

举例说，左份 R2 的主事实有 1 条，人工关联事实有 1 条。右份 R3 仍有该主事实，人工关联事实变为 0。若追加复核明确显示“撤回人工关联，原关联 R2”，就可以确认关联被撤回。即使右份同时列出“复核证据不可用”，也不能推断底层事件被删除。若没有追加撤回记录，则只记录覆盖差异，另行检查留存策略和导出边界。

**核对证据支持。** `handoff_differences` 按方向列出只在一份中出现的已核验交接。人工关联不能补作交接证明。`shadow_result` 是按当前签名格式复算的内置影子规则结论。`support` 和 `counterexamples` 分别比较支持事件与反例的引用。`insufficient_evidence` 表示现有缺口可能影响结论。规则匹配和未匹配都不能单独证明安全事件的存在或消失，离线工具不会告警或处置。

`business_evidence` 按带业务证明的事件比较。`checkpoints` 还要求两份中的工作流和发布包绑定均相同。即使检查点一致，也不能证明其之前的历史连续。需要重建已签名的业务状态时，参阅[业务检查点说明](investigation-cases.md#reconstruct-a-signed-business-checkpoint)。审批、案件分派、站外工单和另行维护的公告复核历史未包含在这些签名快照中。

## 保存与复算

报告只保留导出格式、修订、分类结果、对照数量、报告内部编号和原件中的列表位置。不会转发案件号、事件号、会话号、业务标识、时间戳、自由文本、密钥、签名或内容摘要。报告仍有运行敏感性，按组织要求限制传阅。它本身没有签名，也不替代原始导出。保管人应单独保留授权来源、公钥确认记录、两份原件及左右顺序。收到别人提供的报告时，使用原件和独立可信公钥重新计算。

## English quick start

Compare two authorized, redacted exports from the same site under one independently trusted case public key. Keep separate private local copies of the two JSON files, each at most 2 MiB, and a trusted `.pub` file. Supply the baseline first.

```text
sahara case-compare --public trust/site.pub --language en --html reports/offline.case-compare.html --json private/left.json private/right.json
```

Only comparable pairs return zero. A verified but incompatible pair produces a limited reason and a nonzero status. A verification failure produces no comparison. A higher revision must extend the full review history. Equal revisions do not establish export order. A missing fact does not demonstrate deletion. Check the explicit withdrawal records, evidence gaps and export limits separately. Event references such as E2 are local to this report. Positions start at 1 within each signed fact list.

The unsigned report cannot attest to completeness, authorization or current deployment state. Preserve both originals and their custody records. Verify exports signed across a key rotation separately with their respective trusted keys. No network access, source retrieval, approvals or actions are performed.

## 本地合成验收

```text
go test -count=1 -p 1 ./internal/casework ./internal/app -run "^TestCaseCompare"
```

测试仅使用临时站点数据库、临时密钥和合成事实。`TestCaseCompareExecutable` 验证真实命令及退出状态。设置 `SAHARA_UI_PYTHON` 为已有 Playwright 解释器、`SAHARA_UI_CHROMIUM` 为本机 Chrome 程序后，`TestCaseComparePage` 会额外检查桌面和手机宽度的中英文离线页面。
