# 真实客户端验收记录复核

这个工具回答一个具体问题。给定候选源码摘要和目标平台，这次 Go 测试是否在五个包里实际执行了全部 24 项客户端检查，并留下可核对的版本记录？

**证据只覆盖受控的本机回环源码测试。** `verified: true` 也不能证明已解包的成品可运行、其他平台兼容、真实部署可靠，或通过发布门禁。工具只读取文件，不启动客户端、服务、安装程序、虚拟机或模型。只用受信任工作目录中的 Python 标准库和项目原有预览校验函数，不从传入的快照加载脚本。

## 先看报告

以下 24 项是当前复核清单。以每次通过复核的记录确认实际运行版本和覆盖范围，不将结果推广到相邻版本。两个 Go 数据库客户端另与快照内独立模块的 `go.mod` 严格比对。

| 范围 | 叶子用例数 | 本次版本与所测行为 |
| --- | ---: | --- |
| HTTP | 1 | Go 1.27.5 的 net/http 读取合成门户资源、缓存验证和单段范围。未覆盖浏览器缓存及 TLS 终止 |
| SSH | 1 | Paramiko 5.1.0 的固定主机公钥、合成只读 exec 与 PTY。未测 OpenSSH 命令行 |
| 设备交接 | 4 | Go HTTP、SSH 与 MCP 客户端一组，Python httpx 0.29.0、Paramiko 5.1.0、mcp 2.3.0 另成一组。两组分别经 HTTP 与信任指定本机根证书的 HTTPS 核验同一合成业务及持久化记录。两种连接各需独立通过并记录客户端版本 |
| MCP | 6 | Python mcp 2.3.0 和 Node SDK 1.32.3 的旧协议目录、JSON/SSE、资源订阅。独立 2026-07-28 只读端点仅 Python 执行自动与显式版本 |
| 合成 AI | 6 | OpenAI Python 3.60.0、Node 6.16.0 各测两个独立适配器，Ollama Python 0.6.5、Node 0.6.4 各测一次。未外联 |
| 低交互协议 | 6 | go-redis 9.11.0 和 go-sql-driver/mysql 1.10.0 合并为一项。Python 3.12.10 的 FTP/SMTP 合并为一项。Python 标准库和 curl 8.21.0 分别运行 Telnet 与 v2 状态模板的两组测试，curl 只访问 Telnet 监听器 |

每个叶子项有 `result`、`parent_result`、`package_result`、`expected_clients` 和 `versions`。直接通过、直接跳过、未运行和直接失败分别用 `pass`、`skip`、`not_run`、`fail` 表示。父用例跳过时，没有启动的子项仍是 `not_run`。组合检查的两个驱动共用一次测试结果。单个叶子通过而父用例或所在包失败，仍会阻止整体验收。版本记录缺失时保持为空，不用机器上现在安装的版本补填。

## 复核已经留存的执行

要求 Python 3.11 或更新版本。以下命令在受信任的仓库根目录运行。脚本会复用 [verify-preview.py](../../scripts/verify-preview.py) 及其导入的预览脚本，保留完整目录关系。

- `$stage` 是 [preview_source.py](../../scripts/preview_source.py) 产生的快照目录，含 `capture.json`、`SOURCE-SHA256SUMS` 和未改动的 `source/`。它也可以来自 [build-preview.py](../../scripts/build-preview.py) 的暂存目录。
- `$pin` 是事前独立留存的 **source_sha256**，即 `SOURCE-SHA256SUMS` 的 64 位小写 SHA-256。不要用 Git 提交、成品文件或包总清单的摘要替换。
- `$log` 是同一次进程完整的标准输出。不得过滤、合并、手工补行或混入标准错误。`$goExit` 是该进程实际退出码。把原始日志、错误流与退出码保存在受限本地目录，随同执行人、时间和批准的摘要独立留存。
- `--scope clients` 限下文的五个包。`--scope all` 接受带 `mcpsdk` 标签的整仓 `./...` 日志，按当前仓库布局额外核对完整包集合。独立的 `testdata` 模块和仅限专门构建标签的 guest init 不在集合中。新增嵌套模块、特殊标签或平台专用整包时，需重新验证集合与本地 `go list -tags mcpsdk ./...` 是否相同。
- `--target` 使用实际测试二进制的 Go 平台，例如 `windows/amd64`。五个包必须记录同一目标和 Go 工具链。不能用在 Windows 运行的源码测试认证交叉编译的 Linux 包。

