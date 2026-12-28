# 验证本地预览包

本地预览只供隔离设备评估。`PREVIEW.json` 中的 `signed` 为 `false`，没有正式签发记录，不能用来授权更新或正式上线。若只拿到了一个程序文件，请先取回完整的预览目录。评估程序前先检查其版本、来源与使用范围，保留原站点、旧程序和独立备份。

## 完整目录与独立摘要

完整目录恰好有六个文件。一个 `SHA256SUMS` 覆盖 `PREVIEW.json` 和四个压缩包，分别为 Windows amd64、Linux amd64、Linux arm64 和源码。测试报告与校验工具另放。验证前需从独立可信的交付记录取得这份 `SHA256SUMS` 文件的 SHA-256，使用 64 位小写十六进制值。不能用待验目录自己给出的值证明来源。只有压缩包和校验和时，可以检查传输差错，不能据此确认谁发布了它。

在经核对、与这轮预览匹配的本地源码目录运行下列命令。验证器使用 Python 标准库和同一份代码树下的构建脚本，已在 Python 3.12 验证。请勿先解包执行待验目录中的脚本。替换 `KIT` 为完整预览目录、`PIN` 为独立记录的摘要。含空格的路径用引号括起。

```text
python -I -B scripts/verify-preview.py --directory KIT --checksums-sha256 PIN
```

退出码为 0 时，命令输出包含 `source_sha256` 和 `checksums_sha256`。核对它们与交付记录一致。校验涵盖目录清单、压缩成员与文件类型、源码文件清单、包内摘要、程序与构建信息、平台、操作文档及第三方声明、软件物料清单与主程序摘要对应关系。验证器不调用压缩包中的程序。它不能独立证明开发源码可信、编译器可信或功能已经通过验收。

## 核对并取出一份

只选择自己的平台。目标 `NEW` 必须在预览目录以外，路径未被占用，父目录存在且由自己控制。失败时不要使用残留的新目录。先查明错误，再换全新目录验证。

```text
python -I -B scripts/verify-preview.py --directory KIT --checksums-sha256 PIN --extract windows/amd64 --output NEW
```

其他选项为 `linux/amd64`、`linux/arm64` 和 `source`。每次都先验证完整一组材料。若在 Windows 解包后手工复制到 Linux，文件权限可能改变。建议直接在目标机器上检查并取出对应版本。

打开程序目录中的 `START-HERE.html`，按[自检](self-test.zh-CN.md)、[本地安装](setup-wizard.zh-CN.md)与[首次调查](first-investigation.zh-CN.md)逐项操作。控制库 22 的既有站点先按部署类型阅读[受管站点迁移](site-upgrade.zh-CN.md)或[独立中心迁移](control-upgrade.zh-CN.md)。请勿在保留的旧控制库目录直接启动新程序。

## 开发者复核

- `base_commit` 是生成预览时工作区的基线。源码包含未提交的本地更改，单独检出该提交不能重建本轮候选。源码包中的 `SOURCE-SHA256SUMS` 按相对路径标识实际构建输入，其摘要为 `source_sha256`。
- 从已验证源码目录使用相同的 Go 工具链、模块缓存、平台和编译参数重新构建。以 Windows amd64 本机的 PowerShell 为例，`NEW_EXE` 必须是一个未使用的临时输出路径。

```powershell
$env:CGO_ENABLED = "0"
$env:GOOS = "windows"
$env:GOARCH = "amd64"
$env:GOWORK = "off"
$env:GOPROXY = "off"
$env:GOTOOLCHAIN = "local"
$env:GOFLAGS = ""
go mod verify
go build -mod=readonly -trimpath -buildvcs=false "-ldflags=-s -w -buildid=" -o NEW_EXE ./cmd/sahara
Get-FileHash -LiteralPath NEW_EXE -Algorithm SHA256
```

对照 `PREVIEW.json` 的目标平台与程序摘要。仅当平台、编译器和输入全部匹配时，才比较程序字节。文档阅读器、归档时间戳处理及开发工具环境也会影响整包字节。重新构建程序和验证既有包是两项不同的检查。

- `sahara.sbom.cdx.json` 记录主程序链接的 Go 模块。测试客户端、浏览器、模拟器、Python 文档工具和操作系统由验收环境单独记录。构建会重复编译六种目标组合。只有清单中实际存在压缩包的平台可以取出。重复编译一致不能代替在目标系统上完成安装和运行。
- 本地预览不会自动签名、发布、替换现有程序或注册服务。正式交付仍须核对发行签名、支持周期、迁移和站点验收记录。

## 用原始记录重算验收报告

本节供保留了试验记录的验收人员使用。仅拿到程序包时，先按上文校验。报告发布在单独目录，`index.html` 支持离线阅读，`evidence.json` 保留计数、门槛和原始材料摘要，`SHA256SUMS` 覆盖前两个文件。可以先核对报告清单的独立摘要，再核对报告中的版本、程序和源码摘要。报告本身没有签名。

从可信源码使用 `scripts/preview_validation.py`。它只读复核，不执行待验程序。`STAGE` 是构建时冻结、未运行过测试的目录，包含 `capture.json`、`source` 和文件清单。用核对过的副本运行测试。`EXE` 是从本轮预览取出的 Windows amd64 程序，`LAB` 是从同一份冻结源码编译的 Windows `eval/capacity` 程序。运行前独立记录其摘要 `LABPIN` 和预览清单摘要 `PIN`。

在[三平台恢复演练](../eval/guestcheck/drills.md)所列 `RECORDS` 目录中保留全部 40 秒、1800 秒记录和两套 Linux 矩阵。另加入以下材料。每次运行在独立的私有目录内保留原始输出和真实退出码。失败尝试另存，严禁覆盖或拼接运行记录。

| 目录 | 要保留的材料 |
| --- | --- |
| `windows-amd64/full/`、`windows-amd64/race/` | 分别按[整仓复核说明](../eval/clientcheck/README.zh-CN.md)保存普通与竞态构建的完整 `test.jsonl` 和 `exit.txt`。需包含客户端、浏览器、版本矩阵、控制台及构建标记。 |
| `capacity/1/`、`capacity/2/`、`capacity/3/` | 按[容量验收](../eval/capacity/production.md)使用相同的两份程序，串行独立执行三轮 `run-acceptance.py --all-phases`，分别保留输出目录和该次进程的退出码文件 `shell-exit`。 |

退出码用纯文本十进制数字单独记录。`NEW` 设为位于上述目录之外、尚未使用的新目录。以下第一条命令从头核验材料并生成报告，第二条从同样的原始材料再次核验已生成的三个文件。

```text
python -I -B scripts/preview_validation.py --directory KIT --stage STAGE --checksums-sha256 PIN --records RECORDS --binary EXE --capacity LAB --capacity-sha256 LABPIN --output NEW
python -I -B scripts/preview_validation.py --directory KIT --stage STAGE --checksums-sha256 PIN --records RECORDS --binary EXE --capacity LAB --capacity-sha256 LABPIN --verify-report NEW
```

成功时 `matched` 为真。缺少记录、记录与程序不符、任一阶段超标或报告文件变动都会使核验失败。先分别使用客户端、恢复和容量复核器定位原因。原始日志可能含本地路径或合成测试内容，应限制读取范围。即使全部通过，`production_approved` 仍为假，试验没有覆盖真实站点长期运行、第三方系统接收或独立用户效果。
