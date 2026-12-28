# Linux 回环中断与恢复演练

每次执行会新建一台只有内存盘和回环接口的 Linux 客体。宿主无法通过本工具把现有站点、业务流量、日志、账号或凭据传进客体。只应使用自行验证过的内核、固件、QEMU、候选程序和配套源码。在私有本机目录操作，为每次运行分配一个全新的输出目录。

省略 `--drill` 和 `--seconds` 时运行[常规兼容矩阵](README.md)。单项演练必须同时给出两个参数，且只会运行下表中的一项。

| 模式 | 唯一顶层测试 | 受测恢复路径 |
|---|---|---|
| `managed` | `TestManagedSiteOutageAcceptance` | [本机三角色](../../docs/managed-outage-acceptance.zh-CN.md)停中心、HTTP 积压和采集器重启，整站加密快照在新目录恢复并核对证据 |
| `split` | `TestSplitSiteOutageAcceptance` | [独立 TLS 中心与两个 HTTP 采集节点](../../docs/split-outage-acceptance.zh-CN.md)的中断、重启、排空与逐 ID 对账 |
| `cold` | `TestSplitColdRecoveryAcceptance` | [拆分部署冷恢复](../../docs/fleet-cold-recovery.zh-CN.md)的控制库检查点、两份设备归档、隔离恢复与重新核准 |

`40` 秒用于验证流程。P0 的计时门槛使用 `1800` 秒。每台 HTTP 采集器每 10 秒读取一次合成状态页，业务回复 503 和观测成功入队分别计数。两个时长均使用真实等待。不要暂停系统、挂起虚拟机或修改时钟。启动、验证、恢复、再次确认新事件与清理需要额外时间。

## 准备

依赖与[兼容矩阵](README.md)相同。宿主应在 QEMU 的 2 GiB 客体内存之外为自身和编译留出余量。逐台运行。示例使用本机已有的绝对路径，`work` 指向私有父目录，`kernel`、`emulator` 对应目标架构。Windows 需在限制访问的 ACL 下创建目录。Unix 父目录建议 0700。不要把密钥存放在这些目录。

```sh
set -eu
umask 077
: "${work:?}" "${kernel:?}" "${emulator:?}"
arch=amd64
d="$work/$arch"
mkdir "$d"
export CGO_ENABLED=0 GOOS=linux GOARCH="$arch" GOMAXPROCS=2 GOPROXY=off
go build -p 1 -mod=readonly -trimpath -buildvcs=false -ldflags='-s -w -buildid=' -o "$d/sahara" ./cmd/sahara
go build -p 1 -mod=readonly -trimpath -buildvcs=false -ldflags='-s -w' -tags=sahara_guestcheck -o "$d/init" ./eval/guestcheck
go test -p 1 -mod=readonly -trimpath -buildvcs=false -ldflags='-s -w' -c -o "$d/app.test" ./internal/app
python3 -B -m unittest eval.guestcheck.test_run eval.guestcheck.test_review
```

若验证已有发行包，用已核验的目标架构 Linux 二进制替代第一条构建产物，保留同一来源的 init 和测试程序。手动比对独立受信清单中的候选 SHA-256。工具自动计算当前文件摘要，无法据此证明文件来源。依赖必须已在本地备妥。arm64 将 `arch` 改为 `arm64` 并提供对应的内核和 QEMU。

## 执行一项

```sh
mode=managed
seconds=40
python3 -B eval/guestcheck/run.py --arch "$arch" --directory "$d" \
  --kernel "$kernel" --qemu "$emulator" --output "$work/$arch-$mode-$seconds" \
  --drill "$mode" --seconds "$seconds"
```

可按需增加 `--firmware DIR`。先跑短测，再选择相同架构、同一候选和新的输出路径执行 1800 秒。其他场景将 `mode` 改为 `split` 或 `cold`。宿主超时默认短测 2400 秒、长测 3300 秒。`--timeout` 可设为 60 至 7200 秒的整数且须大于目标中断时长。测试程序本身也设有上限及各阶段超时，增加宿主等待时间不会解除这些限制。

## 判读结果

- 客体只装入 `init`、`/bin/sahara`、`/bin/app.test` 和固定启动材料。PID 1 检查回环接口并比对宿主记录的候选摘要，随后以 UID/GID 65534 在私有 `/work` 运行指定测试一次。测试再次核验输入和私有可执行副本。合成站点、密钥及数据库随临时客体结束而消失。
- 客体只读取固定的私有常规文件 `/work/result.json`，拒绝链接、多重硬链接、权限不正确或超过 8 KiB 的结果。串口依次输出 `SAHARA_DRILL_BEGIN`、单套件和测试结果、`SAHARA_DRILL_JSON`、`SAHARA_DRILL_END`、终止标记。起止标记绑定本次随机标识，结束标记包含紧凑 JSON 的 SHA-256。宿主不挂载系统盘或共享目录，不接收其他客体文件。
- 通过时退出码为 0。保留新目录内的 `report.json`、`guest.log`、`drill.json`。核对 `report.json` 的 `passed=true`、`timeout=false`、`artifacts.sahara`、`arch`、`drill`、`seconds` 和唯一的 `tests`。分别复算后两个文件的 SHA-256，并核对 `log_sha256` 和 `drill_report_sha256`。运行目录还包含宿主生成的启动镜像，arm64 可能另有解压内核。三份记录应在受控位置共同保管，摘要无法代替独立签收。
- 宿主按顺序从保存的日志复核身份、时长、摘要、唯一的通过记录及汇总数据。长测每台采集器须有 180 次积压读取、180 条持久接纳记录和零容量拒收。单机恢复后须见 182 条可验证证据及新导出流。拆分两节点须各自保存重启前的积压、最终排空、无遗失或重复，并有两条新事件。冷恢复还须验证两个设备的归档、恢复前队列、授权轮换及旧登记替换。
- 短测的单机 `scope` 带 `_rehearsal`，拆分的 `full_1800s_accepted` 为假。只有 `seconds=1800`、实测中断不少于 1800000 毫秒且完整复核通过才能用于对应长测。只见终止标记或只见 `drill.json` 不能验收。缺报告、跳过、超时、程序不符、未完成对账或日志不一致时保留原目录，按日志中的阶段或断言位置排查后换新目录复测。
- 宿主单元测试只验证解析与拒绝规则。实际演练验证指定 Linux 架构下的回环多进程恢复。它无法证明真实网络分区、物理断电、介质损坏、硬件吞吐和生产站点恢复时限。