```powershell
python -I -B eval/clientcheck/review.py --stage $stage --sha256 $pin --target windows/amd64 --scope clients --log $log --exit-code $goExit
$reviewExit = $LASTEXITCODE
```

标准输出只有一份 JSON，可重定向到新的报告文件。成功退出码为 0，1 表示记录可读但不能通过，2 表示输入、快照或事件流无效。输出仅含固定用例名、有限的数字版本、计数、状态、构建目标、摘要和固定原因代码。它没有原始 Go 输出、路径、请求或用户标识。摘要仍可用于串联两个报告，发布前检查本单位的披露要求。

历史记录缺少构建标记或退出码时使用以下诊断。即使所有叶子均通过，`--legacy` 也会给出 `verified: false`。

```powershell
python -I -B eval/clientcheck/review.py --legacy --log $log
python -I -B eval/clientcheck/test_review.py -v
```

实际复查过一份早期 Windows 回归日志，83 个包中 2 个失败。按当前清单有 19 项明确通过，SSH 未运行。HTTP 和低交互协议合计 7 项没有版本，全部五包均缺构建标记。该记录只能作历史诊断。

## 在私有副本中采集新记录

机器须事先备齐项目的 Go 工具链及依赖缓存、独立 [Go 客户端模块](../../internal/lureproto/testdata/clientcheck/go.mod) 的依赖、本机可信的 Python 3.12 环境和上述库、Node 的三个 SDK 以及启用 Telnet 的 curl。Python 的隔离模式须能读到 MCP、OpenAI 和 Paramiko。使用合成专用环境，不继承真实服务密钥、代理或调试配置。不要关闭 Python 断言。所有服务地址由测试分配为回环地址。

在 PowerShell 7.4 以上运行。先在站点和仓库外准备新的受限目录 `$work`，设置私有 `TEMP`、`TMP`、`GOTMPDIR`。将 `$openaiModules`、`$mcpModules`、`$ollamaModules` 设为各自包含包的绝对 `node_modules` 目录。`$ollamaPython` 是已备好 Ollama 包的本机 Python 搜索目录。已有快照可直接使用。新快照可在仓库根目录运行 `python -I -B scripts/preview_source.py $stage` 后登记输出的源摘要。

临时运行目录必须是新的。始终保留原始 `$stage/source`，Windows 的某些子进程可能会在工作目录里创建临时子目录。复核器会拒绝原始快照中的任何额外项。

