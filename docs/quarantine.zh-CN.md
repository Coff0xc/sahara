# 离线样本检疫与复核

适用于负责保管已获准材料的本机管理员。`sahara quarantine` 接收一份明确指定的私有文件，将副本加密保存到独立检疫库。文件内容不会执行、预览、解包、还原到磁盘或发给其他服务。控制台没有样本上传和下载接口。服务端事件不会触发自动收集。

**这一流程适合保管和复核。** 如果要让专门的隔离设施另做分析，须在材料交接时另行安排。检疫库没有取出原文的命令。请不要把唯一原件、站点配置、账号文件或真实密钥当作样本。入库不改变原件的位置、访问权限或风险。

## 先用一份无害的合成文件验证流程

以下在 Windows PowerShell 的独立练习目录操作。程序位于另一个文件夹。将 `$program` 换成已核验的本地程序路径。选择一个当前账号拥有、可写、与站点和程序目录互相独立的现有本机目录。所有子目录名必须未使用。请保留核准的密钥和最新账本摘要。演练不会启动任何监听服务。

```powershell
$program = 'D:\Sahara\program\sahara.exe'
$parent = (Get-Location).Path
$vault = Join-Path $parent 'review-vault'
$keys = Join-Path $parent 'review-keys'
$inbox = Join-Path $parent 'review-inbox'
$reports = Join-Path $parent 'review-reports'
foreach ($path in $keys, $inbox, $reports) {
    & $program private-dir create --dir $path
    if ($LASTEXITCODE) { throw '准备私有目录失败' }
}
$key = Join-Path $keys 'review.qkey'
$file = Join-Path $inbox 'training.sample'
$eventID = [guid]::NewGuid().ToString()
$stream = [IO.File]::Open($file, [IO.FileMode]::CreateNew)
try {
    $data = [Text.Encoding]::UTF8.GetBytes("Synthetic training record.")
    $stream.Write($data, 0, $data.Length)
} finally {
    $stream.Dispose()
}
$pin = (Get-FileHash -LiteralPath $file -Algorithm SHA256).Hash.ToLowerInvariant()

function Invoke-SaharaQuarantine {
    param([string]$Action, [string[]]$Options = @())
    $result = & $program quarantine $Action --directory $vault --key $key @Options
    if ($LASTEXITCODE) { throw "检疫操作未确认，请重新核验账本" }
    return $result | ConvertFrom-Json
}
$first = Invoke-SaharaQuarantine init @('--capacity-mib','64','--retain-days','30')
$entry = Invoke-SaharaQuarantine import @('--head',$first.head,'--file',$file,'--sha256',$pin,'--event-id',$eventID)
$id = $entry.sample.id
$entry.sample
```

演练中生成的事件 ID 只用于说明关联字段。正式操作请从[已授权的事件检索](event-search.zh-CN.md)核对完整 ID，使用交接时独立提供的文件 SHA-256。检疫库不读取中心数据库，无法核实操作者填写的关联。不要将有关联的两项材料直接解释为同一来源。

Windows 的导入文件须有合格的本机私有权限。若自行创建的文件未继承所需权限，请在正确的私有位置由获授权的保管流程重新生成。Linux 运行同一组子命令，使用本机绝对路径、权限为 `0700` 的私有目录和 `0600` 的普通文件。程序拒绝共享位置、链接、越界路径、重叠目录、托管站点或巡检历史清单目录内的路径和不符合要求的输入。

## 复核、留置和清单

接上例。下面两次操作都会更新账本摘要。留置与复核结论相互独立。人工标记正常也不会自动解除留置。

```powershell
$held = Invoke-SaharaQuarantine hold @('--head',$entry.head,'--id',$id)
$reviewed = Invoke-SaharaQuarantine review @('--head',$held.head,'--id',$id,'--decision','inconclusive')
$detail = Invoke-SaharaQuarantine show @('--head',$reviewed.head,'--id',$id,'--html',(Join-Path $reports 'one.quarantine.html'))
$detail.history
$page = Invoke-SaharaQuarantine list @('--filter','held','--limit','20','--head',$reviewed.head,'--html',(Join-Path $reports 'held.quarantine.html'))
$checked = Invoke-SaharaQuarantine verify @('--head',$reviewed.head,'--html',(Join-Path $reports 'overall.quarantine.html'))
$checked
```

| 需要核对什么 | 如何判读 |
| --- | --- |
| 输入与内容 | `import` 要求单一的 `.sample` 文件和完整的小写 SHA-256。每次读取或变更时重放加密账本并重新解密、计算每个仍在库的副本。`bodies_verified` 只计仍在库且核验通过的副本。 |
| 基本特征 | 仅报告原始字节数、摘要和 `shape`。`contains_nul` 表示含零字节，`utf8_without_nul` 是无零字节且通过 UTF-8 校验的内容，`other_bytes` 表示其余情况。三者均不判定文件类型、恶意性或安全性。 |
| 复核 | 默认 `pending`。人工结论可选 `benign`、`suspicious`、`inconclusive`。更改结论会保留先前记录。`show` 可查单份样本的历次操作、UTC 时间和账本序号。它不能证明操作人身份。 |
| 查询范围 | `list` 默认 `--filter retained`。另可选 `all`、`pending`、`held`、`due`、`eligible`、`expired`。支持 `--event-id` 和 `--sha256` 交集查询。按最新入库顺序返回，每页 1 至 100 条。 |
| 分页 | 有 `next_offset` 时，保留原筛选、`--head`、`--as-of` 和每页条数，传入 `--offset`。时间采用首份输出的 `as_of`，超出当前时间或早于最后一笔记录均会拒绝。账本有更新时重新从第一页查询。 |
| 报告 | `verify` 输出汇总，`list` 另含当前页，`show` 另含单份历史。可用 `--html` 在单独的私有目录生成新的 `.quarantine.html`。报告不含原文件名、文件摘要、事件 ID 或原始材料。样本编号、操作时间和账本摘要仍属私有信息。JSON 可包含完整编号和摘要，请限制访问。 |