## 三平台合并复核

请在与候选包匹配的**可信源码副本**中运行 `eval/guestcheck/review.py`。按[预览包核对方法](../../docs/local-preview.zh-CN.md)取得独立的总校验表摘要，并用该摘要验证完整的六文件目录。三种受测程序都应来自该次验证的提取结果。正式长测和短测分开汇总。

预先在私有目录中创建如下父目录。试验结果的末级目录由各次运行新建。用不同的记录根目录隔离失败尝试和其他候选。请保留失败日志供复查。

```text
RECORDS/
  windows-amd64/
    managed-40/    split-40/    cold-40/
    managed-1800/  split-1800/  cold-1800/
  linux-amd64/
    matrix/
    managed-40/    split-40/    cold-40/
    managed-1800/  split-1800/  cold-1800/
  linux-arm64/
    matrix/
    managed-40/    split-40/    cold-40/
    managed-1800/  split-1800/  cold-1800/
```

Linux 的 `--output` 分别指向表中的末级目录。每种架构的矩阵及三种演练要共用同一版本的 `init`、`app.test`、内核、模拟器、程序与环境。单项演练保存 `guest.log`、`report.json` 和 `drill.json`，矩阵只要求前两项。请在同一平台下先运行矩阵再做中断测试。

Windows amd64 在原生环境使用 PowerShell 7.4 或更新版本。每个末级目录保留测试标准输出 `test.jsonl`、真实进程退出码 `exit.txt` 和测试生成的 `drill.json`。标准错误单独保存，勿将控制台编码转换混入标准输出。下面的命令适用于专用测试终端。把 `$exe`、`$pin`、`$records` 分别设置为已核对的可执行文件绝对路径、清单内对应程序的小写 SHA-256、记录根目录绝对路径。预先准备匹配的 Go 工具链和模块缓存。

```powershell
$ErrorActionPreference = "Stop"
$seconds = 40
$env:GOPROXY = "off"
$env:GOWORK = "off"
if ((Get-FileHash -Algorithm SHA256 -LiteralPath $exe).Hash.ToLowerInvariant() -cne $pin) {
    throw "Candidate mismatch"
}
foreach ($item in @(
    @{Mode="managed"; Prefix="SAHARA_MANAGED_"; Test="TestManagedSiteOutageAcceptance"}
    @{Mode="split"; Prefix="SAHARA_SPLIT_"; Test="TestSplitSiteOutageAcceptance"}
    @{Mode="cold"; Prefix="SAHARA_SPLIT_COLD_"; Test="TestSplitColdRecoveryAcceptance"}
)) {
    $folder = Join-Path $records ("windows-amd64\" + $item.Mode + "-" + $seconds)
    $null = New-Item -ItemType Directory -Path $folder
    $env:SAHARA_TEST_SITE_EXECUTABLE = $exe
    $env:SAHARA_TEST_SITE_SHA256 = $pin
    [Environment]::SetEnvironmentVariable($item.Prefix + "BINARY", $exe, "Process")
    [Environment]::SetEnvironmentVariable($item.Prefix + "SHA256", $pin, "Process")
    [Environment]::SetEnvironmentVariable($item.Prefix + "OUTAGE_SECONDS", "$seconds", "Process")
    [Environment]::SetEnvironmentVariable($item.Prefix + "REPORT", (Join-Path $folder "drill.json"), "Process")
    $filter = "^" + $item.Test + "$"
    $log = Join-Path $folder "test.jsonl"
    go test -mod=readonly -count=1 -p 1 -timeout=52m -run $filter -json ./internal/app > $log
    $code = $LASTEXITCODE
    [IO.File]::WriteAllText((Join-Path $folder "exit.txt"), $code.ToString())
    if ($code -ne 0) { throw "Drill failed" }
}
```

短测通过后，将 `$seconds` 改为 `1800` 重新执行。汇总时替换占位参数 `KIT`、`PIN`、`RECORDS` 及新文件名。这里 `PIN` 代表完整目录的总校验表摘要，与 Windows 程序摘要不同。输出应位于包外。

```text
python -I -B eval/guestcheck/review.py --directory KIT --checksums-sha256 PIN --records RECORDS --target all --seconds 40 --output short.json
python -I -B eval/guestcheck/review.py --directory KIT --checksums-sha256 PIN --records RECORDS --target all --seconds 1800 --output long.json
```

`--target` 可单选 `windows/amd64`、`linux/amd64` 或 `linux/arm64`。单选只核对该平台三项记录，`all` 要求九项全部通过。工具检查平台、二进制摘要、时间与内容一致性，保留结果计数、摘要及环境标识，省略命令行、完整目录与控制台文本。缺记录、测试跳过、日志不完整、程序不匹配或目标文件已存在均会失败。`signed=false` 和 `production_approved=false` 始终保留。持有全部文件者仍可能改写测试记录，需另行保存独立见证和采集环境证明。