```powershell
$copy = Join-Path $work 'test-source'
$log = Join-Path $work 'client-tests.jsonl'
$errLog = Join-Path $work 'client-tests.stderr'
if ((Test-Path -LiteralPath $copy) -or (Test-Path -LiteralPath $log) -or (Test-Path -LiteralPath $errLog)) { throw 'Choose a fresh private directory' }
if ((Get-FileHash -LiteralPath (Join-Path $stage 'SOURCE-SHA256SUMS') -Algorithm SHA256).Hash.ToLowerInvariant() -cne $pin) { throw 'Unapproved source' }
Copy-Item -LiteralPath (Join-Path $stage 'source') -Recurse -Destination $copy
python -I -B eval/clientcheck/review.py --stage $stage --sha256 $pin --verify-copy $copy
if ($LASTEXITCODE -ne 0) { throw 'Source or test copy changed' }
$env:GOMAXPROCS = '2'
$env:GOPROXY = 'off'
$env:GOWORK = 'off'
$goRoot = go env GOROOT
if ($LASTEXITCODE -ne 0) { throw 'Required Go toolchain is unavailable locally' }
$env:Path = (Join-Path $goRoot 'bin') + ';' + $env:Path
$env:GOTOOLCHAIN = 'local'
$env:GOSUMDB = 'off'
$env:PYTHONOPTIMIZE = ''
$env:NO_PROXY = '127.0.0.1,localhost'
$env:SAHARA_CLIENTCHECK_SHA256 = $pin
$env:SAHARA_TEST_SSH_CLIENTS = '1'
$env:SAHARA_TEST_LURE_CLIENTS = '1'
$env:SAHARA_TEST_TELNET_CLIENTS = '1'
$env:PUBLICAI_NODE_MODULES = $openaiModules
$env:MCP_NODE_MODULES = $mcpModules
$env:OLLAMA_NODE_MODULES = $ollamaModules
$env:OLLAMA_PYTHONPATH = $ollamaPython
$run = '^Test(HTTPPublicAssetsETagAndSingleRanges|SSHParamikoLoopback|DeviceHandoffLoopbackClients|DeviceHandoffPythonClients|DeviceHandoffTLSLoopbackClients|DeviceHandoffTLSPythonClients|MCPPythonSDK|MCPReadOnlySDK|MCPStreamSDK|MCPResourceFeedSDK|OfficialSDKCompatibility|OllamaOfficialClients|AIDecoyOfficialTextSDK|LowInteractionClients|TelnetRealClients|StatusV2RealClients)$'
Push-Location -LiteralPath $copy
try {
    go test -json -p 1 -count=1 -tags mcpsdk -run $run ./internal/sensor ./internal/terminal ./internal/publicai ./internal/decoyjournal ./internal/lureproto > $log 2> $errLog
    $goExit = $LASTEXITCODE
} finally {
    Pop-Location
}
```

预检 `--verify-copy` 逐文件核验原始快照和独立测试副本。通过时其退出码为 0，输出单独的 `sahara-client-source-v1`，其中 `client_results_verified` 始终为假。原始日志中其他测试可能包含路径、临时信息和失败上下文，只分享复核后的 JSON。

## 能核对的边界

工具逐项比对源清单和文件内容，对照五包测试中打印的 `SHA256(ASCII(source_sha256))`、运行目标和 Go 版本。构建标记由操作者提供的环境变量生成。它能发现错用另一份日志，无法单独证明运行副本来源、工具链可信、操作者确实用了所声明的退出码或没有伪造记录。需要可信执行环境、独立摘要、运行前副本核验和私有原件保管。没有签名、可信时间戳或部署认证。

复核器要求 UTF-8 JSON Lines、最后一个换行、每个包及用例的起止事件、帧和结果相符。支持同包并行暂停及恢复。重复、冲突、缓存命中、缺包、错误目标、版本不一致、未结束、非零退出码都不能通过。单日志上限 32 MiB，最多 150000 条事件、每条 64 KiB。遇到无法识别的构建失败格式或未来版本的事件字段时会拒绝记录。Go 日志不是带逐行签名的审计记录，无法识别删除无关输出或删去某个非清单测试的整段完整事件。复核结果也不证明覆盖每个 Go 测试。

## 复核整仓回归

[suite.py](suite.py) 接受带 `mcpsdk` 标签、`-count=1` 的整仓 `go test -json ./...` 单次完整记录。它在客户端全包复核之上，另行检查顶层测试、关键子项、构建类型和跳过范围。普通构建和 `-race` 构建分别采集、分别复核，不能拼接两份日志。调用前沿用上文的源摘要、复制预检和环境配置。这里的入口不运行 Go，也不替操作员准备旧程序、浏览器或验收数据。

```powershell
python -I -B eval/clientcheck/suite.py --stage $stage --sha256 $pin --target windows/amd64 --log $log --exit-code $goExit --race false
python -I -B eval/clientcheck/suite.py --stage $stage --sha256 $pin --target windows/amd64 --log $raceLog --exit-code $raceExit --race true
python -I -B eval/clientcheck/test_suite.py -v
```