## 到期和留置

本例只做留置和核对。解除留置需逐份执行 `unhold --head HEAD --id SAMPLE_ID`。请先由负责人确认留置要求已经结束，并核对最新检疫记录。下列条件同时满足后才能清理单份检疫副本。

1. 以入库 UTC 时间为起点，保留期已满，系统时钟可信。
2. 已登记人工结论且没有留置。如仍需调查或复核，即使结论为尚无定论，也应明确留置。
3. 操作者核对了最新账本摘要、样本 ID 和文件摘要。`expire` 须同时指定 `--head`、`--id` 和 `--confirm-sha256`，并使用正确的检疫库与密钥。

**清理无法撤销。** 它只删除该条加密副本，保留加密的摘要、关联和操作历史。相同内容可对应多个事件，须逐份核对。原件、备份、外部记录和文件系统先前的快照由保管人另行处理。数据库文件大小可能不立即缩小。不能由清理结果推断介质已彻底擦除。

## 运行约束与失败恢复

- 默认原始内容总额 64 MiB，初始化时可设 1 至 256 MiB。每份非空文件最多 8 MiB。保留期默认 30 天，可设 1 至 365 天。加密、索引和 SQLite 回滚日志另占用空间。保留足够余量，避免在共享磁盘高峰期频繁全量核验。
- 同一事件和摘要的仍在库副本去重。到期清理后再次获准入库时会生成新的检疫编号，保留此前的加密操作记录。每库终身最多 2,048 份记录、16,384 次操作，含初始化。每份在库副本预留一次清理操作，另为待复核和已留置分别预留首次复核、解除留置操作。临近上限时准备新库，保留旧库、旧密钥和独立摘要。清理不恢复历史名额。
- 使用独立生成的 `.qkey` 保存该库的两份 Fernet 密钥。不要改名复用、纳入站点备份、把密钥和检疫库一起交付或提交到代码仓库。库和密钥需要独立受控备份。停用全部检疫操作后先用 `verify` 核验，单独保存摘要，再复制静止的完整库。恢复到新的独立私有位置后用此前保管的 `--head` 再核对。
- 摘要标识当前最后一份加密操作记录。保留上一次受信记录，防止把旧副本误作最新结果。输出中断或多人同时操作时，先用 `verify` 与 `show` 核对实际提交情况，确认差异后再决定是否继续。核验错误、密钥不符、额外文件、数据库忙或时钟异常时保留原现场，不删除 SQLite 附属文件。
- 仅持有库和密钥、未独立保存可信摘要时，无法识别一致的整库回退。主机或密钥持有者能改动材料。缺少可信身份、独立复核人或完整交接记录时，应明确这些限制。独立检疫库不受中心 RBAC、双人取证或站点快照保护。没有网络传输、自动处置和内容导出。

在开发环境运行 `go test -count=1 -run '^TestQuarantine' ./internal/quarantine ./internal/app`。配置 `SAHARA_UI_PYTHON` 和 `SAHARA_UI_CHROMIUM` 后同时验证静态报告的无网络、无脚本和窄屏显示。测试只使用本地合成材料。

## 关联案件与外部静态分析报告

保管人可在 `import` 时用 `--custodian UUID` 指定责任人。已入库的旧样本可在首次登记分析报告时补充。分析人员仅需提交获准的 JSON 摘要，无需检疫库和密钥。请通过独立可信渠道核对分析员、保管人、案件编号、事件编号及报告文件的 SHA-256。两个身份必须不同，离线工具不会验证身份提供方。

报告文件使用私有目录中的 `*.analysis.json`，上限 4096 字节。以下示例中的编号、毫秒时间和样本摘要均需换成实际值。`result` 允许 `benign`、`suspicious`、`inconclusive`。

```json
{
  "format": "sahara-static-analysis-v1",
  "report_id": "10000000-0000-4000-8000-000000000004",
  "case_id": "10000000-0000-4000-8000-000000000002",
  "event_id": "10000000-0000-4000-8000-000000000003",
  "analyst_id": "10000000-0000-4000-8000-000000000001",
  "sample_sha256": "0000000000000000000000000000000000000000000000000000000000000000",
  "analyzed_unix_ms": 1720000000000,
  "result": "benign"
}
```

```sh
sahara quarantine analysis --directory ABS_PRIVATE_VAULT --key ABS_FILE.qkey --head HEAD --id SAMPLE_UUID --custodian OWNER_UUID --file ABS_FILE.analysis.json --sha256 REPORT_SHA256
```

检疫库检查报告文件摘要、样本摘要、事件、保管人、分析时间和报告编号，保留加密变更记录。报告编号在库内唯一。依据新报告重新判断时使用新编号，旧记录可用 `show` 复核。分析结果不会改写本地 `review` 决定，也不会放宽留存限制。到期清理后仍可复核历史，不再接受报告。写入新类型的记录后应使用支持该格式的程序读取检疫库。

[案件清单](investigation-cases.md)中的 `sample_analysis` 引用应使用同一份分析报告及文件摘要。使用 `analyst_id` 作为来源编号，使用 `analyzed_unix_ms` 作为观测时间。清单会核对案件与事件是否存在并验证报告摘要。独立复验时仍需另行核对检疫库中已保存的受信摘要。