汇总程序可直接调用函数，传入原始退出码和预期构建类型。以下变量由记录保管人提供。

```python
from pathlib import Path
import runpy

suite = runpy.run_path("eval/clientcheck/suite.py")["suite"]
result = suite(Path(stage), source_sha256, "windows/amd64", Path(log), exit_code, race=False)
if result["verified"] is not True:
    print(result["issues"], result["diagnostics"])
```

### 读取结论和分母

- `counts` 包含出现过 `run` 和终态的全部测试，包括父项及子项。二者分列为 `top_level` 和 `subtests`。它们不是独立实验样本。包终态单列，`skipped_packages` 仅允许源码中没有本次适用测试且 Go 明确报告无测试文件的包。
- `declared_top_level` 和 `missing_top_level` 来自已核快照的适用测试声明。按当前项目的文件后缀、构建条件和标准 `func TestName(...)` 形式读取，未支持的构建条件会阻止通过。采用新标签、Go 版本、平台或测试命名形式前应重新确认适用清单。
- `core` 对安装和管理 CLI、浏览器、旧库兼容、存储、备份、授权、目录核对、采集端 TLS、附加协议、离线统计、通知及 24 项真实客户端分别给出要求数、通过数、失败数、跳过数和未运行数。Windows 还要求真实控制台备份向导与权限检查。版本矩阵逐项核对控制库 11 至 22 的历史程序摘要、25 个独立子项和 22 版升级测试。父项通过不能抵消缺项。
- `race` 取自 [TestClientSuiteBuild](../../internal/model/client_suite_test.go)。测试校对 `race` 或 `!race` 编译条件和 Go 构建信息中的实际 `-race` 设置，再打印与五包相同的摘要校验、目标及工具链。标记缺失时实际模式为未知。该证据仅覆盖本次 Go 测试构建，不能证明外部启动的候选程序或旧程序使用了相同检测选项。
- `clients` 保留原客户端报告。它单独通过仍可能伴随整仓用例缺失。只有外层 `verified` 为真才能认为当前记录通过此复核。
- `diagnostics` 最多给出 64 条有限诊断。固定清单之外的失败和跳过只用原始 JSONL 的起始事件行号定位，避免分享动态子测试名或失败内容。构建失败可以导致 `failed_packages` 非零而 `counts.fail` 为零。无效、截断或无法建立完整分母的日志会令计数字段为 `null`，不能按零失败解释。

允许明确记录为跳过的四个顶层用例，以及仅 Windows 适用的两项 POSIX 权限变更子测试。它们仍计入跳过数，缺失整项则不能通过。三个长时演练和历史版本 7 的独立验证均需另行留存，绝不能从普通整仓通过推断已运行。

| 可单列的跳过项 | 仍缺的证据 |
| --- | --- |
| `TestManagedSiteOutageAcceptance` | 本机托管站点长时断线 |
| `TestSplitSiteOutageAcceptance` | 分离部署断线 |
| `TestSplitColdRecoveryAcceptance` | 分离部署冷恢复 |
| `TestSourceRulesLegacyReleaseRefusesKeyringSchema` | 旧版 7 程序拒绝打开新版数据库 |
| `TestOfflineReferenceFinalFileCheck/changed_permissions`（仅 Windows） | 该用例修改 POSIX 文件权限；Linux 等适用平台须实际运行并通过。两个平台均须通过硬链接、目录别名和状态模板重定向祖先的命名回归。 |
| `TestAnalyticsIntakeRefusals/segment_changed_after_open/changed_permissions`（仅 Windows） | 该用例修改已打开统计分段的 POSIX 文件权限；Linux 等适用平台须实际运行并通过。新增硬链接子项在两个平台均须通过。 |

面向本次 Windows 站点验收的完整回归还需独立核准的本机浏览器环境、`SAHARA_BACKUP_WIZARD_CONSOLE=1`、`SAHARA_UPGRADE_WIZARD_CONSOLE=1`、`SAHARA_UI_PYTHON`、`SAHARA_UI_CHROMIUM`、`SAHARA_TEST_SCHEMA_MATRIX=1`、`SAHARA_TEST_SCHEMA_HISTORY=1` 及下节历史程序。向导、浏览器或权限检查因环境不可用而跳过都不能通过。其他平台可能存在不适用的 Windows 检查，在未另行定义受控平台清单前将保持未通过。

动态子测试可由运行时数据决定。除列明的关键子项外，工具核对已出现子项的启动、终态、失败与跳过，无法从源码静态推导所有动态分支是否出现。源摘要、构建标记、程序返回码和日志仍需受控采集。这份统计不证明发布包或现场环境的可靠性。

## Windows 历史程序如何复核

先确认有可信的原仓库历史、Go 1.27.5 及已核对的模块缓存。`history.py` 只从本地提交构建，不能只在没有 Git 历史的源码压缩包中运行。它使用固定提交、只读依赖、干净的目标目录和同一工具链，校验每份输入与输出。`executed: false` 表示构建脚本本身没有运行旧程序。请先独立核对[12 份源码与程序记录](history-windows.json)和单独保留的上一版预览程序，不要用测试后的自报摘要覆盖这些值。

在仓库根目录运行。`$history` 指向私有父目录下的新子目录。`$previous` 是独立保存的控制库 22 版本 Windows x64 旧程序。下列变量只在当前验收进程使用。

```powershell
python -I -B eval/clientcheck/history.py --output $history
if ($LASTEXITCODE) { throw 'Historical build incomplete' }
$manifest = Join-Path $history 'HISTORY.json'
if ((Get-FileHash -LiteralPath $manifest).Hash.ToLowerInvariant() -cne '8e3d63907021b9442bad9898dc3a722c1cc1c58972bb6b17478a1257c77aacb2') {
    throw 'Unexpected historical manifest'
}
foreach ($entry in (Get-Content -Raw -LiteralPath $manifest | ConvertFrom-Json).programs.PSObject.Properties) {
    $prefix = 'SAHARA_V' + $entry.Name.ToUpperInvariant() + '_'
    $path = Join-Path $history ('schema-' + $entry.Name + '.exe')
    [Environment]::SetEnvironmentVariable($prefix + 'BINARY', $path)
    [Environment]::SetEnvironmentVariable($prefix + 'SHA256', $entry.Value.sha256)
}
$env:SAHARA_V22_BINARY = (Resolve-Path -LiteralPath $previous).Path
$env:SAHARA_TEST_SCHEMA_MATRIX = '1'
$env:SAHARA_TEST_SCHEMA_HISTORY = '1'
go test -count=1 -p 1 -mod=readonly -v -run '^TestControl(WriterLegacyPrograms|SchemaDowngradeMatrix)$' ./internal/app ./internal/store
if ($LASTEXITCODE) { throw 'Incomplete schema checks' }
```

- [存储层](../../internal/store/downgrade_matrix_test.go)复核 13 份旧程序创建的合成控制库以及对新版本库的拒绝。控制库 19 有两条分支，`19` 包含工作流撤销记录，`19_alt` 包含恢复副本配对记录，必须逐一核对。
- [命令行](../../internal/app/control_writer_test.go)还要分别核对 12 个 11 至 21 版旧程序的空库备份、写入保护和新副本审计。22 版程序来自上一份单独保存的预览，SHA-256 为 `f83258866ff6e46b11601a2c608add57062fc311b2fea1ca88ecc810e33a59a4`，另做本机及独立中心升级测试。
- 按上述步骤只会运行定向用例。整仓普通及竞态测试都需保留这组环境，并把两轮原始日志分别交给 `suite.py`。每份程序摘要都应与固定记录相符。交换两个 19 版程序、遗漏用例、同轮或跨轮错配都不能通过。
- 所有旧程序只在临时合成目录中运行。不要把真实站点或真实登录信息作为输入。合成数据结果不保证任意现场数据都能跨版本迁移，版本 7 的独立回退检查仍须使用对应的原始程序。
